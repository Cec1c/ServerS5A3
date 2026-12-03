package dnfbridge

import (
	"bytes"
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/characterdata"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfguild "longheng.io/server/internal/modules/dnf/guild"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
	"longheng.io/server/internal/modules/dnf/wedding"
	"longheng.io/server/internal/modules/dnf/worldmap"
	"longheng.io/server/internal/platform/timequeue"
)

type spyGuildBenefitTimeQueue struct {
	gameplayTimeQueue
	targetName    string
	scheduleCalls atomic.Int64
	cancelCalls   atomic.Int64
}

func (q *spyGuildBenefitTimeQueue) ScheduleAfter(name string, delay time.Duration, cb timequeue.Callback) error {
	if name == q.targetName {
		q.scheduleCalls.Add(1)
	}
	return q.gameplayTimeQueue.ScheduleAfter(name, delay, cb)
}

func (q *spyGuildBenefitTimeQueue) Cancel(name string) bool {
	if name == q.targetName {
		q.cancelCalls.Add(1)
	}
	return q.gameplayTimeQueue.Cancel(name)
}

// rrSnapshotGuildReadUOW simulates MySQL REPEATABLE READ by pinning a snapshot
// of the character rows at the moment WithinGuildRead begins, so subsequent
// commits to the live repository (e.g. soft-delete) are NOT visible to the
// already-open RR read transaction, while later WithinGuildRead transactions
// observe the committed state.
type rrSnapshotGuildReadUOW struct {
	dnfrepo.GuildUnitOfWork
	reader      dnfrepo.GuildReadUnitOfWork
	charRepo    dnfrepo.CharacterRepository
	snapshotIDs []string
}

type rrPinnedGuildCharReader struct {
	pinned map[string]dnfrepo.GuildCharacter
}

func (r *rrPinnedGuildCharReader) LoadGuildCharacters(_ context.Context, ids []string) (map[string]dnfrepo.GuildCharacter, error) {
	out := make(map[string]dnfrepo.GuildCharacter, len(ids))
	for _, id := range ids {
		if c, ok := r.pinned[id]; ok {
			out[id] = c
		}
	}
	return out, nil
}

func (u *rrSnapshotGuildReadUOW) CompareGuildRegistry(ctx context.Context, expected, next dnfrepo.SettingsRecord) (bool, error) {
	return u.reader.CompareGuildRegistry(ctx, expected, next)
}

func (u *rrSnapshotGuildReadUOW) WithinGuildRead(ctx context.Context, fn func(dnfrepo.GuildReadView) error) error {
	pinned := make(map[string]dnfrepo.GuildCharacter, len(u.snapshotIDs))
	for _, id := range u.snapshotIDs {
		rec, found, err := u.charRepo.Load(ctx, id)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		pinned[id] = dnfrepo.GuildCharacter{
			CharacterID: rec.CharacterID,
			AccountID:   rec.AccountID,
			Name:        rec.Name,
			Job:         rec.Job,
			Level:       rec.Level,
			GrowType:    rec.Stats["grow_type"],
			DeleteFlag:  rec.Stats["delete_flag"],
		}
	}
	return u.reader.WithinGuildRead(ctx, func(view dnfrepo.GuildReadView) error {
		wrapped := view
		wrapped.Characters = &rrPinnedGuildCharReader{pinned: pinned}
		return fn(wrapped)
	})
}

func transitionSessionIntoDungeonForTest(session *gameSession) {
	session.dungeon.mu.Lock()
	setSessionDungeonRuntimeLocked(session, &runtimeDungeonState{Session: &worldmap.DungeonSession{}})
	session.dungeon.mu.Unlock()
	synchronizeDungeonEntryTownFence(session)
}

func seedActiveGuildStatBenefitForTest(t *testing.T, s *Service, repos dnfrepo.Group, charID string) {
	t.Helper()
	ctx := context.Background()
	reg, err := dnfguild.Load(ctx, repos.Settings)
	if err != nil {
		t.Fatal(err)
	}
	g, _, ok := reg.GuildForCharacter(charID)
	if !ok {
		t.Fatalf("missing guild for char %s", charID)
	}
	if g.Benefits == nil {
		g.Benefits = map[byte]dnfguild.Benefit{}
	}
	g.Benefits[3] = dnfguild.Benefit{
		Type:      3,
		Value:     167,
		ExpiresAt: s.gameplayNow().Add(time.Hour),
	}
	if err := dnfguild.Save(ctx, repos.Settings, reg, s.gameplayNow()); err != nil {
		t.Fatal(err)
	}
}

func installGuildBenefitTimerSpy(t *testing.T, s *Service, session *gameSession) *spyGuildBenefitTimeQueue {
	t.Helper()
	base := s.ensureGameplayTimeQueue()
	spy := &spyGuildBenefitTimeQueue{
		gameplayTimeQueue: base,
		targetName:        guildBenefitTimerName(session),
	}
	s.gameplayTimersMu.Lock()
	s.gameplayTimers = spy
	s.gameplayTimersMu.Unlock()
	t.Cleanup(func() {
		s.gameplayTimersMu.Lock()
		s.gameplayTimers = base
		s.gameplayTimersMu.Unlock()
	})
	return spy
}

// Finding 1 [P1]: Mid-request dungeon entry must NEVER emit mode8, op487/op488,
// or mutate guild buff timers.
func TestGuildRosterMidRequestDungeonEntryGate(t *testing.T) {
	t.Run("mode8_final_write_admission_same_channel", func(t *testing.T) {
		f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
		s := f.service
		s.options.guildSameChannelRosterPrime = true
		ctx := context.Background()

		viewer.Stats["wedding_v1_phase"] = int64(wedding.Single)
		if err := dnfrepo.SaveCharacterFields(ctx, repos.Character, viewer, dnfrepo.CharacterFieldWedding); err != nil {
			t.Fatal(err)
		}
		f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11

		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		origHook := testBeforeGuildRosterPrimeMode8AdmitHook
		testBeforeGuildRosterPrimeMode8AdmitHook = func(v *gameSession) {
			if v == f.target {
				once.Do(func() {
					close(entered)
					<-release
				})
			}
		}
		t.Cleanup(func() { testBeforeGuildRosterPrimeMode8AdmitHook = origHook })

		f.targetConn.write.Reset()
		done := make(chan error, 1)
		go func() {
			done <- s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList))
		}()

		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for mode8 admission gate")
		}

		// Viewer enters dungeon AFTER the loop's sessionInDungeon check and mode8 build,
		// strictly BEFORE final write admission under viewer.wireMu.
		transitionSessionIntoDungeonForTest(f.target)
		close(release)

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("handleCurrentGuildMemberListForOpcode failed: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for roster request to finish")
		}

		raw := f.targetConn.write.Bytes()
		if got := countSilentMode8Frames(t, raw); got != 0 {
			t.Fatalf("expected 0 mode8 frames after mid-request dungeon entry, got %d", got)
		}
		f.target.guild.mu.Lock()
		_, primed17 := f.target.guild.weddingPrimedPeers[17]
		f.target.guild.mu.Unlock()
		if primed17 {
			t.Fatal("peer 17 must not be marked primed when mode8 admission was aborted by dungeon entry")
		}
	})

	t.Run("mode8_final_write_admission_wedding", func(t *testing.T) {
		f, repos, _ := setupP1WeddingGuildRosterFixture(t)
		s := f.service
		s.options.guildSameChannelRosterPrime = false
		seedActiveGuildStatBenefitForTest(t, s, repos, "29")
		timerSpy := installGuildBenefitTimerSpy(t, s, f.target)
		f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11

		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		origHook := testBeforeGuildRosterPrimeMode8AdmitHook
		testBeforeGuildRosterPrimeMode8AdmitHook = func(v *gameSession) {
			if v == f.target {
				once.Do(func() {
					close(entered)
					<-release
				})
			}
		}
		t.Cleanup(func() { testBeforeGuildRosterPrimeMode8AdmitHook = origHook })

		f.targetConn.write.Reset()
		done := make(chan error, 1)
		go func() {
			done <- s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList))
		}()

		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for wedding mode8 admission gate")
		}

		// Viewer enters dungeon during wedding priming (after guild_views.go:400
		// initial inDungeon=false check AND right before wedding mode8 wireMu admission).
		transitionSessionIntoDungeonForTest(f.target)
		close(release)

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("wedding roster request failed: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for wedding roster request")
		}

		raw := f.targetConn.write.Bytes()
		if got := countWirePacketsByClassAndMsg(t, raw, 1, uint16(dnfenum.CmdPacketGuildAllMemberList)); got == 0 {
			t.Fatal("expected op140 roster frames to still be delivered")
		}
		if got := countWirePacketsByClassAndMsg(t, raw, 0, 70); got != 1 {
			t.Fatalf("expected 1 op70 fallback frame, got %d", got)
		}
		if got := countSilentMode8Frames(t, raw); got != 0 {
			t.Fatalf("expected 0 mode8 frames after mid-wedding-prime dungeon entry, got %d", got)
		}
		if got := countWirePacketsByClassAndMsg(t, raw, 0, 487); got != 0 {
			t.Fatalf("expected 0 op487 frames after mid-request dungeon entry, got %d", got)
		}
		if got := countWirePacketsByClassAndMsg(t, raw, 0, 488); got != 0 {
			t.Fatalf("expected 0 op488 frames after mid-request dungeon entry, got %d", got)
		}
		if timerSpy.scheduleCalls.Load() != 0 || timerSpy.cancelCalls.Load() != 0 {
			t.Fatalf("expected 0 guild buff timer mutations, got schedule=%d cancel=%d",
				timerSpy.scheduleCalls.Load(), timerSpy.cancelCalls.Load())
		}
	})

	t.Run("management_projection_after_initial_inDungeon_false", func(t *testing.T) {
		f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
		s := f.service
		s.options.guildSameChannelRosterPrime = true
		ctx := context.Background()

		viewer.Stats["wedding_v1_phase"] = int64(wedding.Single)
		if err := dnfrepo.SaveCharacterFields(ctx, repos.Character, viewer, dnfrepo.CharacterFieldWedding); err != nil {
			t.Fatal(err)
		}
		seedActiveGuildStatBenefitForTest(t, s, repos, "29")
		timerSpy := installGuildBenefitTimerSpy(t, s, f.target)
		f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11

		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		origHook := testBeforeGuildManagementProjectionHook
		testBeforeGuildManagementProjectionHook = func(v *gameSession) {
			if v == f.target {
				once.Do(func() {
					close(entered)
					<-release
				})
			}
		}
		t.Cleanup(func() { testBeforeGuildManagementProjectionHook = origHook })

		f.targetConn.write.Reset()
		done := make(chan error, 1)
		go func() {
			done <- s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList))
		}()

		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for management projection gate")
		}

		transitionSessionIntoDungeonForTest(f.target)
		close(release)

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("roster request failed: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for roster request")
		}

		raw := f.targetConn.write.Bytes()
		if got := countWirePacketsByClassAndMsg(t, raw, 0, 70); got != 1 {
			t.Fatalf("expected 1 op70 fallback frame, got %d", got)
		}
		if got := countWirePacketsByClassAndMsg(t, raw, 1, uint16(dnfenum.CmdPacketGuildAllMemberList)); got == 0 {
			t.Fatal("expected op140 roster response")
		}
		if got := countSilentMode8Frames(t, raw); got != 0 {
			t.Fatalf("expected 0 mode8 frames, got %d", got)
		}
		if got := countWirePacketsByClassAndMsg(t, raw, 0, 487); got != 0 {
			t.Fatalf("expected 0 op487 frames, got %d", got)
		}
		if got := countWirePacketsByClassAndMsg(t, raw, 0, 488); got != 0 {
			t.Fatalf("expected 0 op488 frames, got %d", got)
		}
		if timerSpy.scheduleCalls.Load() != 0 || timerSpy.cancelCalls.Load() != 0 {
			t.Fatalf("expected 0 guild buff timer mutations, got schedule=%d cancel=%d",
				timerSpy.scheduleCalls.Load(), timerSpy.cancelCalls.Load())
		}
	})

	t.Run("management_projection_admit_and_direct_buff_projection_gates", func(t *testing.T) {
		f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
		s := f.service
		s.options.guildSameChannelRosterPrime = true
		ctx := context.Background()

		viewer.Stats["wedding_v1_phase"] = int64(wedding.Single)
		if err := dnfrepo.SaveCharacterFields(ctx, repos.Character, viewer, dnfrepo.CharacterFieldWedding); err != nil {
			t.Fatal(err)
		}
		seedActiveGuildStatBenefitForTest(t, s, repos, "29")
		timerSpy := installGuildBenefitTimerSpy(t, s, f.target)
		f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11

		// Gate strictly AFTER guild_views.go's !inDungeon branch already selected
		// sendCurrentGuildManagementProjectionWithOnline, right before townMu admission.
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		origAdmitHook := testBeforeGuildManagementProjectionAdmitHook
		testBeforeGuildManagementProjectionAdmitHook = func(v *gameSession) {
			if v == f.target {
				once.Do(func() {
					close(entered)
					<-release
				})
			}
		}
		t.Cleanup(func() { testBeforeGuildManagementProjectionAdmitHook = origAdmitHook })

		f.targetConn.write.Reset()
		done := make(chan error, 1)
		go func() {
			done <- s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList))
		}()

		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for management projection townMu admit gate")
		}

		transitionSessionIntoDungeonForTest(f.target)
		close(release)

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("roster request failed: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for roster request")
		}

		raw := f.targetConn.write.Bytes()
		if got := countWirePacketsByClassAndMsg(t, raw, 0, 70); got != 1 {
			t.Fatalf("expected 1 op70 fallback frame under townMu gate, got %d", got)
		}
		if got := countSilentMode8Frames(t, raw); got != 0 {
			t.Fatalf("expected 0 mode8 frames, got %d", got)
		}
		if got := countWirePacketsByClassAndMsg(t, raw, 0, 487); got != 0 {
			t.Fatalf("expected 0 op487 frames, got %d", got)
		}
		if got := countWirePacketsByClassAndMsg(t, raw, 0, 488); got != 0 {
			t.Fatalf("expected 0 op488 frames, got %d", got)
		}
		if timerSpy.scheduleCalls.Load() != 0 || timerSpy.cancelCalls.Load() != 0 {
			t.Fatalf("expected 0 guild buff timer mutations, got schedule=%d cancel=%d",
				timerSpy.scheduleCalls.Load(), timerSpy.cancelCalls.Load())
		}

		// Also gate directly at writeCurrentGuildBuffProjection: exit dungeon,
		// pause inside writeCurrentGuildBuffProjection before timer/wire mutations,
		// re-enter dungeon, release, and assert zero op487/op488 and zero timer mutations.
		f.target.dungeon.mu.Lock()
		setSessionDungeonRuntimeLocked(f.target, nil)
		f.target.dungeon.mu.Unlock()
		reg, err := dnfguild.Load(ctx, repos.Settings)
		if err != nil {
			t.Fatal(err)
		}
		g, _, ok := reg.GuildForCharacter("29")
		if !ok {
			t.Fatal("missing guild")
		}
		buffEntered := make(chan struct{})
		buffRelease := make(chan struct{})
		var buffOnce sync.Once
		origBuffHook := testBeforeGuildBuffProjectionHook
		testBeforeGuildBuffProjectionHook = func(v *gameSession) {
			if v == f.target {
				buffOnce.Do(func() {
					close(buffEntered)
					<-buffRelease
				})
			}
		}
		t.Cleanup(func() { testBeforeGuildBuffProjectionHook = origBuffHook })

		f.targetConn.write.Reset()
		buffDone := make(chan error, 1)
		go func() {
			buffDone <- s.writeCurrentGuildBuffProjection(f.target, g, true)
		}()
		select {
		case <-buffEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for buff projection gate")
		}
		transitionSessionIntoDungeonForTest(f.target)
		close(buffRelease)
		if err := <-buffDone; err != nil {
			t.Fatalf("writeCurrentGuildBuffProjection failed: %v", err)
		}
		if f.targetConn.write.Len() != 0 {
			t.Fatalf("expected 0 bytes from writeCurrentGuildBuffProjection after dungeon entry, got %d", f.targetConn.write.Len())
		}
		if timerSpy.scheduleCalls.Load() != 0 || timerSpy.cancelCalls.Load() != 0 {
			t.Fatalf("expected 0 guild buff timer mutations after direct buff gate, got schedule=%d cancel=%d",
				timerSpy.scheduleCalls.Load(), timerSpy.cancelCalls.Load())
		}
	})
}

// Finding 2 [P2]: mutationStabilityGate must close BOTH race windows
// (a) Begin()..before SQL commit, and (b) after SQL commit..before end(),
// for BOTH guild kick/leave AND character soft-delete.
func TestGuildRosterBatchMutationStabilityGate(t *testing.T) {
	setupFixtureWithOfficerAndTarget := func(t *testing.T) (*townPartyActorHPFixture, dnfrepo.Group, *dnfguild.Guild, *gameSession, *gameSession, currentGuildMemberProfileAccess, guildRosterPrimeBatchCandidate) {
		t.Helper()
		f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
		s := f.service
		ctx := context.Background()
		f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11

		peer110, _ := addP1GuildOnlinePeer(t, s, repos, viewer, 110, "110", "dnf:110", "peer110", 38, 1)
		officer120, _ := addP1GuildOnlinePeer(t, s, repos, viewer, 120, "120", "dnf:120", "officer120", 38, 1)
		repos.CharacterAssets = &fakeCharacterAssetUnitOfWork{
			character: repos.Character,
			inventory: repos.Inventory,
			equipment: repos.Equipment,
		}
		s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

		// Promote officer120 to vice-master (grade 2) so officer120 can kick peer110
		// without reserving viewer (29) or actor (110).
		reg, err := dnfguild.Load(ctx, repos.Settings)
		if err != nil {
			t.Fatal(err)
		}
		g, _, ok := reg.GuildForCharacter("29")
		if !ok {
			t.Fatal("missing guild")
		}
		m120 := g.Members["120"]
		m120.Grade = 2
		g.Members["120"] = m120
		if err := dnfguild.Save(ctx, repos.Settings, reg, s.gameplayNow()); err != nil {
			t.Fatal(err)
		}
		reg, err = dnfguild.Load(ctx, repos.Settings)
		if err != nil {
			t.Fatal(err)
		}
		g, _, _ = reg.GuildForCharacter("29")

		boundViewer, ok := s.boundGameSessionCharacterSnapshot(f.target)
		if !ok {
			t.Fatal("missing bound viewer")
		}
		bound110, ok := s.boundGameSessionCharacterSnapshot(peer110)
		if !ok {
			t.Fatal("missing bound peer 110")
		}
		m110 := g.Members["110"]
		cand := guildRosterPrimeBatchCandidate{
			charID:      110,
			charIDStr:   "110",
			accountID:   m110.AccountID,
			joinedAt:    m110.JoinedAt,
			peer:        bound110,
			peerChannel: 11,
		}
		access := currentGuildMemberProfileAccess{
			viewer:        boundViewer,
			actor:         bound110,
			viewerAccount: s.accountIDForSession(f.target),
			actorAccount:  m110.AccountID,
			viewerChannel: 11,
			request: currentGuildMemberProfileRequest{
				channel:   11,
				character: 110,
				directory: s.currentSceneActorRoute(),
			},
			guildID:      g.ID,
			viewerJoined: g.Members["29"].JoinedAt,
			actorJoined:  m110.JoinedAt,
		}
		return f, repos, g, officer120, peer110, access, cand
	}

	t.Run("guild_kick_window_a_before_commit", func(t *testing.T) {
		f, _, g, officer120, _, access, cand := setupFixtureWithOfficerAndTarget(t)
		s := f.service
		ctx := context.Background()

		txEntered := make(chan struct{})
		txRelease := make(chan struct{})
		var once sync.Once
		origHook := testBeforeGuildMutationTxHook
		testBeforeGuildMutationTxHook = func() {
			once.Do(func() {
				close(txEntered)
				<-txRelease
			})
		}
		t.Cleanup(func() { testBeforeGuildMutationTxHook = origHook })

		kickDone := make(chan error, 1)
		targetOwner := dnfrepo.GuildOwner{CharacterID: "110", AccountID: "dnf:110"}
		go func() {
			kickDone <- s.mutateCurrentGuildForSession(ctx, officer120, &targetOwner, func(_ dnfrepo.Group, r *dnfguild.Registry, actor dnfrepo.CharacterRecord) error {
				_, err := r.DepartMember(dnfrepo.GuildOwner{CharacterID: actor.CharacterID, AccountID: actor.AccountID}, targetOwner, s.gameplayNow())
				return err
			})
		}()

		select {
		case <-txEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for guild kick pre-commit gate")
		}

		// Writer is strictly AFTER Begin() and strictly BEFORE SQL commit.
		// Batch validation reads the pre-commit member in its RR snapshot.
		batch, err := s.validateCurrentGuildRosterPrimeBatch(ctx, access.viewer, access.viewerAccount, g.ID, access.viewerJoined, []guildRosterPrimeBatchCandidate{cand})
		if err != nil {
			close(txRelease)
			t.Fatalf("validateCurrentGuildRosterPrimeBatch failed: %v", err)
		}
		if !batch.usedBatch || !batch.viewerValid {
			close(txRelease)
			t.Fatalf("expected usedBatch=true viewerValid=true, got %+v", batch)
		}
		if _, exists := batch.validPeers[110]; !exists {
			close(txRelease)
			t.Fatal("expected peer 110 in pre-commit RR batch snapshot")
		}
		if batch.guildSnap.valid {
			close(txRelease)
			t.Fatal("expected guildSnap.valid=false while guild kick is in-flight")
		}

		// Allow SQL kick to commit and finish.
		close(txRelease)
		if kickErr := <-kickDone; kickErr != nil {
			t.Fatalf("guild kick failed: %v", kickErr)
		}

		// Attempt mode8 send using the stale pre-commit batch proof: MUST fall back & reject!
		f.targetConn.write.Reset()
		delivered, _, _, sendErr := s.sendCurrentGuildRosterPrimeMode8DeliveredWithBatch(ctx, ctx, access, g, batch)
		if sendErr != nil {
			t.Fatalf("unexpected send error: %v", sendErr)
		}
		if delivered || countSilentMode8Frames(t, f.targetConn.write.Bytes()) != 0 {
			t.Fatalf("kicked peer 110 was authorized via pre-commit batch proof: delivered=%v frames=%d",
				delivered, countSilentMode8Frames(t, f.targetConn.write.Bytes()))
		}
	})

	t.Run("guild_kick_window_b_after_commit_before_end", func(t *testing.T) {
		f, _, g, officer120, _, access, cand := setupFixtureWithOfficerAndTarget(t)
		s := f.service
		ctx := context.Background()

		// Capture a clean pre-kick batch proof BEFORE the writer begins.
		batch, err := s.validateCurrentGuildRosterPrimeBatch(ctx, access.viewer, access.viewerAccount, g.ID, access.viewerJoined, []guildRosterPrimeBatchCandidate{cand})
		if err != nil {
			t.Fatalf("validateCurrentGuildRosterPrimeBatch failed: %v", err)
		}
		if !batch.usedBatch || !batch.viewerValid || !batch.guildSnap.valid {
			t.Fatalf("expected clean pre-kick batch proof, got %+v", batch)
		}

		endEntered := make(chan struct{})
		endRelease := make(chan struct{})
		var once sync.Once
		origHook := testBeforeGuildMutationGateEndHook
		testBeforeGuildMutationGateEndHook = func() {
			once.Do(func() {
				close(endEntered)
				<-endRelease
			})
		}
		t.Cleanup(func() { testBeforeGuildMutationGateEndHook = origHook })

		kickDone := make(chan error, 1)
		targetOwner := dnfrepo.GuildOwner{CharacterID: "110", AccountID: "dnf:110"}
		go func() {
			kickDone <- s.mutateCurrentGuildForSession(ctx, officer120, &targetOwner, func(_ dnfrepo.Group, r *dnfguild.Registry, actor dnfrepo.CharacterRecord) error {
				_, err := r.DepartMember(dnfrepo.GuildOwner{CharacterID: actor.CharacterID, AccountID: actor.AccountID}, targetOwner, s.gameplayNow())
				return err
			})
		}()

		select {
		case <-endEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for guild kick post-commit pre-end gate")
		}

		// Writer has ALREADY committed the kick in SQL, and has NOT yet bumped epoch
		// or decremented inFlight. Batch proof MUST still be rejected by inFlight != 0!
		f.targetConn.write.Reset()
		delivered, _, _, sendErr := s.sendCurrentGuildRosterPrimeMode8DeliveredWithBatch(ctx, ctx, access, g, batch)
		close(endRelease)
		if kickErr := <-kickDone; kickErr != nil {
			t.Fatalf("guild kick failed: %v", kickErr)
		}
		if sendErr != nil {
			t.Fatalf("unexpected send error: %v", sendErr)
		}
		if delivered || countSilentMode8Frames(t, f.targetConn.write.Bytes()) != 0 {
			t.Fatalf("kicked peer 110 slipped through post-commit pre-end window: delivered=%v frames=%d",
				delivered, countSilentMode8Frames(t, f.targetConn.write.Bytes()))
		}
		if got := s.guildMutationGate.inFlight.Load(); got != 0 {
			t.Fatalf("expected guildMutationGate.inFlight == 0 after kick completion, got %d", got)
		}
	})

	t.Run("character_delete_window_a_before_commit", func(t *testing.T) {
		f, repos, g, _, _, access, cand := setupFixtureWithOfficerAndTarget(t)
		s := f.service
		ctx := context.Background()

		rec110, found, err := repos.Character.Load(ctx, "110")
		if err != nil || !found {
			t.Fatalf("load 110: found=%v err=%v", found, err)
		}

		txEntered := make(chan struct{})
		txRelease := make(chan struct{})
		var once sync.Once
		origHook := testBeforeCharacterDeleteTxHook
		testBeforeCharacterDeleteTxHook = func() {
			once.Do(func() {
				close(txEntered)
				<-txRelease
			})
		}
		t.Cleanup(func() { testBeforeCharacterDeleteTxHook = origHook })

		delDone := make(chan error, 1)
		go func() {
			_, _, delErr := s.softDeleteGameCharacter(ctx, repos, rec110)
			delDone <- delErr
		}()

		select {
		case <-txEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for character delete pre-commit gate")
		}

		// Batch validation runs AFTER delete Begin() and BEFORE SQL soft-delete commits.
		batch, err := s.validateCurrentGuildRosterPrimeBatch(ctx, access.viewer, access.viewerAccount, g.ID, access.viewerJoined, []guildRosterPrimeBatchCandidate{cand})
		if err != nil {
			close(txRelease)
			t.Fatalf("validateCurrentGuildRosterPrimeBatch failed: %v", err)
		}
		if !batch.usedBatch || !batch.viewerValid {
			close(txRelease)
			t.Fatalf("expected usedBatch=true viewerValid=true, got %+v", batch)
		}
		if _, exists := batch.validPeers[110]; !exists {
			close(txRelease)
			t.Fatal("expected peer 110 in pre-commit RR batch snapshot")
		}
		if batch.deleteSnap.valid {
			close(txRelease)
			t.Fatal("expected deleteSnap.valid=false while soft-delete is in-flight")
		}

		close(txRelease)
		if delErr := <-delDone; delErr != nil {
			t.Fatalf("softDeleteGameCharacter failed: %v", delErr)
		}

		f.targetConn.write.Reset()
		delivered, _, _, sendErr := s.sendCurrentGuildRosterPrimeMode8DeliveredWithBatch(ctx, ctx, access, g, batch)
		if sendErr != nil {
			t.Fatalf("unexpected send error: %v", sendErr)
		}
		if delivered || countSilentMode8Frames(t, f.targetConn.write.Bytes()) != 0 {
			t.Fatalf("soft-deleted peer 110 was authorized via pre-commit batch proof: delivered=%v frames=%d",
				delivered, countSilentMode8Frames(t, f.targetConn.write.Bytes()))
		}
	})

	t.Run("character_delete_window_b_after_commit_before_end", func(t *testing.T) {
		f, repos, g, _, _, access, cand := setupFixtureWithOfficerAndTarget(t)
		s := f.service
		ctx := context.Background()

		rec110, found, err := repos.Character.Load(ctx, "110")
		if err != nil || !found {
			t.Fatalf("load 110: found=%v err=%v", found, err)
		}

		// Clean pre-delete batch proof BEFORE softDeleteGameCharacter starts.
		batch, err := s.validateCurrentGuildRosterPrimeBatch(ctx, access.viewer, access.viewerAccount, g.ID, access.viewerJoined, []guildRosterPrimeBatchCandidate{cand})
		if err != nil {
			t.Fatalf("validateCurrentGuildRosterPrimeBatch failed: %v", err)
		}
		if !batch.usedBatch || !batch.viewerValid || !batch.deleteSnap.valid {
			t.Fatalf("expected clean pre-delete batch proof, got %+v", batch)
		}

		endEntered := make(chan struct{})
		endRelease := make(chan struct{})
		var once sync.Once
		origHook := testBeforeCharacterDeleteGateEndHook
		testBeforeCharacterDeleteGateEndHook = func() {
			once.Do(func() {
				close(endEntered)
				<-endRelease
			})
		}
		t.Cleanup(func() { testBeforeCharacterDeleteGateEndHook = origHook })

		delDone := make(chan error, 1)
		go func() {
			_, _, delErr := s.softDeleteGameCharacter(ctx, repos, rec110)
			delDone <- delErr
		}()

		select {
		case <-endEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for character delete post-commit pre-end gate")
		}

		// SQL soft-delete has ALREADY committed delete_flag=1, but end() has not run yet.
		f.targetConn.write.Reset()
		delivered, _, _, sendErr := s.sendCurrentGuildRosterPrimeMode8DeliveredWithBatch(ctx, ctx, access, g, batch)
		close(endRelease)
		if delErr := <-delDone; delErr != nil {
			t.Fatalf("softDeleteGameCharacter failed: %v", delErr)
		}
		if sendErr != nil {
			t.Fatalf("unexpected send error: %v", sendErr)
		}
		if delivered || countSilentMode8Frames(t, f.targetConn.write.Bytes()) != 0 {
			t.Fatalf("soft-deleted peer 110 slipped through post-commit pre-end window: delivered=%v frames=%d",
				delivered, countSilentMode8Frames(t, f.targetConn.write.Bytes()))
		}
		if got := s.characterDeleteGate.inFlight.Load(); got != 0 {
			t.Fatalf("expected characterDeleteGate.inFlight == 0 after delete completion, got %d", got)
		}
	})
}

// Finding 3 [P2]: clientGuildRosterCache must capture invalidationGen and
// character/guild mutation stability snapshots strictly BEFORE WithinGuildRead
// opens its REPEATABLE READ snapshot, so a peer soft-delete + invalidateAll()
// between ReadGuildMembership and lookupOrStartHydrate can NEVER poison the cache.
func TestClientGuildRosterCachePreReadGenerationFence(t *testing.T) {
	runCase := func(t *testing.T, mode string) {
		f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
		s := f.service
		ctx := context.Background()

		viewer.Stats["wedding_v1_phase"] = int64(wedding.Single)
		if err := dnfrepo.SaveCharacterFields(ctx, repos.Character, viewer, dnfrepo.CharacterFieldWedding); err != nil {
			t.Fatal(err)
		}
		f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11
		addP1GuildOnlinePeer(t, s, repos, viewer, 110, "110", "dnf:110", "GhostPeer110", 38, 1)
		repos.CharacterAssets = &fakeCharacterAssetUnitOfWork{
			character: repos.Character,
			inventory: repos.Inventory,
			equipment: repos.Equipment,
		}

		rec110, found, err := repos.Character.Load(ctx, "110")
		if err != nil || !found {
			t.Fatalf("load 110: found=%v err=%v", found, err)
		}

		// Wrap GuildReadUnitOfWork so each WithinGuildRead pins a REPEATABLE READ
		// snapshot of character rows at tx start (matching MariaDB RR semantics).
		baseReader, ok := repos.Guild.(dnfrepo.GuildReadUnitOfWork)
		if !ok {
			t.Fatal("repos.Guild does not implement GuildReadUnitOfWork")
		}
		repos.Guild = &rrSnapshotGuildReadUOW{
			GuildUnitOfWork: repos.Guild,
			reader:          baseReader,
			charRepo:        repos.Character,
			snapshotIDs:     []string{"17", "29", "110"},
		}
		s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

		// Pause cold build strictly AFTER ReadGuildMembership (RR snapshot pinned!)
		// and strictly BEFORE lookupOrStartHydrate executes.
		lookupEntered := make(chan struct{})
		lookupRelease := make(chan struct{})
		var lookupOnce sync.Once
		origLookupHook := testBeforeClientGuildRosterCacheLookupHook
		testBeforeClientGuildRosterCacheLookupHook = func() {
			lookupOnce.Do(func() {
				close(lookupEntered)
				<-lookupRelease
			})
		}
		t.Cleanup(func() { testBeforeClientGuildRosterCacheLookupHook = origLookupHook })

		bound, ok := s.boundGameSessionCharacterSnapshot(f.target)
		if !ok {
			t.Fatal("missing bound viewer")
		}
		coldDone := make(chan struct {
			g   *dnfguild.Guild
			err error
		}, 1)
		go func() {
			g, _, callErr := s.readCurrentGuildDisplayClientCached(ctx, bound)
			coldDone <- struct {
				g   *dnfguild.Guild
				err error
			}{g: g, err: callErr}
		}()

		select {
		case <-lookupEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for pre-lookup gate after ReadGuildMembership")
		}

		var cleanupDelete func()
		switch mode {
		case "soft_delete_with_gate":
			// Full real soft-delete + invalidateAll() completes while cold build is paused.
			if _, _, delErr := s.softDeleteGameCharacter(ctx, repos, rec110); delErr != nil {
				close(lookupRelease)
				t.Fatalf("softDeleteGameCharacter failed: %v", delErr)
			}
		case "raw_delete_and_invalidate":
			// Direct repository soft-delete + invalidateAll() without touching characterDeleteGate.
			updated := dnfrepo.CloneCharacter(rec110)
			if updated.Stats == nil {
				updated.Stats = map[string]int64{}
			}
			updated.Stats["delete_flag"] = 1
			if saveErr := repos.Character.Save(ctx, updated); saveErr != nil {
				close(lookupRelease)
				t.Fatalf("save deleted peer 110 failed: %v", saveErr)
			}
			s.clientGuildRosterCache.invalidateAll()
		case "soft_delete_committed_before_invalidateAll":
			// Soft-delete commits delete_flag=1 and pauses BEFORE invalidateAll()/end().
			delEntered := make(chan struct{})
			delRelease := make(chan struct{})
			var delOnce sync.Once
			origDelHook := testBeforeCharacterDeleteGateEndHook
			testBeforeCharacterDeleteGateEndHook = func() {
				delOnce.Do(func() {
					close(delEntered)
					<-delRelease
				})
			}
			t.Cleanup(func() { testBeforeCharacterDeleteGateEndHook = origDelHook })
			delErrCh := make(chan error, 1)
			go func() {
				_, _, delErr := s.softDeleteGameCharacter(ctx, repos, rec110)
				delErrCh <- delErr
			}()
			select {
			case <-delEntered:
			case <-time.After(3 * time.Second):
				close(lookupRelease)
				t.Fatal("timed out waiting for soft-delete post-commit pre-invalidateAll gate")
			}
			cleanupDelete = func() {
				close(delRelease)
				if delErr := <-delErrCh; delErr != nil {
					t.Fatalf("softDeleteGameCharacter failed: %v", delErr)
				}
			}
		}

		// Resume the cold build: its pinned RR snapshot still has peer 110 with delete_flag=0,
		// so it MUST NOT publish that stale snapshot into clientGuildRosterCache.
		close(lookupRelease)
		coldRes := <-coldDone
		if coldRes.err != nil {
			if cleanupDelete != nil {
				cleanupDelete()
			}
			t.Fatalf("cold build failed: %v", coldRes.err)
		}
		if _, hadStale110 := coldRes.g.Members["110"]; !hadStale110 {
			if cleanupDelete != nil {
				cleanupDelete()
			}
			t.Fatal("sanity check failed: cold RR snapshot should have observed pre-delete peer 110")
		}
		if cleanupDelete != nil {
			cleanupDelete()
		}

		// Now issue a fresh client roster request: MUST NOT serve cached stale peer 110!
		f.targetConn.write.Reset()
		if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
			t.Fatalf("fresh client roster open failed: %v", err)
		}
		reply := guildReply(t, f.target, uint16(dnfenum.CmdPacketGuildAllMemberList))
		if bytes.Contains(reply, rosterNameBytes("GhostPeer110")) {
			t.Fatalf("%s: fresh client roster open returned soft-deleted GhostPeer110 from poisoned cache", mode)
		}
		freshGuild, _, err := s.readCurrentGuildDisplayClientCached(ctx, bound)
		if err != nil {
			t.Fatalf("fresh cached read failed: %v", err)
		}
		if _, exists := freshGuild.Members["110"]; exists {
			t.Fatalf("%s: fresh cached guild still contains soft-deleted peer 110", mode)
		}
	}

	t.Run("soft_delete_with_gate", func(t *testing.T) { runCase(t, "soft_delete_with_gate") })
	t.Run("raw_delete_and_invalidate", func(t *testing.T) { runCase(t, "raw_delete_and_invalidate") })
	t.Run("soft_delete_committed_before_invalidateAll", func(t *testing.T) { runCase(t, "soft_delete_committed_before_invalidateAll") })
}

// Round 2 P2 #1: Ordinary town dungeon.mu contention (while runtime == nil)
// must NEVER be misclassified as "in-dungeon" by sessionInDungeonNonBlocking,
// so town post-transition guild buff restore (op487) and guild benefit expiry
// (op488) still execute instead of being silently dropped.
func TestTownPostTransitionGuildBuffRestoreSurvivesDungeonMuContention(t *testing.T) {
	f, repos, _ := setupP1WeddingGuildRosterFixture(t)
	s := f.service
	f.target.channel.ID = 11
	f.target.townActorOwnerChannel = 11
	f.target.connectionTownActorOwnerChannel = 11
	seedActiveGuildStatBenefitForTest(t, s, repos, "29")

	// Confirm town state (runtime == nil, inDungeon == false) and arm the real
	// town post-transition cursor immediately before GuildBuffsSent.
	if sessionInDungeon(f.target) {
		t.Fatal("expected viewer to start in town")
	}
	armTownPostTransitionAtStage(f.target, currentTownPostTransitionSkillSent)
	f.targetConn.write.Reset()

	// Hold session.dungeon.mu from another goroutine while keeping runtime == nil
	// (modeling an ordinary town reader such as currentTownEnterSelectReady or
	// sessionInDungeon overlapping restoreCurrentGuildBuffProjection).
	muLocked := make(chan struct{})
	muRelease := make(chan struct{})
	muReleased := make(chan struct{})
	go func() {
		f.target.dungeon.mu.Lock()
		close(muLocked)
		<-muRelease
		f.target.dungeon.mu.Unlock()
		close(muReleased)
	}()
	select {
	case <-muLocked:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out acquiring session.dungeon.mu in contender goroutine")
	}

	restoreDone := make(chan error, 1)
	go func() {
		restoreDone <- s.sendCurrentTownPostTransitionPlayerStateLocked(f.target, "test_dungeon_mu_contention")
	}()

	// Must complete without blocking on dungeon.mu.
	select {
	case err := <-restoreDone:
		close(muRelease)
		<-muReleased
		if err != nil {
			t.Fatalf("sendCurrentTownPostTransitionPlayerStateLocked failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		close(muRelease)
		<-muReleased
		t.Fatal("town post-transition buff restore blocked on contended dungeon.mu")
	}

	raw := f.targetConn.write.Bytes()
	if got := countWirePacketsByClassAndMsg(t, raw, 0, 487); got != 1 {
		t.Fatalf("expected 1 op487 guild buff frame under town dungeon.mu contention, got %d", got)
	}
	if f.target.townPostTransition.stage != currentTownPostTransitionComplete {
		t.Fatalf("expected townPostTransition stage complete after actual op487 send, got %d", f.target.townPostTransition.stage)
	}
	f.target.guildBuffs.mu.Lock()
	projected := f.target.guildBuffs.buffs[0].Value
	f.target.guildBuffs.mu.Unlock()
	if projected != 167 {
		t.Fatalf("expected guild buff 167 projected, got %d", projected)
	}
}

func TestGuildBenefitExpirySurvivesDungeonMuContention(t *testing.T) {
	f, repos, _ := setupP1WeddingGuildRosterFixture(t)
	s := f.service
	ctx := context.Background()
	f.target.channel.ID = 11
	f.target.townActorOwnerChannel = 11
	f.target.connectionTownActorOwnerChannel = 11
	seedActiveGuildStatBenefitForTest(t, s, repos, "29")

	// Project the active buff first so expiry must emit op488 removal.
	reg, err := dnfguild.Load(ctx, repos.Settings)
	if err != nil {
		t.Fatal(err)
	}
	g, _, ok := reg.GuildForCharacter("29")
	if !ok {
		t.Fatal("missing guild for viewer 29")
	}
	f.targetConn.write.Reset()
	if err := s.writeCurrentGuildBuffProjection(f.target, g, true); err != nil {
		t.Fatalf("initial buff projection failed: %v", err)
	}
	if got := countWirePacketsByClassAndMsg(t, f.targetConn.write.Bytes(), 0, 487); got != 1 {
		t.Fatalf("expected initial op487, got %d", got)
	}

	// Expire the stat benefit in storage.
	b := g.Benefits[3]
	b.ExpiresAt = s.gameplayNow().Add(-time.Minute)
	g.Benefits[3] = b
	if err := dnfguild.Save(ctx, repos.Settings, reg, s.gameplayNow()); err != nil {
		t.Fatal(err)
	}

	peer, bound := s.boundGameSessionCharacterSnapshot(f.target)
	if !bound {
		t.Fatal("missing bound snapshot for viewer 29")
	}
	if sessionInDungeon(f.target) {
		t.Fatal("expected viewer in town")
	}
	f.targetConn.write.Reset()

	// Hold session.dungeon.mu from another goroutine while runtime == nil.
	muLocked := make(chan struct{})
	muRelease := make(chan struct{})
	muReleased := make(chan struct{})
	go func() {
		f.target.dungeon.mu.Lock()
		close(muLocked)
		<-muRelease
		f.target.dungeon.mu.Unlock()
		close(muReleased)
	}()
	select {
	case <-muLocked:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out acquiring session.dungeon.mu in contender goroutine")
	}

	expiryDone := make(chan struct{})
	go func() {
		s.expireCurrentGuildBenefit(peer)
		close(expiryDone)
	}()

	select {
	case <-expiryDone:
		close(muRelease)
		<-muReleased
	case <-time.After(3 * time.Second):
		close(muRelease)
		<-muReleased
		t.Fatal("expireCurrentGuildBenefit blocked on contended dungeon.mu")
	}

	raw := f.targetConn.write.Bytes()
	if got := countWirePacketsByClassAndMsg(t, raw, 0, 488); got != 1 {
		t.Fatalf("expected 1 op488 removal frame from expireCurrentGuildBenefit under town dungeon.mu contention, got %d", got)
	}
	if got := countWirePacketsByClassAndMsg(t, raw, 0, 70); got != 1 {
		t.Fatalf("expected 1 op70 management refresh from expireCurrentGuildBenefit, got %d", got)
	}
	f.target.guildBuffs.mu.Lock()
	remaining := f.target.guildBuffs.buffs[0].Value
	f.target.guildBuffs.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected expired guild buff cleared to 0, got %d", remaining)
	}
}

// Round 2 P2 #2: Real op135 character rename (handleCurrentCharacterRename)
// must invalidate clientGuildRosterCache and fence concurrent cold RR reads
// via characterRenameGate so neither hot cache nor an older RR snapshot can
// keep serving the pre-rename name.
func TestClientGuildRosterCacheOp135RenameInvalidation(t *testing.T) {
	const (
		renamePeerID  = "110"
		renameAccount = "dnf:110"
		renameOldName = "旧名字"
		renameNewName = "新角色名"
	)

	setupRenameFixture := func(t *testing.T) (*townPartyActorHPFixture, dnfrepo.Group, *gameSession, *bufferConn) {
		t.Helper()
		t.Setenv(characterRenameLegacyEnv, "")
		f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
		s := f.service
		ctx := context.Background()

		// Build a coherent memory group with CharacterCreate (required by characterdata.Rename)
		// alongside Character, Settings, and Guild.
		coherent := dnfrepomemory.NewMemoryGroup()
		for _, id := range []string{"29", "17"} {
			c, found, err := repos.Character.Load(ctx, id)
			if err != nil || !found {
				t.Fatalf("load char %s: found=%v err=%v", id, found, err)
			}
			if id == "29" {
				c.Stats["wedding_v1_phase"] = int64(wedding.Single)
			}
			if err := coherent.Character.Save(ctx, c); err != nil {
				t.Fatal(err)
			}
		}
		regRec, found, err := repos.Settings.Load(ctx, dnfrepo.GuildRegistryScope)
		if err != nil || !found {
			t.Fatalf("load guild registry: found=%v err=%v", found, err)
		}
		if err := coherent.Settings.Save(ctx, regRec); err != nil {
			t.Fatal(err)
		}

		// Seed guild member 110 with rename entitlement at character select
		// (unselected: not in s.gameSessions[110], matching real op135 flow).
		peerRec := dnfrepo.CloneCharacter(viewer)
		peerRec.CharacterID = renamePeerID
		peerRec.AccountID = renameAccount
		peerRec.Name = renameOldName
		peerRec.Slot = 3
		peerRec.Level = 90
		peerRec.Stats = map[string]int64{
			characterdata.RenameEntitlementStat:        1,
			characterdata.RenameMinimumLevelStat:       1,
			characterdata.RenameCooldownSecondsStat:    0,
			characterdata.RenameReservationSecondsStat: 0,
			"delete_flag": 0,
		}
		if err := coherent.Character.Save(ctx, peerRec); err != nil {
			t.Fatal(err)
		}
		reg, err := dnfguild.Load(ctx, coherent.Settings)
		if err != nil {
			t.Fatal(err)
		}
		g, _, ok := reg.GuildForCharacter("29")
		if !ok {
			t.Fatal("missing guild for viewer 29")
		}
		if _, err := reg.JoinDirect(g.ID, peerRec, s.gameplayNow()); err != nil {
			t.Fatal(err)
		}
		if err := dnfguild.Save(ctx, coherent.Settings, reg, s.gameplayNow()); err != nil {
			t.Fatal(err)
		}

		repos.Character = coherent.Character
		repos.Settings = coherent.Settings
		repos.Guild = coherent.Guild
		repos.CharacterCreate = coherent.CharacterCreate
		repos.CharacterAssets = coherent.CharacterAssets
		s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }
		f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11

		row110, found, err := repos.Character.Load(ctx, renamePeerID)
		if err != nil || !found {
			t.Fatalf("reload peer 110: found=%v err=%v", found, err)
		}
		selectorConn := &bufferConn{}
		selectorSess := &gameSession{
			conn:                selectorConn,
			connID:              "op135-rename-peer110",
			accountID:           renameAccount,
			accountFromToken:    true,
			loginPacketSeen:     true,
			selectedCharacterID: 0,
			currentRenameRoster: []dnfrepo.CharacterRecord{row110},
		}
		return f, repos, selectorSess, selectorConn
	}

	t.Run("hot_cache_invalidated_on_op135_rename", func(t *testing.T) {
		f, repos, selectorSess, selectorConn := setupRenameFixture(t)
		s := f.service
		ctx := context.Background()

		// 1. Viewer warms clientGuildRosterCache and observes the old name.
		f.targetConn.write.Reset()
		if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
			t.Fatalf("warm guild roster open failed: %v", err)
		}
		warmReply := guildReply(t, f.target, uint16(dnfenum.CmdPacketGuildAllMemberList))
		if !bytes.Contains(warmReply, rosterNameBytes(renameOldName)) {
			t.Fatalf("warm roster missing pre-rename name %q", renameOldName)
		}
		if bytes.Contains(warmReply, rosterNameBytes(renameNewName)) {
			t.Fatalf("warm roster unexpectedly contained %q before rename", renameNewName)
		}

		// 2. Target renames via real op135 handler (handleCurrentCharacterRename).
		selectorConn.write.Reset()
		body := bridge135Body(t, 0, renameOldName, renameNewName, 1)
		if err := s.handleCurrentCharacterRename(selectorSess, body); err != nil {
			t.Fatalf("handleCurrentCharacterRename failed: %v", err)
		}
		requireBridge135Ack(t, selectorConn, []byte{1})
		stored, found, err := repos.Character.Load(ctx, renamePeerID)
		if err != nil || !found || stored.Name != renameNewName {
			t.Fatalf("rename did not commit in repo: found=%v name=%q err=%v", found, stored.Name, err)
		}

		// 3. Viewer opens guild roster within the 3s cache TTL -> MUST see new name!
		f.targetConn.write.Reset()
		if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
			t.Fatalf("post-rename guild roster open failed: %v", err)
		}
		postReply := guildReply(t, f.target, uint16(dnfenum.CmdPacketGuildAllMemberList))
		if !bytes.Contains(postReply, rosterNameBytes(renameNewName)) {
			t.Fatalf("post-rename roster missing new name %q (hot cache was not invalidated)", renameNewName)
		}
		if bytes.Contains(postReply, rosterNameBytes(renameOldName)) {
			t.Fatalf("post-rename roster still returned stale old name %q", renameOldName)
		}
	})

	t.Run("cold_rr_snapshot_race_with_op135_rename", func(t *testing.T) {
		f, repos, selectorSess, selectorConn := setupRenameFixture(t)
		s := f.service
		ctx := context.Background()

		// Wrap GuildReadUnitOfWork with RR-pinned character snapshots so the paused
		// cold read still sees the pre-rename name after live DB commits the rename.
		baseReader, ok := repos.Guild.(dnfrepo.GuildReadUnitOfWork)
		if !ok {
			t.Fatal("repos.Guild does not implement GuildReadUnitOfWork")
		}
		repos.Guild = &rrSnapshotGuildReadUOW{
			GuildUnitOfWork: repos.Guild,
			reader:          baseReader,
			charRepo:        repos.Character,
			snapshotIDs:     []string{"17", "29", renamePeerID},
		}
		s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

		// Pause cold build strictly AFTER ReadGuildMembership (RR snapshot pinned!)
		// and strictly BEFORE lookupOrStartHydrate.
		lookupEntered := make(chan struct{})
		lookupRelease := make(chan struct{})
		var lookupOnce sync.Once
		origLookupHook := testBeforeClientGuildRosterCacheLookupHook
		testBeforeClientGuildRosterCacheLookupHook = func() {
			lookupOnce.Do(func() {
				close(lookupEntered)
				<-lookupRelease
			})
		}
		t.Cleanup(func() { testBeforeClientGuildRosterCacheLookupHook = origLookupHook })

		bound, ok := s.boundGameSessionCharacterSnapshot(f.target)
		if !ok {
			t.Fatal("missing bound viewer")
		}
		coldDone := make(chan struct {
			g   *dnfguild.Guild
			err error
		}, 1)
		go func() {
			g, _, callErr := s.readCurrentGuildDisplayClientCached(ctx, bound)
			coldDone <- struct {
				g   *dnfguild.Guild
				err error
			}{g: g, err: callErr}
		}()

		select {
		case <-lookupEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for pre-lookup gate after ReadGuildMembership")
		}

		// Target commits real op135 rename while cold RR read is paused.
		selectorConn.write.Reset()
		body := bridge135Body(t, 0, renameOldName, renameNewName, 1)
		if err := s.handleCurrentCharacterRename(selectorSess, body); err != nil {
			close(lookupRelease)
			t.Fatalf("handleCurrentCharacterRename failed: %v", err)
		}
		requireBridge135Ack(t, selectorConn, []byte{1})

		// Resume cold build: its pinned RR snapshot observed the old name, so it
		// MUST NOT publish that stale snapshot into clientGuildRosterCache.
		close(lookupRelease)
		coldRes := <-coldDone
		if coldRes.err != nil {
			t.Fatalf("cold build failed: %v", coldRes.err)
		}
		if coldRes.g.Members[renamePeerID].Name != renameOldName {
			t.Fatalf("sanity check failed: expected cold RR snapshot to see %q, got %q",
				renameOldName, coldRes.g.Members[renamePeerID].Name)
		}

		// Subsequent client roster open MUST see the new name (not cached old name).
		f.targetConn.write.Reset()
		if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
			t.Fatalf("subsequent client roster open failed: %v", err)
		}
		postReply := guildReply(t, f.target, uint16(dnfenum.CmdPacketGuildAllMemberList))
		if !bytes.Contains(postReply, rosterNameBytes(renameNewName)) {
			t.Fatalf("subsequent roster missing new name %q (cold RR snapshot poisoned cache)", renameNewName)
		}
		if bytes.Contains(postReply, rosterNameBytes(renameOldName)) {
			t.Fatalf("subsequent roster still returned stale old name %q", renameOldName)
		}
		freshGuild, _, err := s.readCurrentGuildDisplayClientCached(ctx, bound)
		if err != nil {
			t.Fatalf("fresh cached read failed: %v", err)
		}
		if got := freshGuild.Members[renamePeerID].Name; got != renameNewName {
			t.Fatalf("fresh cached guild member %s name = %q, want %q", renamePeerID, got, renameNewName)
		}
		if got := s.characterRenameGate.inFlight.Load(); got != 0 {
			t.Fatalf("expected characterRenameGate.inFlight == 0, got %d", got)
		}
	})
}
