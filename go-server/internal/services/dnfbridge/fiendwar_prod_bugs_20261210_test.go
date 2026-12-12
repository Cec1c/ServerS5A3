package dnfbridge

import (
	"context"
	"reflect"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/raid/fiendwar"
)

func TestCurrentFiendWarEncounterSourceIgnoresStalePendingMoveWhenNotAtTarget(t *testing.T) {
	// 复现 2026-12-09 23:00:26 线上事故：队友已身处 21 格，但遗留了历史 11->16 的 fiendWarPendingMove。
	// 当队长从 21 往回走 16（target=16）时，队友的 position.AreaID=21 != 16，绝不能误套 pending.from=11。
	peer := &gameSession{selectedCharacterID: 3196, townSceneReadyCharacterID: 3196}
	peer.townPositionSnapshot = currentTownPositionSnapshot{CharacterID: 3196, TownID: 98, AreaID: 21, PositionValid: true}
	peer.fiendWarPendingMove = &currentFiendWarMovePlan{instance: "battle", character: 3196, from: 11, to: 16}

	source, ready, atTarget, fromPending, ok := currentFiendWarEncounterSourceArea(peer, 16, 98, "battle")
	if !ok || !ready || atTarget || fromPending || source != 21 {
		t.Fatalf("stale pending move corrupted backward entry peer: source=%d ready=%v at_target=%v pending=%v ok=%v", source, ready, atTarget, fromPending, ok)
	}
}

func TestFiendWarMerchantWireDiffEmitsClearOnExpiry(t *testing.T) {
	now := time.Unix(1800000000, 0)
	before := &fiendwar.FiendWarBattle{
		Config:            &fiendwar.FiendWarBattleConfig{Areas: map[int]fiendwar.FiendWarArea{2: {Index: 2, Dungeon: -1}}},
		MerchantArea:      2,
		MerchantExpiresAt: now.Add(time.Minute),
		MemberAreas:       map[uint16]int{19: 2},
	}
	after := before.Clone()
	expiryNow := now.Add(time.Minute)
	if err := after.Tick(expiryNow); err != nil {
		t.Fatalf("tick expiry: %v", err)
	}
	if after.MerchantArea != 0 {
		t.Fatalf("expected merchant cleared after expiry tick, got %d", after.MerchantArea)
	}
	prevProj := currentFiendWarProjection{RaidKey: 1, Battle: before, Members: []runtimeRaidMemberState{{CharID: 19, GroupIndex: 1}}, Deadline: now.Add(time.Hour)}
	nextProj := currentFiendWarProjection{RaidKey: 1, Battle: after, Members: []runtimeRaidMemberState{{CharID: 19, GroupIndex: 1}}, Deadline: now.Add(time.Hour)}

	packets, err := buildCurrentFiendWarBoard(nextProj, prevProj, 19, expiryNow)
	if err != nil {
		t.Fatalf("build board diff: %v", err)
	}
	foundClear := false
	for _, pkt := range packets {
		if pkt.opcode == currentFiendWarMerchant && reflect.DeepEqual(pkt.body, []byte{0}) {
			foundClear = true
		}
	}
	if !foundClear {
		t.Fatal("merchant expiry diff did not emit opcode 1490 = 0 to remove NPC on client")
	}
}

func TestRealPVFFiendWarRadarEntryNotBlockedByOtherTeamFightingInOutpost(t *testing.T) {
	// 复现 2026-12-09 22:02:25 线上事故：
	// 二队(peers[2], peers[3])从 14 进了上路前哨 19(4967) 正在副本内战斗，其 townPositionSnapshot.AreaID 仍停留在旧值 14 且 sceneReady=0；
	// 此时一队(peers[0], peers[1])到达 14 并由 peers[0] 踩入雷达 15(4963)，不得被二队旧城镇快照以 peer_scene_not_ready / peer_runtime_present 阻塞。
	f, peers := r134N1FixtureMembers(t, 4)
	s, b := f.service, f.state.Battle
	t.Setenv("DNFBRIDGE_PARTY_NATIVE_ADMISSION", "")

	// 一队站在 14，队长 peers[0] 踩入雷达 15
	r134N1Presence(t, f, peers[0], 15)
	r134N1Presence(t, f, peers[1], 14)
	peers[0].townMu.Lock()
	peers[0].fiendWarPendingMove = &currentFiendWarMovePlan{
		instance:  b.InstanceID,
		character: peers[0].selectedCharacterID,
		from:      14,
		to:        15,
		confirmed: true,
	}
	peers[0].townMu.Unlock()

	// 二队领域位置已在 19（上路前哨副本内），但城镇快照停留在旧的 14 且未就绪、持有副本 runtime
	for _, other := range peers[2:] {
		r134N1Presence(t, f, other, 14)
		b.FiendWar.MemberAreas[other.selectedCharacterID] = 19
		other.townMu.Lock()
		other.townSceneReadyCharacterID = 0
		other.townMu.Unlock()
		other.dungeon.mu.Lock()
		other.dungeon.runtime = &runtimeDungeonState{}
		other.dungeon.mu.Unlock()
	}

	for _, peer := range peers[:2] {
		if err := s.startGameSessionEvents(context.Background(), peer); err != nil {
			t.Fatal(err)
		}
		p := peer
		t.Cleanup(func() { s.stopGameSessionEvents(context.Background(), p) })
	}

	diag := newCurrentFiendWarAdmissionDiagnostic(peers[0], uint32(b.FiendWar.Config.Areas[15].Dungeon))
	err := s.callGameSession(context.Background(), peers[0], "radar-entry", func() error {
		return s.tryCurrentFiendWarEncounterWithDiagnostic(peers[0], &diag)
	})
	if err != nil {
		t.Fatalf("radar entry failed: %v (reason=%s)", err, diag.reason)
	}
	if diag.reason != "entry_committed" {
		t.Fatalf("expected entry_committed for radar 15, got reason=%q", diag.reason)
	}
	for i, peer := range peers[:2] {
		peer.dungeon.mu.Lock()
		rt := peer.dungeon.runtime
		peer.dungeon.mu.Unlock()
		if rt == nil || rt.Dungeon.ID != int64(b.FiendWar.Config.Areas[15].Dungeon) {
			t.Fatalf("team1 peer[%d] did not enter radar 4963: runtime=%v", i, rt)
		}
	}
	for i, other := range peers[2:] {
		if got := b.FiendWar.MemberArea(other.selectedCharacterID, b.MemberGroups[other.selectedCharacterID]); got != 19 {
			t.Fatalf("team2 peer[%d] area mutated from 19 to %d", i+2, got)
		}
	}
}

func TestRealPVFFiendWarBackwardEntryIncludesPeersWithStalePendingMove(t *testing.T) {
	// 复现 2026-12-09 23:00:26 线上事故：
	// 全队在中路前哨 21 格，队友 peers[1] 遗留了历史 11->16 的 fiendWarPendingMove；
	// 队长 peers[0] 从 21 往回踩入 16(4964，区域内有怪)，必须把同在 21 格的 peers[1] 一并带入并清理其旧 pendingMove。
	f, peers := r134N1FixtureMembers(t, 2)
	s, b := f.service, f.state.Battle
	t.Setenv("DNFBRIDGE_PARTY_NATIVE_ADMISSION", "")

	// 确保 16 区域处于有怪开放状态
	area16 := b.FiendWar.Areas[16]
	if area16.Enemy.ID == 0 {
		area16.Enemy = fiendwar.FiendWarUnit{ID: 99, Type: 1}
		b.FiendWar.Areas[16] = area16
	}
	if !b.FiendWar.AreaOpen(16) {
		t.Fatal("area 16 not open for backward encounter test")
	}

	r134N1Presence(t, f, peers[0], 16)
	r134N1Presence(t, f, peers[1], 21)
	peers[0].townMu.Lock()
	peers[0].fiendWarPendingMove = &currentFiendWarMovePlan{
		instance:  b.InstanceID,
		character: peers[0].selectedCharacterID,
		from:      21,
		to:        16,
		confirmed: true,
	}
	peers[0].townMu.Unlock()
	peers[1].townMu.Lock()
	peers[1].fiendWarPendingMove = &currentFiendWarMovePlan{
		instance:  b.InstanceID,
		character: peers[1].selectedCharacterID,
		from:      11,
		to:        16,
		confirmed: true,
	}
	peers[1].townMu.Unlock()

	for _, peer := range peers {
		if err := s.startGameSessionEvents(context.Background(), peer); err != nil {
			t.Fatal(err)
		}
		p := peer
		t.Cleanup(func() { s.stopGameSessionEvents(context.Background(), p) })
	}

	diag := newCurrentFiendWarAdmissionDiagnostic(peers[0], uint32(b.FiendWar.Config.Areas[16].Dungeon))
	err := s.callGameSession(context.Background(), peers[0], "backward-entry", func() error {
		return s.tryCurrentFiendWarEncounterWithDiagnostic(peers[0], &diag)
	})
	if err != nil {
		t.Fatalf("backward entry failed: %v (reason=%s)", err, diag.reason)
	}
	if diag.reason != "entry_committed" {
		t.Fatalf("expected entry_committed for backward 21->16, got reason=%q", diag.reason)
	}
	for i, peer := range peers {
		peer.dungeon.mu.Lock()
		rt := peer.dungeon.runtime
		peer.dungeon.mu.Unlock()
		if rt == nil || rt.Dungeon.ID != int64(b.FiendWar.Config.Areas[16].Dungeon) {
			t.Fatalf("peer[%d] was dropped on backward entry 21->16: runtime=%v", i, rt)
		}
		peer.townMu.Lock()
		stale := peer.fiendWarPendingMove
		peer.townMu.Unlock()
		if stale != nil {
			t.Fatalf("peer[%d] stale fiendWarPendingMove was not cleared on commit: %+v", i, stale)
		}
	}
}
