package dnfbridge

import (
	"encoding/binary"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/raid/fiendwar"
)

func TestFiendWarSameAreaTownDisplayOnlyPolicy(t *testing.T) {
	t.Setenv(townDisplayOnlyEnv, "on")
	_, s, observer, _, _, _ := newTownCoPresenceTestService(t)
	s.options.currentClientVersion = "official-24.9"
	s.fiendWarConfig = &fiendwar.FiendWarConfig{
		Battle: &fiendwar.FiendWarBattleConfig{
			WaitingTown: 98,
			WaitingArea: 2,
			Areas: map[int]fiendwar.FiendWarArea{
				2: {Index: 2},
				9: {Index: 9, Dungeon: 4957},
			},
		},
	}

	observer.channel.Type = 42
	actorInfo, ok := s.onlinePlayers.PlayerForCharacter(1002)
	if !ok {
		t.Fatal("actor 1002 missing")
	}
	actorInfo.Session.channel.Type = 42

	obsInfo, ok := s.onlinePlayers.PlayerForCharacter(1001)
	if !ok {
		t.Fatal("observer 1001 missing")
	}
	// Place both raid members in the same FiendWar battle area (town 98, area 9).
	obsInfo.TownID, obsInfo.AreaID = 98, 9
	obsInfo.Instance, obsInfo.RaidBattleInstance = 0x01020001, "fiendwar-run-1"
	actorInfo.TownID, actorInfo.AreaID = 98, 9
	actorInfo.Instance, actorInfo.RaidBattleInstance = 0x01020001, "fiendwar-run-1"
	s.onlinePlayers.LeaveArea(obsInfo.CharacterID)
	s.onlinePlayers.LeaveArea(actorInfo.CharacterID)
	s.onlinePlayers.EnterArea(&obsInfo)
	s.onlinePlayers.EnterArea(&actorInfo)

	if !s.currentTownDisplayOnlyProjection(observer, actorInfo, "town_copresence_actor_state_newcomer_to_existing") {
		t.Fatal("same FiendWar battle area non-party peer must use lightweight display-only projection")
	}
	if !s.currentTownDisplayOnlyProjection(observer, actorInfo, "town_copresence_actor_state_existing_to_newcomer") {
		t.Fatal("existing FiendWar area non-party peer must use lightweight display-only projection")
	}
	if s.currentTownDisplayOnlyProjection(observer, actorInfo, "fiendwar_before_first_party_endpoints") {
		t.Fatal("pre-formation actor preparation must remain full mode1")
	}

	// Same temporary combat party must still use full mode1.
	sameParty := alignedcmd.PartyState{
		PartyID: 7,
		UserID:  1001,
		Members: []alignedcmd.PartyMemberState{{UserID: 1001}, {UserID: 1002}},
	}
	storeRuntimePartyState(observer, sameParty)
	storeRuntimePartyState(actorInfo.Session, sameParty)
	if s.currentTownDisplayOnlyProjection(observer, actorInfo, "town_copresence_actor_state_newcomer_to_existing") {
		t.Fatal("same temporary party in FiendWar must keep full mode1 projection")
	}

	// Clear temporary party, move actor to a different battle instance -> must be rejected.
	storeRuntimePartyState(observer, alignedcmd.PartyState{})
	storeRuntimePartyState(actorInfo.Session, alignedcmd.PartyState{})
	actorInfo.RaidBattleInstance = "fiendwar-run-2"
	s.onlinePlayers.LeaveArea(actorInfo.CharacterID)
	s.onlinePlayers.EnterArea(&actorInfo)
	if s.currentTownDisplayOnlyProjection(observer, actorInfo, "town_copresence_actor_state_newcomer_to_existing") {
		t.Fatal("different FiendWar battle instances must not use display-only")
	}

	// Private Seria-style instance (non-raid town) must remain excluded even if instances match.
	obsInfo.TownID, obsInfo.AreaID = 38, 1
	obsInfo.Instance, obsInfo.RaidBattleInstance = 1001, ""
	actorInfo.TownID, actorInfo.AreaID = 38, 1
	actorInfo.Instance, actorInfo.RaidBattleInstance = 1001, ""
	s.onlinePlayers.LeaveArea(obsInfo.CharacterID)
	s.onlinePlayers.LeaveArea(actorInfo.CharacterID)
	s.onlinePlayers.EnterArea(&obsInfo)
	s.onlinePlayers.EnterArea(&actorInfo)
	if s.currentTownDisplayOnlyProjection(observer, actorInfo, "town_copresence_actor_state_newcomer_to_existing") {
		t.Fatal("private non-raid room instance must remain excluded from display-only")
	}
}

func TestFiendWarValidateMoveMemberMatchesMoveWithoutMutating(t *testing.T) {
	now := time.Unix(1800000000, 0)
	b := &fiendwar.FiendWarBattle{
		Config: &fiendwar.FiendWarBattleConfig{
			WaitingArea: 2,
			Symbols:     map[string]uint32{"top boss state": 92},
			Areas: map[int]fiendwar.FiendWarArea{
				2:  {Index: 2, Next: []int{3}, MemberMax: 8},
				3:  {Index: 3, Next: []int{2, 30}, MemberMax: 1},
				30: {Index: 30, Kind: "top boss", Next: []int{3}, MemberMax: 4},
			},
		},
		Symbols:       map[uint32]int{92: 0},
		Areas:         map[int]fiendwar.FiendWarAreaState{},
		GroupAreas:    map[byte]int{1: 2, 2: 3},
		MemberAreas:   map[uint16]int{11: 2, 12: 3},
		RecoveryUntil: map[uint16]time.Time{},
	}
	before := b.Clone()

	// Area 3 is full (MemberMax=1, occupied by 12).
	if err := b.ValidateMoveMember(11, 1, 3, now); err == nil {
		t.Fatal("expected area member limit error")
	}
	// Area 30 is not adjacent to 2.
	if err := b.ValidateMoveMember(11, 1, 30, now); err == nil {
		t.Fatal("expected non-adjacent error")
	}
	// Area 30 boss gate is closed for char 12 at area 3.
	if err := b.ValidateMoveMember(12, 2, 30, now); err == nil {
		t.Fatal("expected boss gate closed error")
	}
	// Open boss gate -> valid move without mutating b.
	b.Symbols[92] = 1
	before.Symbols[92] = 1
	if err := b.ValidateMoveMember(12, 2, 30, now); err != nil {
		t.Fatalf("expected valid move to open boss area, got: %v", err)
	}
	if !b.SameProjection(before) {
		t.Fatal("ValidateMoveMember mutated battle state")
	}
}

func TestFiendWarBoardDeltaSkipsUnchangedFullFrames(t *testing.T) {
	now := time.Unix(1800000000, 0)
	b := &fiendwar.FiendWarBattle{
		Config: &fiendwar.FiendWarBattleConfig{
			Areas: map[int]fiendwar.FiendWarArea{
				2: {Index: 2, Dungeon: -1},
				3: {Index: 3, Dungeon: 9000, LimitSeconds: 300},
			},
			Symbols: map[string]uint32{"radar state": 81},
		},
		Symbols:     map[uint32]int{81: 0},
		Areas:       map[int]fiendwar.FiendWarAreaState{3: {Enemy: fiendwar.FiendWarUnit{ID: 1, Type: 1}}},
		MemberAreas: map[uint16]int{11: 2},
		Timers:      map[fiendwar.FiendWarTimerKey]fiendwar.FiendWarTimer{},
	}
	v := currentFiendWarProjection{RaidKey: 1, Battle: b, Members: []runtimeRaidMemberState{{CharID: 11, GroupIndex: 1}}, Deadline: now.Add(time.Hour)}

	// Initial frame must emit 583, 1490, 585, 597.
	initial, err := buildCurrentFiendWarBoard(v, currentFiendWarProjection{}, 11, now)
	if err != nil {
		t.Fatal(err)
	}
	seenInit := map[uint16]bool{}
	for _, p := range initial {
		seenInit[p.opcode] = true
	}
	for _, op := range []uint16{583, currentFiendWarMerchant, 585, 597} {
		if !seenInit[op] {
			t.Fatalf("initial board missing opcode %d", op)
		}
	}

	// Incremental frame where only a member moved (no symbol/gate/merchant change)
	// must skip unchanged 583, 585, and 1490 while emitting 1486 and 597.
	prior := v
	prior.Battle = b.Clone()
	b.MemberAreas[11] = 3
	delta, err := buildCurrentFiendWarBoard(v, prior, 11, now)
	if err != nil {
		t.Fatal(err)
	}
	seenDelta := map[uint16]bool{}
	for _, p := range delta {
		seenDelta[p.opcode] = true
	}
	for _, skipped := range []uint16{583, currentFiendWarMerchant, 585} {
		if seenDelta[skipped] {
			t.Fatalf("unchanged incremental board should skip opcode %d", skipped)
		}
	}
	if !seenDelta[currentFiendWarUser] || !seenDelta[597] {
		t.Fatalf("incremental member move missing 1486 or 597: %v", seenDelta)
	}
}

func TestFiendWarBossNoopHPHeartbeatSkipsCloneAndBroadcast(t *testing.T) {
	f, peers, _, conns := r195BossLiveFixture(t)
	// First flush initial board to establish baseline.
	f.service.queueCurrentRaidDungeonProgress(*f.state)
	r160WaitRaidProjection(t, f, peers)
	for _, c := range conns {
		c.reset()
	}

	// First kind=0 heartbeat may sync view_hp (0 -> 100) once; wait for it if so.
	body := make([]byte, 8)
	binary.LittleEndian.PutUint32(body[0:4], 0)
	binary.LittleEndian.PutUint32(body[4:8], 90)
	if err := f.service.handleCurrentFiendWarBoss(peers[0], body); err != nil {
		t.Fatalf("handleCurrentFiendWarBoss warmup: %v", err)
	}
	r160WaitRaidProjection(t, f, peers)
	for _, c := range conns {
		c.reset()
	}

	f.service.raidMu.Lock()
	versionBefore := f.state.Battle.ProgressVersion
	f.service.raidMu.Unlock()

	// Subsequent kind=0 HP heartbeats during 4-ball phase (BossDamageWindowOpen == false)
	// with view_hp==hp==100 are pure no-ops and must not bump ProgressVersion or broadcast.
	if err := f.service.handleCurrentFiendWarBoss(peers[0], body); err != nil {
		t.Fatalf("handleCurrentFiendWarBoss: %v", err)
	}
	f.service.raidMu.Lock()
	versionAfter := f.state.Battle.ProgressVersion
	f.service.raidMu.Unlock()
	if versionAfter != versionBefore {
		t.Fatalf("no-op HP heartbeat bumped ProgressVersion: %d -> %d", versionBefore, versionAfter)
	}
	for i, c := range conns {
		if len(c.bytes()) != 0 {
			t.Fatalf("no-op HP heartbeat unexpectedly sent %d bytes to peer %d", len(c.bytes()), i)
		}
	}

	// Open damage window (state=9, pattern=0) -> real HP drop must commit and broadcast.
	f.service.raidMu.Lock()
	fb := f.state.Battle.FiendWar
	fb.Symbols[fb.Config.Symbols["boss pattern state"]] = 0
	fb.Symbols[fb.Config.Symbols["top boss state"]] = 9
	fb.Symbols[fb.Config.Symbols["bot boss state"]] = 9
	f.service.raidMu.Unlock()

	if err := f.service.handleCurrentFiendWarBoss(peers[0], body); err != nil {
		t.Fatalf("handleCurrentFiendWarBoss real drop: %v", err)
	}
	r160WaitRaidProjection(t, f, peers)
	f.service.raidMu.Lock()
	versionDropped := f.state.Battle.ProgressVersion
	gotHP := f.state.Battle.FiendWar.Value("top boss hp")
	f.service.raidMu.Unlock()
	if versionDropped != versionBefore+1 || gotHP != 90 {
		t.Fatalf("real HP drop did not commit: ver=%d (want %d) hp=%d (want 90)", versionDropped, versionBefore+1, gotHP)
	}

	// Repeating the same HP=90 heartbeat must again be a no-op.
	for _, c := range conns {
		c.reset()
	}
	if err := f.service.handleCurrentFiendWarBoss(peers[0], body); err != nil {
		t.Fatalf("handleCurrentFiendWarBoss repeat: %v", err)
	}
	f.service.raidMu.Lock()
	versionRepeat := f.state.Battle.ProgressVersion
	f.service.raidMu.Unlock()
	if versionRepeat != versionDropped {
		t.Fatalf("repeated identical HP heartbeat bumped ProgressVersion: %d -> %d", versionDropped, versionRepeat)
	}
	_ = dnfenum.CmdPacketSetUDPIPPort
}
