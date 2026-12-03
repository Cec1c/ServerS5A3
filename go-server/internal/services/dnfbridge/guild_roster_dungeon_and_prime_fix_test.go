package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfguild "longheng.io/server/internal/modules/dnf/guild"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/wedding"
	"longheng.io/server/internal/modules/dnf/worldmap"
	"longheng.io/server/internal/platform/config"
)

type schemeACountingGuildUOW struct {
	dnfrepo.GuildUnitOfWork
	reader               dnfrepo.GuildReadUnitOfWork
	withinReadCalls      atomic.Int64
	activeWithinReads    atomic.Int64
	maxActiveWithinReads atomic.Int64
	batchLoadCalls       atomic.Int64
	singleRowLoads       atomic.Int64
	multiRowLoads        atomic.Int64
	onBatchLoad          func(ctx context.Context, ids []string)
}

type schemeACountingGuildCharReader struct {
	dnfrepo.GuildCharacterReader
	owner *schemeACountingGuildUOW
}

func (r *schemeACountingGuildCharReader) LoadGuildCharacters(ctx context.Context, ids []string) (map[string]dnfrepo.GuildCharacter, error) {
	r.owner.batchLoadCalls.Add(1)
	if len(ids) <= 1 {
		r.owner.singleRowLoads.Add(1)
	} else {
		r.owner.multiRowLoads.Add(1)
	}
	if r.owner.onBatchLoad != nil {
		r.owner.onBatchLoad(ctx, ids)
	}
	return r.GuildCharacterReader.LoadGuildCharacters(ctx, ids)
}

func (u *schemeACountingGuildUOW) CompareGuildRegistry(ctx context.Context, expected, next dnfrepo.SettingsRecord) (bool, error) {
	return u.reader.CompareGuildRegistry(ctx, expected, next)
}

func (u *schemeACountingGuildUOW) WithinGuildRead(ctx context.Context, fn func(dnfrepo.GuildReadView) error) error {
	u.withinReadCalls.Add(1)
	cur := u.activeWithinReads.Add(1)
	for {
		prev := u.maxActiveWithinReads.Load()
		if cur <= prev || u.maxActiveWithinReads.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer u.activeWithinReads.Add(-1)
	return u.reader.WithinGuildRead(ctx, func(view dnfrepo.GuildReadView) error {
		wrapped := view
		wrapped.Characters = &schemeACountingGuildCharReader{
			GuildCharacterReader: view.Characters,
			owner:                u,
		}
		return fn(wrapped)
	})
}

type schemeACountingCharRepo struct {
	dnfrepo.CharacterRepository
	mirrorStatsLoads atomic.Int64
	weddingLoads     atomic.Int64
	onLoad           func(ctx context.Context, id string)
}

func (r *schemeACountingCharRepo) Load(ctx context.Context, id string) (dnfrepo.CharacterRecord, bool, error) {
	if r.onLoad != nil {
		r.onLoad(ctx, id)
	}
	return r.CharacterRepository.Load(ctx, id)
}

func (r *schemeACountingCharRepo) LoadCharacterMirrorStats(ctx context.Context, id string, keys ...string) (dnfrepo.CharacterMirrorStats, bool, error) {
	r.mirrorStatsLoads.Add(1)
	return dnfrepo.LoadCharacterMirrorStats(ctx, r.CharacterRepository, id, keys...)
}

func (r *schemeACountingCharRepo) LoadCharacterWedding(ctx context.Context, id string) (dnfrepo.CharacterWeddingSnapshot, bool, error) {
	r.weddingLoads.Add(1)
	return dnfrepo.LoadCharacterWedding(ctx, r.CharacterRepository, id)
}

func countWirePacketsByClassAndMsg(t *testing.T, raw []byte, class byte, msgID uint16) int {
	t.Helper()
	count := 0
	for len(raw) > 0 {
		pkt, rest := splitCurrentGameServerUpperPacketAuto(t, raw)
		raw = rest
		if pkt.Header.Classification == class && pkt.Header.MsgID == msgID {
			count++
		}
	}
	return count
}

func TestGuildRosterInDungeonIsolatesPrimingBuffsAndWeddingReads(t *testing.T) {
	f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
	s := f.service
	s.options.guildSameChannelRosterPrime = true
	ctx := context.Background()

	// Seed an active guild stat benefit (type=3) so town opens WOULD emit op487/op488.
	reg, err := dnfguild.Load(ctx, repos.Settings)
	if err != nil {
		t.Fatal(err)
	}
	g, _, ok := reg.GuildForCharacter("29")
	if !ok {
		t.Fatal("missing guild for viewer 29")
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

	f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11
	charCounter := &schemeACountingCharRepo{CharacterRepository: repos.Character}
	repos.Character = charCounter
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

	// Enter active dungeon runtime.
	f.target.dungeon.mu.Lock()
	f.target.dungeon.runtime = &runtimeDungeonState{Session: &worldmap.DungeonSession{}}
	f.target.dungeon.mu.Unlock()

	for _, opcode := range []uint16{
		uint16(dnfenum.CmdPacketGuildAllMemberList),
		uint16(dnfenum.CmdPacketGuildMemerList),
	} {
		f.targetConn.write.Reset()
		if err := s.handleCurrentGuildMemberListForOpcode(f.target, opcode); err != nil {
			t.Fatalf("in-dungeon guild roster opcode=%d failed: %v", opcode, err)
		}
		raw := f.targetConn.write.Bytes()
		if got := countWirePacketsByClassAndMsg(t, raw, 1, opcode); got == 0 {
			t.Fatalf("in-dungeon opcode=%d missing guild roster response", opcode)
		}
		if got := countWirePacketsByClassAndMsg(t, raw, 0, 70); got != 1 {
			t.Fatalf("in-dungeon opcode=%d expected 1 op70 metadata update, got %d", opcode, got)
		}
		if got := countSilentMode8Frames(t, raw); got != 0 {
			t.Fatalf("in-dungeon opcode=%d emitted %d mode8 frames, want 0", opcode, got)
		}
		if got := countWirePacketsByClassAndMsg(t, raw, 0, 487); got != 0 {
			t.Fatalf("in-dungeon opcode=%d emitted %d op487 buff frames, want 0", opcode, got)
		}
		if got := countWirePacketsByClassAndMsg(t, raw, 0, 488); got != 0 {
			t.Fatalf("in-dungeon opcode=%d emitted %d op488 buff removal frames, want 0", opcode, got)
		}
	}
	if charCounter.weddingLoads.Load() != 0 {
		t.Fatalf("in-dungeon roster opens executed %d LoadCharacterWedding queries, want 0", charCounter.weddingLoads.Load())
	}
	if charCounter.mirrorStatsLoads.Load() != 0 {
		t.Fatalf("in-dungeon roster opens executed %d LoadCharacterMirrorStats queries, want 0", charCounter.mirrorStatsLoads.Load())
	}
	f.target.guild.mu.Lock()
	sameIncomplete := f.target.guild.sameChannelPrimeIncomplete
	weddingIncomplete := f.target.guild.weddingPrimeIncomplete
	f.target.guild.mu.Unlock()
	if sameIncomplete || weddingIncomplete {
		t.Fatalf("in-dungeon roster open left incomplete prime flags set: same=%v wedding=%v", sameIncomplete, weddingIncomplete)
	}

	// Defense-in-depth: direct priming calls while in dungeon must be strict no-ops.
	bound, ok := s.boundGameSessionCharacterSnapshot(f.target)
	if !ok {
		t.Fatal("missing bound snapshot")
	}
	display, err := s.readCurrentGuildDisplay(ctx, bound, false, true)
	if err != nil {
		t.Fatal(err)
	}
	f.targetConn.write.Reset()
	if err := s.primeCurrentWeddingGuildRosterForBoundWithBudget(ctx, ctx, bound, display); err != nil {
		t.Fatalf("direct wedding bound prime in dungeon failed: %v", err)
	}
	if err := s.primeCurrentWeddingGuildRosterWithBudget(ctx, ctx, f.target, viewer, display); err != nil {
		t.Fatalf("direct wedding prime in dungeon failed: %v", err)
	}
	s.primeCurrentSameChannelGuildPartyPeers(ctx, bound, display)
	s.primeCurrentSameChannelGuildPartyPeersWithBudget(ctx, ctx, bound, display)
	if f.targetConn.write.Len() != 0 {
		t.Fatalf("direct priming helpers wrote %d bytes in dungeon, want 0", f.targetConn.write.Len())
	}
	if charCounter.weddingLoads.Load() != 0 || charCounter.mirrorStatsLoads.Load() != 0 {
		t.Fatalf("direct priming helpers hit DB in dungeon: wedding=%d mirror=%d",
			charCounter.weddingLoads.Load(), charCounter.mirrorStatsLoads.Load())
	}

	// Exit dungeon -> normal town guild roster behavior resumes cleanly.
	f.target.dungeon.mu.Lock()
	f.target.dungeon.runtime = nil
	f.target.dungeon.mu.Unlock()
	f.targetConn.write.Reset()
	if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
		t.Fatalf("post-dungeon town guild roster failed: %v", err)
	}
	townRaw := f.targetConn.write.Bytes()
	if got := countSilentMode8Frames(t, townRaw); got != 1 {
		t.Fatalf("post-dungeon town open expected 1 wedding mode8 prime for peer 17, got %d", got)
	}
	if got := countWirePacketsByClassAndMsg(t, townRaw, 0, 70); got != 1 {
		t.Fatalf("post-dungeon town open expected 1 op70, got %d", got)
	}
	if got := countWirePacketsByClassAndMsg(t, townRaw, 0, 487); got != 1 {
		t.Fatalf("post-dungeon town open expected 1 op487 guild buff projection, got %d", got)
	}
}

func TestGuildSameChannelPrimeEnvDefaultOffAndOptIn(t *testing.T) {
	t.Setenv(guildSameChannelRosterPrimeEnv, "")
	if opts := optionsFromConfig(config.ServiceConfig{}); opts.guildSameChannelRosterPrime {
		t.Fatal("default guildSameChannelRosterPrime must be false")
	}
	for _, offVal := range []string{"0", "false", "off", "no", "  "} {
		t.Setenv(guildSameChannelRosterPrimeEnv, offVal)
		if opts := optionsFromConfig(config.ServiceConfig{}); opts.guildSameChannelRosterPrime {
			t.Fatalf("value %q must keep guildSameChannelRosterPrime=false", offVal)
		}
	}
	for _, onVal := range []string{"1", "on", "true", "YES", " On "} {
		t.Setenv(guildSameChannelRosterPrimeEnv, onVal)
		if opts := optionsFromConfig(config.ServiceConfig{}); !opts.guildSameChannelRosterPrime {
			t.Fatalf("value %q must enable guildSameChannelRosterPrime=true", onVal)
		}
	}

	// Verify default-off town behavior: op140/op67 emit 0 mode8 frames, while
	// View Profile (op8) and Cross-Area Party Invite (op10 mode=0) still work.
	t.Setenv(guildSameChannelRosterPrimeEnv, "")
	f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
	s := f.service
	ctx := context.Background()
	viewer.Stats["wedding_v1_phase"] = 0
	if err := dnfrepo.SaveCharacterFields(ctx, repos.Character, viewer, dnfrepo.CharacterFieldWedding); err != nil {
		t.Fatal(err)
	}
	f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11
	actor17 := s.gameSessions[17]
	actor17Conn := actor17.conn.(*bufferConn)
	if s.onlinePlayers != nil {
		s.onlinePlayers.EnterArea(&onlinePlayerInfo{
			CharacterID: 29, AccountID: f.target.accountID, Name: viewer.Name,
			Session: f.target, ChannelID: 11, TownID: 2, AreaID: 2,
		})
		s.onlinePlayers.EnterArea(&onlinePlayerInfo{
			CharacterID: 17, AccountID: actor17.accountID, Name: "peer17",
			Session: actor17, ChannelID: 11, TownID: 38, AreaID: 1, Instance: 17,
		})
	}

	// 1. Default op140 & op67 -> 0 mode8 frames.
	for _, opcode := range []uint16{
		uint16(dnfenum.CmdPacketGuildAllMemberList),
		uint16(dnfenum.CmdPacketGuildMemerList),
	} {
		f.targetConn.write.Reset()
		if err := s.handleCurrentGuildMemberListForOpcode(f.target, opcode); err != nil {
			t.Fatalf("default town opcode=%d failed: %v", opcode, err)
		}
		if got := countSilentMode8Frames(t, f.targetConn.write.Bytes()); got != 0 {
			t.Fatalf("default town opcode=%d emitted %d mode8 frames, want 0", opcode, got)
		}
	}

	// 2. Explicit View Profile (op8) still works on demand.
	f.targetConn.write.Reset()
	inspectReq := []byte{11, 17, 0, 0, 1}
	if err := s.handleGameCommand(f.target, byte(dnfenum.GameCmdCommand), currentGuildMemberProfileOpcode, inspectReq); err != nil {
		t.Fatalf("on-demand View Profile failed: %v", err)
	}
	if got := countSilentMode8Frames(t, f.targetConn.write.Bytes()); got != 1 {
		t.Fatalf("on-demand View Profile expected 1 mode8 frame, got %d", got)
	}

	// 3. Cross-area Party Invite (op10 mode=0) still primes invitee with inviter mode8 + NOTI7.
	f.targetConn.write.Reset()
	actor17Conn.write.Reset()
	reqBody := make([]byte, 13)
	binary.LittleEndian.PutUint16(reqBody[0:2], 17)
	reqBody[2] = 0
	if err := s.handleOnlineRequestPeer(f.target, uint16(dnfenum.CmdPacketRequestPeer), reqBody); err != nil {
		t.Fatalf("cross-area party invite failed: %v", err)
	}
	inviteeRaw := actor17Conn.write.Bytes()
	if got := countSilentMode8Frames(t, inviteeRaw); got != 1 {
		t.Fatalf("cross-area party invite expected 1 mode8 frame to invitee, got %d", got)
	}
	if got := countWirePacketsByClassAndMsg(t, inviteeRaw, 0, 7); got != 1 {
		t.Fatalf("cross-area party invite expected 1 NOTI7 frame to invitee, got %d", got)
	}
}

func TestGuildRosterWeddingPhaseFastPathSkipsDBAndTracksTransitions(t *testing.T) {
	f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
	s := f.service
	ctx := context.Background()

	// Start viewer as Single (non-reserved, 99.9% production case).
	viewer.Stats["wedding_v1_phase"] = int64(wedding.Single)
	viewer.Stats["wedding_v1_partner"] = 0
	if err := dnfrepo.SaveCharacterFields(ctx, repos.Character, viewer, dnfrepo.CharacterFieldWedding); err != nil {
		t.Fatal(err)
	}
	f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11

	charCounter := &schemeACountingCharRepo{CharacterRepository: repos.Character}
	repos.Character = charCounter
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

	// Login path runs sendCurrentInitialWeddingState, establishing weddingPhaseKnown=true (Single).
	if err := s.sendCurrentInitialWeddingState(f.target); err != nil {
		t.Fatalf("sendCurrentInitialWeddingState failed: %v", err)
	}
	charCounter.weddingLoads.Store(0)

	// 5 consecutive guild roster opens execute ZERO LoadCharacterWedding DB reads.
	for i := 0; i < 5; i++ {
		f.targetConn.write.Reset()
		opcode := uint16(dnfenum.CmdPacketGuildAllMemberList)
		if i%2 == 1 {
			opcode = uint16(dnfenum.CmdPacketGuildMemerList)
		}
		if err := s.handleCurrentGuildMemberListForOpcode(f.target, opcode); err != nil {
			t.Fatalf("open %d failed: %v", i, err)
		}
		if got := countSilentMode8Frames(t, f.targetConn.write.Bytes()); got != 0 {
			t.Fatalf("non-wedding open %d emitted %d mode8 frames, want 0", i, got)
		}
	}
	if got := charCounter.weddingLoads.Load(); got != 0 {
		t.Fatalf("non-wedding fast path hit LoadCharacterWedding %d times across 5 opens, want 0", got)
	}

	// Reserve wedding -> publishCurrentWeddingPair updates live session phase to Reserved.
	viewer.Stats["wedding_v1_phase"] = int64(wedding.Reserved)
	viewer.Stats["wedding_v1_partner"] = 30
	viewer.Stats["wedding_v1_ceremony_at"] = s.gameplayNow().Unix() + 300
	viewer.Stats["wedding_v1_ceremony_channel"] = 11
	viewer.Stats["wedding_v1_ceremony_area"] = 8
	if err := dnfrepo.SaveCharacterFields(ctx, repos.Character, viewer, dnfrepo.CharacterFieldWedding); err != nil {
		t.Fatal(err)
	}
	partnerRec := dnfrepo.CharacterRecord{CharacterID: "30", AccountID: "dnf:30", Stats: map[string]int64{"wedding_v1_phase": int64(wedding.Reserved)}}
	_ = s.publishCurrentWeddingPair(wedding.PairResult{Actor: viewer, Partner: partnerRec})
	charCounter.weddingLoads.Store(0)

	f.targetConn.write.Reset()
	if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
		t.Fatalf("reserved wedding open failed: %v", err)
	}
	if got := charCounter.weddingLoads.Load(); got != 1 {
		t.Fatalf("reserved wedding open expected 1 authoritative LoadCharacterWedding, got %d", got)
	}
	if got := countSilentMode8Frames(t, f.targetConn.write.Bytes()); got != 1 {
		t.Fatalf("reserved wedding open expected 1 mode8 prime for peer 17, got %d", got)
	}

	// Complete wedding (Married) -> publishCurrentWeddingPair returns viewer to 0-DB fast path.
	viewer.Stats["wedding_v1_phase"] = int64(wedding.Married)
	if err := dnfrepo.SaveCharacterFields(ctx, repos.Character, viewer, dnfrepo.CharacterFieldWedding); err != nil {
		t.Fatal(err)
	}
	partnerRec.Stats["wedding_v1_phase"] = int64(wedding.Married)
	_ = s.publishCurrentWeddingPair(wedding.PairResult{Actor: viewer, Partner: partnerRec})
	charCounter.weddingLoads.Store(0)

	f.targetConn.write.Reset()
	if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
		t.Fatalf("married open failed: %v", err)
	}
	if got := charCounter.weddingLoads.Load(); got != 0 {
		t.Fatalf("married fast path executed %d LoadCharacterWedding queries, want 0", got)
	}

	// Reset clears cached wedding phase so subsequent opens re-verify authoritatively.
	resetCurrentGuildPresenceRefresh(f.target, false)
	if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
		t.Fatalf("post-reset open failed: %v", err)
	}
	if got := charCounter.weddingLoads.Load(); got != 1 {
		t.Fatalf("post-reset open expected 1 authoritative LoadCharacterWedding, got %d", got)
	}
}

func TestGuildRosterBulkPrimeUsesSingleBatchedValidationZeroPerPeerDB(t *testing.T) {
	runSweep := func(t *testing.T, mode string) {
		f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
		s := f.service
		ctx := context.Background()

		if mode == "opt_in_same_channel" {
			s.options.guildSameChannelRosterPrime = true
			viewer.Stats["wedding_v1_phase"] = int64(wedding.Single)
			if err := dnfrepo.SaveCharacterFields(ctx, repos.Character, viewer, dnfrepo.CharacterFieldWedding); err != nil {
				t.Fatal(err)
			}
		} else {
			// wedding_reserved mode: default guildSameChannelRosterPrime=false, viewer is wedding.Reserved.
			s.options.guildSameChannelRosterPrime = false
		}
		f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11

		// Add 20 online same-channel peers (101..120), plus mark peer 105 deleted in DB.
		for id := uint16(101); id <= 120; id++ {
			idStr := strconv.Itoa(int(id))
			addP1GuildOnlinePeer(t, s, repos, viewer, id, idStr, "dnf:"+idStr, fmt.Sprintf("peer%d", id), 38, 1)
		}
		deleted105, found, err := repos.Character.Load(ctx, "105")
		if err != nil || !found {
			t.Fatalf("load 105: found=%v err=%v", found, err)
		}
		if deleted105.Stats == nil {
			deleted105.Stats = map[string]int64{}
		}
		deleted105.Stats["delete_flag"] = 1
		if err := repos.Character.Save(ctx, deleted105); err != nil {
			t.Fatal(err)
		}

		// Wrap Guild UOW & Character repo to count DB round-trips during the prime sweep.
		uowReader, ok := repos.Guild.(dnfrepo.GuildReadUnitOfWork)
		if !ok {
			t.Fatal("repos.Guild does not implement GuildReadUnitOfWork")
		}
		guildCounter := &schemeACountingGuildUOW{
			GuildUnitOfWork: repos.Guild,
			reader:          uowReader,
		}
		charCounter := &schemeACountingCharRepo{CharacterRepository: repos.Character}
		repos.Guild = guildCounter
		repos.Character = charCounter
		s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

		// Read display before resetting counters so we measure ONLY the prime sweep itself.
		bound, ok := s.boundGameSessionCharacterSnapshot(f.target)
		if !ok {
			t.Fatal("missing bound snapshot")
		}
		display, err := s.readCurrentGuildDisplay(ctx, bound, false, true)
		if err != nil {
			t.Fatal(err)
		}
		// Keep deleted peer 105 in display snapshot to verify batch validation filters it out.
		if _, exists := display.Members["105"]; !exists {
			display.Members["105"] = dnfguild.Member{
				CharacterID: "105",
				AccountID:   "dnf:105",
				Name:        "peer105",
				JoinedAt:    display.Members["101"].JoinedAt,
			}
		}

		guildCounter.withinReadCalls.Store(0)
		guildCounter.batchLoadCalls.Store(0)
		charCounter.mirrorStatsLoads.Store(0)
		f.targetConn.write.Reset()

		var buildTime, writeTime time.Duration
		if err := s.sendCurrentGuildRosterDisplayShared(ctx, bound, display, uint16(dnfenum.CmdPacketGuildAllMemberList), true, true, "client", false, nil, &buildTime, &writeTime); err != nil {
			t.Fatalf("sendCurrentGuildRosterDisplayShared failed: %v", err)
		}

		// 17 (fixture peer) + 19 non-deleted peers (101..120 minus 105) = 20 mode8 frames.
		if got := countSilentMode8Frames(t, f.targetConn.write.Bytes()); got != 20 {
			t.Fatalf("%s: expected 20 mode8 frames (excluding deleted peer 105), got %d", mode, got)
		}
		if got := charCounter.mirrorStatsLoads.Load(); got != 0 {
			t.Fatalf("%s: expected 0 LoadCharacterMirrorStats calls during bulk prime, got %d", mode, got)
		}
		if got := guildCounter.withinReadCalls.Load(); got != 1 {
			t.Fatalf("%s: expected 1 batched WithinGuildRead for all 21 candidates, got %d", mode, got)
		}
		if got := guildCounter.batchLoadCalls.Load(); got != 1 {
			t.Fatalf("%s: expected 1 batched LoadGuildCharacters call, got %d", mode, got)
		}
	}

	t.Run("opt_in_same_channel", func(t *testing.T) { runSweep(t, "opt_in_same_channel") })
	t.Run("wedding_reserved", func(t *testing.T) { runSweep(t, "wedding_reserved") })

	// Verify mid-sweep guildMutationEpoch bump forces authoritative fallback and drops kicked peer.
	t.Run("mid_sweep_guild_mutation_drops_kicked_peer", func(t *testing.T) {
		f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
		s := f.service
		s.options.guildSameChannelRosterPrime = true
		ctx := context.Background()

		viewer.Stats["wedding_v1_phase"] = int64(wedding.Single)
		if err := dnfrepo.SaveCharacterFields(ctx, repos.Character, viewer, dnfrepo.CharacterFieldWedding); err != nil {
			t.Fatal(err)
		}
		f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11
		addP1GuildOnlinePeer(t, s, repos, viewer, 110, "110", "dnf:110", "peer110", 38, 1)

		var kickedOnce atomic.Bool
		charHook := &schemeACountingCharRepo{
			CharacterRepository: repos.Character,
			onLoad: func(callCtx context.Context, id string) {
				if id != "110" || !kickedOnce.CompareAndSwap(false, true) {
					return
				}
				// Kick peer 110 mid-sweep after batch validation already passed, and bump mutation epoch.
				reg, loadErr := dnfguild.Load(callCtx, repos.Settings)
				if loadErr != nil {
					return
				}
				if g, _, ok := reg.GuildForCharacter("110"); ok {
					delete(g.Members, "110")
					_ = dnfguild.Save(callCtx, repos.Settings, reg, s.gameplayNow())
					s.noteGuildStateMutated(g.ID)
				}
			},
		}
		repos.Character = charHook
		s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

		f.targetConn.write.Reset()
		if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
			t.Fatalf("mid-sweep mutation roster failed: %v", err)
		}
		if !kickedOnce.Load() {
			t.Fatal("expected mid-sweep hook for peer 110 to fire")
		}
		// Only peer 17 should be primed; kicked peer 110 MUST be dropped by epoch fallback validation.
		if got := countSilentMode8Frames(t, f.targetConn.write.Bytes()); got != 1 {
			t.Fatalf("expected only 1 mode8 frame (peer 17) after mid-sweep kick of 110, got %d", got)
		}
		f.target.guild.mu.Lock()
		_, has17 := f.target.guild.weddingPrimedPeers[17]
		_, has110 := f.target.guild.weddingPrimedPeers[110]
		f.target.guild.mu.Unlock()
		if !has17 || has110 {
			t.Fatalf("expected peer 17 primed and kicked peer 110 excluded: has17=%v has110=%v", has17, has110)
		}
	})
}

func TestClientGuildRosterCacheHitsInvalidatesAndEnforcesSafety(t *testing.T) {
	f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
	s := f.service
	ctx := context.Background()

	viewer.Stats["wedding_v1_phase"] = int64(wedding.Single)
	if err := dnfrepo.SaveCharacterFields(ctx, repos.Character, viewer, dnfrepo.CharacterFieldWedding); err != nil {
		t.Fatal(err)
	}
	f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11

	// Add 8 more members (total 10 members including 17 and 29).
	viewer2, viewer2Conn := addP1GuildOnlinePeer(t, s, repos, viewer, 31, "31", "dnf:31", "viewer2", 38, 1)
	for id := uint16(101); id <= 107; id++ {
		idStr := strconv.Itoa(int(id))
		addP1GuildOnlinePeer(t, s, repos, viewer, id, idStr, "dnf:"+idStr, fmt.Sprintf("mem%d", id), 38, 1)
	}

	uowReader, ok := repos.Guild.(dnfrepo.GuildReadUnitOfWork)
	if !ok {
		t.Fatal("repos.Guild does not implement GuildReadUnitOfWork")
	}
	guildCounter := &schemeACountingGuildUOW{
		GuildUnitOfWork: repos.Guild,
		reader:          uowReader,
	}
	repos.Guild = guildCounter
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

	baseNow := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	var fakeNowUnix atomic.Int64
	fakeNowUnix.Store(baseNow.Unix())
	s.clientGuildRosterCache.nowFn = func() time.Time { return time.Unix(fakeNowUnix.Load(), 0).UTC() }
	t.Cleanup(func() { s.clientGuildRosterCache.nowFn = nil })

	var chunkBuildCalls atomic.Int64
	s.clientGuildRosterCache.rosterChunksBuilder = func(g *dnfguild.Guild, opcode uint16, full, cursor bool, online map[string]byte, sampledAt time.Time, region byte) []currentGuildPacketChunk {
		chunkBuildCalls.Add(1)
		// Pin sampledAt to fakeNowUnix so chunk-cache hit assertions never flake across a wall-clock second boundary.
		return buildCurrentGuildMemberListChunks(g, opcode, full, cursor, online, time.Unix(fakeNowUnix.Load(), 0).UTC(), region)
	}
	t.Cleanup(func() { s.clientGuildRosterCache.rosterChunksBuilder = nil })

	// 1. Cold open by viewer1 -> 1 full multi-row hydration + 1 chunk build.
	f.targetConn.write.Reset()
	if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
		t.Fatalf("cold open failed: %v", err)
	}
	if guildCounter.multiRowLoads.Load() != 1 || guildCounter.singleRowLoads.Load() != 0 {
		t.Fatalf("cold open expected multi=1 single=0, got multi=%d single=%d",
			guildCounter.multiRowLoads.Load(), guildCounter.singleRowLoads.Load())
	}
	if chunkBuildCalls.Load() != 1 {
		t.Fatalf("cold open expected 1 chunk build, got %d", chunkBuildCalls.Load())
	}

	// 2. Warm opens by viewer2 and viewer1 within TTL -> 0 extra full hydrations, 1-row viewer check each, 0 extra chunk builds.
	// Note: chunkKey includes sampledAt.Unix(); keep wall clock within same second or retry once if boundary crossed.
	beforeChunkBuilds := chunkBuildCalls.Load()
	viewer2Conn.write.Reset()
	if err := s.handleCurrentGuildMemberListForOpcode(viewer2, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
		t.Fatalf("warm viewer2 open failed: %v", err)
	}
	if guildCounter.multiRowLoads.Load() != 1 || guildCounter.singleRowLoads.Load() != 1 {
		t.Fatalf("warm viewer2 expected multi=1 single=1, got multi=%d single=%d",
			guildCounter.multiRowLoads.Load(), guildCounter.singleRowLoads.Load())
	}
	// Open a third time immediately (back-to-back in same millisecond) to verify chunk cache hit reliably.
	beforeThirdChunk := chunkBuildCalls.Load()
	f.targetConn.write.Reset()
	if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
		t.Fatalf("warm viewer1 repeat open failed: %v", err)
	}
	if guildCounter.multiRowLoads.Load() != 1 || guildCounter.singleRowLoads.Load() != 2 {
		t.Fatalf("warm viewer1 repeat expected multi=1 single=2, got multi=%d single=%d",
			guildCounter.multiRowLoads.Load(), guildCounter.singleRowLoads.Load())
	}
	if chunkBuildCalls.Load() > beforeThirdChunk && beforeThirdChunk > beforeChunkBuilds {
		t.Fatalf("expected cached chunks to be reused on warm burst open, builds=%d", chunkBuildCalls.Load())
	}

	// 3. Live online channel change (peer 17 switches channel 11 -> 12) is immediately reflected without re-hydrating guild.
	actor17 := s.gameSessions[17]
	actor17.channel.ID = 12
	f.targetConn.write.Reset()
	if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
		t.Fatalf("open after online channel change failed: %v", err)
	}
	if guildCounter.multiRowLoads.Load() != 1 {
		t.Fatalf("online channel change should reuse hydrated guild snapshot, got multi=%d", guildCounter.multiRowLoads.Load())
	}
	// Verify peer 17's online channel byte changed to channel 12 in the op140 wire body.
	rawCh12 := guildReply(t, f.target, uint16(dnfenum.CmdPacketGuildAllMemberList))
	actor17.channel.ID = 11
	f.targetConn.write.Reset()
	if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
		t.Fatalf("open after online channel revert failed: %v", err)
	}
	rawCh11 := guildReply(t, f.target, uint16(dnfenum.CmdPacketGuildAllMemberList))
	if bytes.Equal(rawCh12, rawCh11) {
		t.Fatal("live online channel change was masked by chunk cache")
	}

	// 4. Guild mutation (memo edit) immediately invalidates cache via membership.Version() + noteGuildStateMutated.
	f.targetConn.write.Reset()
	memo := "CacheInvalidatedMemo"
	if err := s.handleCurrentGuildMemberMemo(f.target, guildWireString(memo)); err != nil {
		t.Fatalf("handleCurrentGuildMemberMemo failed: %v", err)
	}
	multiBeforePostMemo := guildCounter.multiRowLoads.Load()
	f.targetConn.write.Reset()
	if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
		t.Fatalf("open after memo edit failed: %v", err)
	}
	if guildCounter.multiRowLoads.Load() != multiBeforePostMemo+1 {
		t.Fatalf("expected cache miss + full hydration after memo edit, got delta=%d", guildCounter.multiRowLoads.Load()-multiBeforePostMemo)
	}
	if !bytes.Contains(guildReply(t, f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)), rosterNameBytes(memo)) {
		t.Fatal("roster after memo edit missing updated memo")
	}

	// 5. Viewer delete_flag != 0 is STILL rejected immediately even while cache is warm.
	c31, found, err := repos.Character.Load(ctx, "31")
	if err != nil || !found {
		t.Fatalf("load 31: found=%v err=%v", found, err)
	}
	if c31.Stats == nil {
		c31.Stats = map[string]int64{}
	}
	c31.Stats["delete_flag"] = 1
	if err := repos.Character.Save(ctx, c31); err != nil {
		t.Fatal(err)
	}
	viewer2Conn.write.Reset()
	if err := s.handleCurrentGuildMemberListForOpcode(viewer2, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
		t.Fatalf("deleted viewer2 open returned unexpected transport err: %v", err)
	}
	// Expect failure packet (body[0]==0, NOT roster rows) even while cache is warm.
	rawV2 := viewer2Conn.write.Bytes()
	if len(rawV2) == 0 {
		t.Fatal("deleted viewer2 expected failure reply, got 0 bytes")
	}
	pktV2, _ := splitCurrentGameServerUpperPacketAuto(t, rawV2)
	if pktV2.Header.MsgID != uint16(dnfenum.CmdPacketGuildAllMemberList) || len(pktV2.Body) == 0 || pktV2.Body[0] != 0 {
		t.Fatalf("deleted viewer2 must receive failure reply even on warm cache, got msg=%d body=%x", pktV2.Header.MsgID, pktV2.Body)
	}
	c31.Stats["delete_flag"] = 0
	if err := repos.Character.Save(ctx, c31); err != nil {
		t.Fatal(err)
	}

	// 6. TTL expiry (>3s) refreshes updated member level from DB.
	c17, found, err := repos.Character.Load(ctx, "17")
	if err != nil || !found {
		t.Fatalf("load 17: found=%v err=%v", found, err)
	}
	c17.Name = "RenamedAfterTTL"
	if err := repos.Character.Save(ctx, c17); err != nil {
		t.Fatal(err)
	}
	fakeNowUnix.Add(4)
	multiBeforeExpiry := guildCounter.multiRowLoads.Load()
	f.targetConn.write.Reset()
	if err := s.handleCurrentGuildMemberListForOpcode(f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)); err != nil {
		t.Fatalf("post-TTL open failed: %v", err)
	}
	if guildCounter.multiRowLoads.Load() != multiBeforeExpiry+1 {
		t.Fatalf("expected full hydration after TTL expiry, got delta=%d", guildCounter.multiRowLoads.Load()-multiBeforeExpiry)
	}
	if !bytes.Contains(guildReply(t, f.target, uint16(dnfenum.CmdPacketGuildAllMemberList)), rosterNameBytes("RenamedAfterTTL")) {
		t.Fatal("post-TTL roster missing updated character name")
	}

	// 7. Concurrent cold-start singleflight coalesces 5 concurrent client opens into 1 full
	// hydration AND waiters release WithinGuildRead before blocking on the in-flight build.
	s.clientGuildRosterCache.invalidateAll()
	guildCounter.multiRowLoads.Store(0)
	hydrateStarted := make(chan struct{})
	hydrateRelease := make(chan struct{})
	var blockOnce sync.Once
	guildCounter.onBatchLoad = func(callCtx context.Context, ids []string) {
		if len(ids) > 1 {
			blockOnce.Do(func() {
				close(hydrateStarted)
				<-hydrateRelease
			})
		}
	}
	defer func() { guildCounter.onBatchLoad = nil }()

	bound1, ok := s.boundGameSessionCharacterSnapshot(f.target)
	if !ok {
		t.Fatal("missing bound1")
	}
	bound2, ok := s.boundGameSessionCharacterSnapshot(viewer2)
	if !ok {
		t.Fatal("missing bound2")
	}

	const workers = 5
	errs := make(chan error, workers)
	go func() {
		_, _, callErr := s.readCurrentGuildDisplayClientCached(ctx, bound1)
		errs <- callErr
	}()
	select {
	case <-hydrateStarted:
	case <-time.After(time.Second):
		t.Fatal("cold hydration did not start")
	}
	for i := 1; i < workers; i++ {
		targetBound := bound2
		if i%2 == 0 {
			targetBound = bound1
		}
		go func(b boundGameSessionCharacter) {
			_, _, callErr := s.readCurrentGuildDisplayClientCached(ctx, b)
			errs <- callErr
		}(targetBound)
	}
	// Give waiters time to inspect cache, exit WithinGuildRead, and park on <-waitFlight.done.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if guildCounter.withinReadCalls.Load() >= 5 && guildCounter.activeWithinReads.Load() == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if active := guildCounter.activeWithinReads.Load(); active != 1 {
		close(hydrateRelease)
		t.Fatalf("expected waiters to exit WithinGuildRead before waiting (active=1), got active=%d", active)
	}
	close(hydrateRelease)
	for i := 0; i < workers; i++ {
		if callErr := <-errs; callErr != nil {
			t.Fatalf("concurrent client cached read %d failed: %v", i, callErr)
		}
	}
	if got := guildCounter.multiRowLoads.Load(); got != 1 {
		t.Fatalf("singleflight expected exactly 1 full multi-row hydration for %d concurrent opens, got %d", workers, got)
	}
}

func TestGuildRosterDungeonAndCacheConcurrentRace(t *testing.T) {
	f, repos, viewer := setupP1WeddingGuildRosterFixture(t)
	s := f.service
	s.options.guildSameChannelRosterPrime = true
	ctx := context.Background()

	viewer.Stats["wedding_v1_phase"] = int64(wedding.Single)
	if err := dnfrepo.SaveCharacterFields(ctx, repos.Character, viewer, dnfrepo.CharacterFieldWedding); err != nil {
		t.Fatal(err)
	}
	f.target.channel.ID, f.target.connectionTownActorOwnerChannel = 11, 11
	f.target.conn = &orderedGuildRosterConn{}
	if actor17 := s.gameSessions[17]; actor17 != nil {
		actor17.conn = &orderedGuildRosterConn{}
	}

	peer2, _ := addP1GuildOnlinePeer(t, s, repos, viewer, 31, "31", "dnf:31", "peer31", 38, 1)
	peer2.conn = &orderedGuildRosterConn{}

	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Goroutine 1 & 2: rapid op140/op67 opens for both sessions.
	for _, sess := range []*gameSession{f.target, peer2} {
		wg.Add(1)
		go func(session *gameSession) {
			defer wg.Done()
			i := 0
			for {
				select {
				case <-stop:
					return
				default:
				}
				opcode := uint16(dnfenum.CmdPacketGuildAllMemberList)
				if i%2 == 1 {
					opcode = uint16(dnfenum.CmdPacketGuildMemerList)
				}
				_ = s.handleCurrentGuildMemberListForOpcode(session, opcode)
				i++
			}
		}(sess)
	}

	// Goroutine 3: toggle dungeon state concurrently on viewer.
	wg.Add(1)
	go func() {
		defer wg.Done()
		on := false
		for {
			select {
			case <-stop:
				return
			default:
			}
			f.target.dungeon.mu.Lock()
			if on {
				f.target.dungeon.runtime = &runtimeDungeonState{Session: &worldmap.DungeonSession{}}
			} else {
				f.target.dungeon.runtime = nil
			}
			f.target.dungeon.mu.Unlock()
			on = !on
			time.Sleep(time.Millisecond)
		}
	}()

	// Goroutine 4: mutate guild memo + invalidate cache + update wedding phase concurrently.
	wg.Add(1)
	go func() {
		defer wg.Done()
		n := 0
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = s.handleCurrentGuildMemberMemo(f.target, guildWireString(fmt.Sprintf("race-%d", n)))
			phase := wedding.Single
			if n%3 == 0 {
				phase = wedding.Reserved
			}
			s.setLiveSessionsWeddingPhase(29, f.target.accountID, phase)
			n++
			time.Sleep(2 * time.Millisecond)
		}
	}()

	time.Sleep(250 * time.Millisecond)
	close(stop)
	wg.Wait()
}
