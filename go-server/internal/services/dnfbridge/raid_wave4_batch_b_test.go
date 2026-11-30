package dnfbridge

import (
	"context"
	"sync"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
	"longheng.io/server/internal/modules/dnf/raid/fiendwar"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

func wave4FiendWarBattle() (*runtimeRaidState, *runtimeRaidBattle, *fiendwar.FiendWarBattle) {
	now := time.Now()
	config := &fiendwar.FiendWarBattleConfig{
		Areas: map[int]fiendwar.FiendWarArea{
			1: {Index: 1, Dungeon: 100},
		},
		Symbols: map[string]uint32{},
	}
	war := &fiendwar.FiendWarBattle{
		Config:         config,
		Symbols:        map[uint32]int{},
		Areas:          map[int]fiendwar.FiendWarAreaState{1: {Enemy: fiendwar.FiendWarUnit{ID: 1, Type: 1}, Deadline: now.Add(time.Hour)}},
		Timers:         map[fiendwar.FiendWarTimerKey]fiendwar.FiendWarTimer{},
		DungeonStates:  map[int]string{},
		GroupAreas:     map[byte]int{},
		MemberAreas:    map[uint16]int{19: 1},
		RecoveryUntil:  map[uint16]time.Time{},
		ImprisonCounts: map[uint16]int{},
		Retreats:       map[byte]int{},
		FixtureMazes:   map[int]int{},
	}
	battle := &runtimeRaidBattle{
		FiendWar:           war,
		FiendWarEncounters: map[int]currentFiendWarEncounter{1: {RunID: "wave4-run"}},
		InstanceID:         "00112233445566778899aabbccddeeff",
		Mode:               3,
		ChannelID:          184,
		ChannelType:        42,
		StartedAt:          now.Add(-time.Minute),
		EnterAfter:         now.Add(-time.Minute),
		Deadline:           now.Add(time.Hour),
		MemberAccounts:     map[uint16]string{19: "account-1"},
		MemberGroups:       map[uint16]byte{19: 1},
		ProgressVersion:    7,
	}
	state := &runtimeRaidState{
		RaidKey:         184<<16 | 19,
		LeaderID:        19,
		RouteOrRaidType: 2,
		Members:         []runtimeRaidMemberState{{CharID: 19, GroupIndex: 1}},
		Started:         true,
		Battle:          battle,
	}
	return state, battle, war
}

func wave4RaidService(tb testing.TB) (*Service, *gameSession, *runtimeRaidState, *runtimeRaidBattle) {
	tb.Helper()
	repos := dnfrepomemory.NewMemoryGroup()
	if err := repos.Character.Save(context.Background(), dnfrepo.CharacterRecord{CharacterID: "19", AccountID: "account-1"}); err != nil {
		tb.Fatal(err)
	}
	state, battle, _ := wave4FiendWarBattle()
	p := &gameSession{
		conn:                &bufferConn{},
		selectedCharacterID: 19,
		accountID:           "account-1",
		characterGeneration: 1,
		channel:             channelcatalog.Channel{ID: 184, Type: 42},
		loginPacketSeen:     true,
		accountFromToken:    true,
	}
	p.raidProjection.identity = currentRaidProjectionIdentity{InstanceID: battle.InstanceID, Phase: 0, CharID: 19, Generation: 1}
	p.raidProjection.version = battle.ProgressVersion
	p.raidProjection.initialized = true
	p.dungeon.runtime = &runtimeDungeonState{
		raidEntry: &currentRaidDungeonEntry{RaidKey: state.RaidKey, InstanceID: battle.InstanceID, RunID: "wave4-run", ChannelType: 42},
		Dungeon:   worldmap.Dungeon{ID: 100},
		Session:   &worldmap.DungeonSession{},
	}
	s := &Service{
		options:            options{currentClientVersion: "official-24.9", gameUpperHeader: gameUpperHeaderChannel13, gameUpperBodyCodec: gameUpperBodyCodecPlain},
		repositoryProvider: func() (dnfrepo.Group, bool) { return repos, true },
		raids:              map[uint32]*runtimeRaidState{state.RaidKey: state},
		gameSessions:       map[uint16]*gameSession{19: p},
	}
	return s, p, state, battle
}

func TestMaintainCurrentFiendWarActiveDoesNotCloneRaidSnapshot(t *testing.T) {
	s, p, _, battle := wave4RaidService(t)
	allocs := testing.AllocsPerRun(100, func() {
		if err := s.maintainCurrentFiendWarSession(p); err != nil {
			panic(err)
		}
	})
	if allocs >= testing.AllocsPerRun(100, func() { _ = cloneRuntimeRaidBattle(battle) }) {
		t.Fatalf("active FiendWar maintenance allocated %.1f objects/op; a raid snapshot clone would allocate far more", allocs)
	}
	if battle.ProgressVersion != 7 {
		t.Fatalf("active maintenance changed progress version: %d", battle.ProgressVersion)
	}
}

func TestFiendWarIdleClockDoesNotPublishProgress(t *testing.T) {
	s, _, state, battle := wave4RaidService(t)
	battle.fiendWarClockVersion = battle.ProgressVersion
	previous := battle.FiendWar
	if states, errs := s.advanceCurrentRaidClocks(time.Now()); len(states) != 0 || len(errs) != 0 || battle.ProgressVersion != 7 {
		t.Fatalf("idle FiendWar clock published state=%d errors=%v version=%d", len(states), errs, battle.ProgressVersion)
	}
	if battle.FiendWar != previous {
		t.Fatal("idle tick cloned the live battle")
	}
	battle.FiendWar.MemberAreas[19] = 2
	battle.ProgressVersion++
	if states, errs := s.advanceCurrentRaidClocks(time.Now()); len(states) != 1 || len(errs) != 0 || battle.ProgressVersion != 8 {
		t.Fatal("movement between ticks must publish the existing revision once", len(states), errs, battle.ProgressVersion)
	}
	if states, errs := s.advanceCurrentRaidClocks(time.Now()); len(states) != 0 || len(errs) != 0 {
		t.Fatal("movement revision published twice", states, errs)
	}
	now := time.Now()
	key := fiendwar.FiendWarTimerKey{Area: 1, Kind: "wave4-due"}
	battle.FiendWar.Timers[key] = fiendwar.FiendWarTimer{StartedAt: now.Add(-time.Second), Deadline: now.Add(-time.Millisecond)}
	states, errs := s.advanceCurrentRaidClocks(now)
	if len(errs) != 0 || len(states) != 1 || battle.ProgressVersion != 9 || states[0].RaidKey != state.RaidKey {
		t.Fatalf("due FiendWar timer did not publish state=%d errors=%v version=%d", len(states), errs, battle.ProgressVersion)
	}
	if _, exists := battle.FiendWar.Timers[key]; exists {
		t.Fatal("due FiendWar timer was not committed to the live battle")
	}
}

func TestRaidQueuedProgressPreservesActiveRewardFlowBeforeCompletion(t *testing.T) {
	s, p, state, battle := wave4RaidService(t)
	battle.FiendWar = nil
	battle.Mode = 1
	battle.RewardFlow[0] = &currentAntonRewardFlow{
		InstanceID:   battle.InstanceID,
		RaidKey:      state.RaidKey,
		Mode:         1,
		AutoSelectAt: time.Now().Add(-time.Second),
	}
	p.raidProjection.resultIdentity = p.raidProjection.identity
	p.raidProjection.resultSent = true
	conn := p.conn.(*bufferConn)
	conn.write.Reset()
	if err := s.sendCurrentRaidQueuedProgress(p, cloneRuntimeRaidState(*state)); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, frame := range splitUpperFrames(t, conn.write.Bytes()) {
		if frame.msgID == 587 {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("active reward flow was skipped before phase completion: %x", conn.write.Bytes())
	}
}

func TestQueueCurrentFiendWarMaintenanceNeverBlocksOnFullOwner(t *testing.T) {
	s, p, _, _ := wave4RaidService(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.ctx = ctx
	if err := s.startGameSessionEvents(ctx, p); err != nil {
		t.Fatal(err)
	}
	defer stopTestGameSessionEvents(t, s, p)
	started, gate := make(chan struct{}), make(chan struct{})
	var release sync.Once
	releaseOwner := func() { release.Do(func() { close(gate) }) }
	defer releaseOwner()
	ownerDone := make(chan error, 1)
	go func() {
		ownerDone <- s.callGameSession(ctx, p, "wave4-block-owner", func() error {
			close(started)
			<-gate
			return nil
		})
	}()
	waitTestSignal(t, started, "owner not blocked")
	for tick := 0; tick < 20; tick++ {
		s.queueCurrentFiendWarMaintenance()
	}
	if n := p.events.loop.QueueLengths().Medium; n != 1 {
		t.Fatalf("20 ticks queued %d owner events, want 1", n)
	}
	for i := 1; i < gameSessionEventQueueSize; i++ {
		if err := s.tryPostGameSessionCharacterEvent(p, "wave4-fill", p.selectedCharacterID, p.characterGeneration, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	queuedAt := time.Now()
	s.queueCurrentFiendWarMaintenance()
	if elapsed := time.Since(queuedAt); elapsed > time.Second {
		t.Fatalf("queueing FiendWar maintenance waited %s on a full owner queue", elapsed)
	}
	if n := p.events.loop.QueueLengths().Medium; n != gameSessionEventQueueSize {
		t.Fatalf("full owner queue changed length to %d", n)
	}
	releaseOwner()
	if err := <-ownerDone; err != nil {
		t.Fatal(err)
	}
	if err := s.callGameSession(ctx, p, "wave4-drain", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkMaintainCurrentFiendWarActive(b *testing.B) {
	s, p, state, _ := wave4RaidService(b)
	for _, mode := range []string{"resident", "resident_with_old_snapshot"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := s.maintainCurrentFiendWarSession(p); err != nil {
					b.Fatal(err)
				}
				if mode == "resident_with_old_snapshot" {
					s.raidMu.Lock()
					_ = cloneRuntimeRaidState(*state)
					s.raidMu.Unlock()
				}
			}
		})
	}
}

func sendCurrentRaidQueuedProgressLegacyWave4(s *Service, peer *gameSession, latest runtimeRaidState) error {
	if latest.Battle.Phase == 1 && !latest.Battle.PhaseCompleted && !latest.Battle.TimedOut {
		if err := s.sendCurrentRaidBattleState(peer, latest); err != nil {
			return err
		}
	} else if err := s.sendCurrentRaidProgressProjection(peer, latest, false, false); err != nil {
		return err
	}
	if err := s.sendCurrentAntonTerminalResult(peer, latest); err != nil {
		return err
	}
	if err := s.sendCurrentAntonRewardFlowProjection(peer, latest); err != nil {
		return err
	}
	return s.sendCurrentAntonRewardReturn(peer, latest)
}

func BenchmarkSendCurrentRaidQueuedProgressActiveBattle(b *testing.B) {
	s, p, state, battle := wave4RaidService(b)
	battle.FiendWar = nil
	battle.Mode = 1
	p.raidProjection.version = battle.ProgressVersion
	latest := cloneRuntimeRaidState(*state)
	b.Run("optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := s.sendCurrentRaidQueuedProgress(p, latest); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := sendCurrentRaidQueuedProgressLegacyWave4(s, p, latest); err != nil {
				b.Fatal(err)
			}
		}
	})
}
