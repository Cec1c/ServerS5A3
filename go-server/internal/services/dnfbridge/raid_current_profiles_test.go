package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"longheng.io/server/internal/modules/dnf/raid"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

type raidProfileSingleReader struct {
	dnfrepo.CharacterRepository
	singles, full []string
	afterFull func()
}

func (r *raidProfileSingleReader) Load(ctx context.Context, id string) (dnfrepo.CharacterRecord, bool, error) {
	r.full = append(r.full, id)
	if r.afterFull != nil {
		r.afterFull()
	}
	return r.CharacterRepository.Load(ctx, id)
}

func (r *raidProfileSingleReader) LoadCharacterMirrorStats(ctx context.Context, id string, keys ...string) (dnfrepo.CharacterMirrorStats, bool, error) {
	r.singles = append(r.singles, id)
	return dnfrepo.LoadCharacterMirrorStats(ctx, r.CharacterRepository, id, keys...)
}

type raidProfileBatchReader struct {
	*raidProfileSingleReader
	requests [][]string
	afterBatch func()
}

func (r *raidProfileBatchReader) LoadCharacterMirrorStatsBatch(ctx context.Context, ids []string, keys ...string) (map[string]dnfrepo.CharacterMirrorStats, error) {
	r.requests = append(r.requests, slices.Clone(ids))
	if r.afterBatch != nil {
		r.afterBatch()
	}
	rows := make(map[string]dnfrepo.CharacterMirrorStats)
	for _, id := range ids {
		row, found, err := dnfrepo.LoadCharacterMirrorStats(ctx, r.CharacterRepository, id, keys...)
		if err != nil {
			return nil, err
		}
		if found {
			rows[id] = row
		}
	}
	return rows, nil
}

func TestRaidProfileBatchMatchesSingleBytesAndOnlyLoadsMisses(t *testing.T) {
	s, _, _, _, _, state := prepareApprovedCurrentRaid(t)
	slices.Reverse(state.Members)
	state.Members = append(state.Members, runtimeRaidMemberState{CharID: 60000})
	repos, _ := s.repositoryGroup()
	single := &raidProfileSingleReader{CharacterRepository: repos.Character}
	repos.Character = single
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }
	ctx := context.WithValue(context.Background(), partyLoadingSnapshotKey{}, newPartyLoadingSnapshots())
	want, err := s.currentRuntimeRaidProfileBody(state, newCurrentRaidProfileBatch(s, ctx))
	if err != nil || len(want) != 4+2*57 || len(single.singles) != 3 {
		t.Fatalf("single profile bytes=%d reads=%v err=%v", len(want), single.singles, err)
	}
	reader := &raidProfileBatchReader{raidProfileSingleReader: single}
	repos.Character = reader
	batch := newCurrentRaidProfileBatch(s, ctx)
	id := state.Members[0].CharID
	if _, err := s.currentRuntimeRaidProfileBodyForMembers(state, batch, map[uint16]string{id: "wanted"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.currentRuntimeRaidProfileBody(state, batch)
	if err != nil || !bytes.Equal(got, want) || binary.LittleEndian.Uint16(got[4:]) != id {
		t.Fatalf("batch body=%x single=%x err=%v", got, want, err)
	}
	if len(reader.requests) != 2 || !slices.Equal(reader.requests[0], single.singles[:1]) ||
		!slices.Equal(reader.requests[1], single.singles[1:]) || len(single.singles) != 3 || len(single.full) != 0 {
		t.Fatalf("batch reads=%v single=%v full=%v", reader.requests, single.singles, single.full)
	}
}

func TestRaidVerifiedViewerLoadsOnlyDirtyMode8Actor(t *testing.T) {
	s, viewer, actor, conn, _, state := prepareApprovedCurrentRaid(t)
	viewer.connectionTownActorOwnerChannel = byte(viewer.channel.ID)
	actor.connectionTownActorOwnerChannel = byte(actor.channel.ID)
	viewer.raidProfileView.clear()
	bound, ok := s.boundGameSessionCharacterSnapshot(viewer)
	if !ok { t.Fatal("missing viewer binding") }
	repos, _ := s.repositoryGroup()
	reader := &raidProfileBatchReader{raidProfileSingleReader: &raidProfileSingleReader{CharacterRepository: repos.Character}}
	repos.Character = reader
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }
	current := true
	send := func() {
		t.Helper()
		conn.write.Reset()
		batch := newCurrentRaidProfileBatch(s, context.Background())
		batch.useVerifiedRaidViewer(bound, viewer.accountID, func() bool { return current })
		if err := s.sendCurrentRuntimeRaidProfilesIncrementalWithBatchForActors(viewer, state, batch, nil); err != nil { t.Fatal(err) }
	}
	// The roster changes while the compact rows are being read.
	reader.afterBatch = func(){ current = false }
	send()
	if conn.write.Len() != 0 || len(reader.full) != 0 { t.Fatal("stale 752 or unexpected full load", reader.full) }
	current, reader.afterBatch = true, nil
	send()
	profiles, looks := currentRaidProfileAndAppearanceFrameCounts(t, conn.write.Bytes())
	actorKey := strconv.Itoa(int(actor.selectedCharacterID))
	if profiles != 1 || looks != 1 || !slices.Equal(reader.full, []string{actorKey}) {
		t.Fatalf("cold frames=%d/%d full=%v", profiles, looks, reader.full)
	}
	reader.requests, reader.full = nil, nil
	send()
	if conn.write.Len() != 0 || len(reader.full)+len(reader.requests)+len(reader.singles) != 0 {
		t.Fatalf("hot bytes=%d reads=%v/%v/%v", conn.write.Len(), reader.full, reader.requests, reader.singles)
	}
	invalidateCurrentCrossSceneAppearance(actor)
	reader.afterFull = func(){ current = false }
	send()
	if conn.write.Len() != 0 || !slices.Equal(reader.full, []string{actorKey}) {
		t.Fatalf("revoked mode8 bytes=%d full=%v", conn.write.Len(), reader.full)
	}
	reader.full, reader.afterFull, current = nil, nil, true
	send()
	profiles, looks = currentRaidProfileAndAppearanceFrameCounts(t, conn.write.Bytes())
	if profiles != 0 || looks != 1 || !slices.Equal(reader.full, []string{actorKey}) || len(reader.requests) != 0 {
		t.Fatalf("retry frames=%d/%d full=%v batch=%v", profiles, looks, reader.full, reader.requests)
	}
}

func consumeCurrentRaidProfiles(t *testing.T, raw []byte, state runtimeRaidState) []byte {
	t.Helper()
	ids := make([]uint16, 0, len(state.Members))
	for _, member := range state.Members {
		ids = append(ids, member.CharID)
	}
	return consumeCurrentRaidProfilesForIDs(t, raw, state, ids...)
}

func consumeCurrentRaidProfilesForIDs(t *testing.T, raw []byte, state runtimeRaidState, ids ...uint16) []byte {
	t.Helper()
	p, rest := splitGameServerUpperPacket(t, raw)
	if p.Header.Classification != 0 || p.Header.MsgID != 752 || len(p.Body) != 4+57*len(ids) || binary.LittleEndian.Uint32(p.Body) != uint32(len(ids)) {
		t.Fatal("native character cache must precede raid roster")
	}
	wanted := make(map[uint16]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	for i := range ids {
		row := p.Body[4+i*57 : 4+(i+1)*57]
		if !wanted[binary.LittleEndian.Uint16(row)] || row[3] != byte(state.RaidKey>>16) || row[8] != byte(state.RaidKey>>24) {
			t.Fatal("profile identity differs from authorized roster")
		}
	}
	return rest
}

func currentRaidProfileAndAppearanceFrameCounts(t *testing.T, raw []byte) (int, int) {
	t.Helper()
	profiles, appearances := 0, 0
	for _, frame := range splitUpperFrames(t, raw) {
		if frame.msgID == raid.CurrentRaidProfilesMsgID {
			profiles++
		}
		if frame.msgID == 2 && len(frame.body) > 0 && frame.body[0] == 8 {
			appearances++
		}
	}
	return profiles, appearances
}

func consumeCurrentRaidAppearanceFrames(t *testing.T, raw []byte) ([]byte, int) {
	t.Helper()
	count := 0
	for len(raw) != 0 {
		frame, rest := splitGameServerUpperPacket(t, raw)
		if frame.Header.MsgID != 2 || len(frame.Body) == 0 || frame.Body[0] != 8 {
			return raw, count
		}
		raw = rest
		count++
	}
	return raw, count
}

func TestCurrentRaidJoinProfileAndAppearanceDeliveryIsIncremental(t *testing.T) {
	t.Setenv("DNFBRIDGE_RAID_JOIN_DEFER_SAME_SCENE", "false")
	s, leader, member, lc, mc, state := prepareCurrentRaidInvitationTest(t)
	leader.connectionTownActorOwnerChannel = byte(leader.channel.ID)
	member.connectionTownActorOwnerChannel = byte(member.channel.ID)
	if err := s.handleGameCommand(leader, 1, 10, currentRaidInviteFixture(member.selectedCharacterID)); err != nil {
		t.Fatal(err)
	}
	lc.write.Reset()
	mc.write.Reset()
	if err := s.handleGameCommand(member, 1, 11, currentRaidApprovalFixture(leader.selectedCharacterID)); err != nil {
		t.Fatal(err)
	}
	leaderProfiles, leaderAppearances := currentRaidProfileAndAppearanceFrameCounts(t, lc.write.Bytes())
	memberProfiles, memberAppearances := currentRaidProfileAndAppearanceFrameCounts(t, mc.write.Bytes())
	if leaderProfiles != 1 || leaderAppearances != 1 || memberProfiles != 1 || memberAppearances != 1 {
		t.Fatalf("join profile/appearance counts leader=%d/%d member=%d/%d", leaderProfiles, leaderAppearances, memberProfiles, memberAppearances)
	}
	leaderRest := lc.write.Bytes()
	leaderMetadata, leaderRest := splitGameServerUpperPacket(t, leaderRest)
	leaderRest = consumeCurrentRaidProfilesForIDs(t, leaderRest, state, member.selectedCharacterID)
	leaderRest, _ = consumeCurrentRaidAppearanceFrames(t, leaderRest)
	live, found := s.runtimeRaidForMember(member.selectedCharacterID)
	if !found || len(live.Members) != 2 {
		t.Fatal("missing joined raid")
	}
	wantRoster, err := s.buildRuntimeRaidRosterBody(live)
	if err != nil {
		t.Fatal(err)
	}
	roster, rest := splitGameServerUpperPacket(t, leaderRest)
	if len(rest) != 0 || leaderMetadata.Header.MsgID != 591 || roster.Header.MsgID != 591 ||
		roster.Header.Classification != 0 || !bytes.Equal(roster.Body, wantRoster) {
		t.Fatal("primed leader did not receive metadata, one-row profile, appearance and roster")
	}

	// Reopening from the same connection is already primed; it must send only
	// the current ACK/roster/admission tail, without rebuilding category1 data.
	lc.write.Reset()
	request := []byte{2, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(request[1:], state.RaidKey)
	if err := s.handleOnlineRequestRaidInfo(leader, request); err != nil {
		t.Fatal(err)
	}
	profiles, appearances := currentRaidProfileAndAppearanceFrameCounts(t, lc.write.Bytes())
	if profiles != 0 || appearances != 0 {
		t.Fatalf("primed reopen repeated profiles/appearances=%d/%d", profiles, appearances)
	}
	lc.write.Reset()
	invalidateCurrentCrossSceneAppearance(member)
	if err := s.handleOnlineRequestRaidInfo(leader, request); err != nil {
		t.Fatal(err)
	}
	profiles, appearances = currentRaidProfileAndAppearanceFrameCounts(t, lc.write.Bytes())
	if profiles != 0 || appearances != 0 {
		t.Fatalf("raid info query defers mode8 appearance priming, got profiles/appearances=%d/%d", profiles, appearances)
	}
}

func TestCurrentRaidProfilesUseRepositoryRatherThanCachedDisplayFields(t *testing.T) {
	s, leader, member, lc, _, state := prepareApprovedCurrentRaid(t)
	leader.raidProfileView.clear()
	g, _ := s.repositoryGroup()
	want := make([]raid.CurrentProfileRecord, 0, 2)
	for i, m := range state.Members {
		c, found, err := g.Character.Load(nil, strconv.Itoa(int(m.CharID)))
		if !found || err != nil {
			t.Fatal("missing actual fixture owner")
		}
		c.Name, c.Level, c.Job = []string{"q7a", "7331"}[i], 90, "0"
		if c.Stats == nil {
			c.Stats = make(map[string]int64)
		}
		c.Stats["grow_type"] = 0x21
		if err := g.Character.Save(nil, c); err != nil {
			t.Fatal(err)
		}
		want = append(want, raid.CurrentProfileRecord{CharKey: m.CharID, Channel: 23, Server: 0, Level: 90, Job: 0, Grow: characterGrowTypeByte(c), Name: c.Name})
		state.Members[i].Name, state.Members[i].Level, state.Members[i].Job = "untrusted stale display", 65535, 255
	}
	if err := s.sendCurrentRuntimeRaidProfiles(leader, state); err != nil {
		t.Fatal(err)
	}
	p, rest := splitGameServerUpperPacket(t, lc.write.Bytes())
	expected, err := raid.BuildCurrentRaidProfilesBody(want)
	if err != nil || len(rest) != 0 || p.Header.MsgID != 752 || p.Header.Classification != 0 || !bytes.Equal(p.Body, expected) {
		t.Fatal("profile did not use authoritative properties")
	}
	if dir := os.Getenv("DNF90_CURRENT_RAID_PROFILE_BRIDGE_NATIVE_DIR"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "raid-profiles-bridge-752.bin"), p.Body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if member.selectedCharacterID == 0 {
		t.Fatal("member fixture missing")
	}
}

func TestCurrentRaidProfilesNeverFabricateUnavailableProperties(t *testing.T) {
	for _, kind := range []string{"missing", "level", "job", "name"} {
		t.Run(kind, func(t *testing.T) {
			s, leader, _, lc, _, state := prepareApprovedCurrentRaid(t)
			leader.raidProfileView.clear()
			g, _ := s.repositoryGroup()
			for i, m := range state.Members {
				if kind == "missing" {
					state.Members[i].CharID = 60000 + uint16(i)
					continue
				}
				c, _, _ := g.Character.Load(nil, strconv.Itoa(int(m.CharID)))
				switch kind {
				case "level":
					c.Level = 0
				case "job":
					c.Job = "unknown"
				case "name":
					c.Name = ""
				}
				if err := g.Character.Save(nil, c); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.sendCurrentRuntimeRaidProfiles(leader, state); err != nil {
				t.Fatal(err)
			}
			if lc.write.Len() != 0 {
				t.Fatal("unavailable properties created a client actor")
			}
		})
	}
}

func TestCurrentRaidProfileBroadcastIsScopedToAuthenticatedNamespace(t *testing.T) {
	for _, kind := range []string{"channel", "server", "route", "owner", "token", "retired", "legacy_object", "legacy_profile"} {
		t.Run(kind, func(t *testing.T) {
			s, leader, member, lc, mc, state := prepareApprovedCurrentRaid(t)
			switch kind {
			case "channel":
				member.channel.ID = 24
			case "server":
				state.RaidKey ^= 1 << 24
			case "route":
				member.channel.Type = 11
			case "owner":
				member.accountID = "foreign"
			case "token":
				member.accountFromToken = false
			case "retired":
				s.unbindGameSession(member)
			case "legacy_object":
				state.CurrentLayout = false
			case "legacy_profile":
				s.options.currentClientVersion = "legacy"
			}
			if err := s.sendCurrentRuntimeRaidProfiles(member, state); err != nil {
				t.Fatal(err)
			}
			if mc.write.Len() != 0 || lc.write.Len() != 0 || leader.selectedCharacterID == 0 {
				t.Fatal("profile leaked to unauthorized context or another viewer")
			}
		})
	}
}
