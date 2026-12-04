package dnfbridge

import (
	"context"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/worldmap"
)

func TestPartyDungeonLoadingRetireClearsReferencesAndPreservesNewSnapshot(t *testing.T) {
	oldSession, newSession := &gameSession{}, &gameSession{}
	cache := newPartyLoadingSnapshots()
	cache.owners[oldSession] = 0
	cache.owners[newSession] = 0
	newCache := newPartyLoadingSnapshots()
	oldSession.partyLoadingSnapshots.Store(cache)
	newSession.partyLoadingSnapshots.Store(newCache)
	timer := time.AfterFunc(time.Hour, func() { t.Error("retired timer fired") })
	admissionTimer := time.AfterFunc(time.Hour, func() { t.Error("retired admission fired") })
	cycle := &partyDungeonLoadingCycle{PartyID: 1, snapshots: cache, Timer: timer, preparing: map[uint16]*partyLoadingPreparation{1: {finishBody: make([]byte, 100)}}, owners: map[uint16]partyDungeonLoadingOwner{1: {session: oldSession}}, Ready: map[uint16]bool{1: true}, membersAt: []uint16{1}, admissions: map[partyDungeonLoadingAdmissionKey]*partyDungeonLoadingAdmission{{character: 1}: {timer: admissionTimer}}}
	s := &Service{partyDungeonLoadingCycles: map[uint16]*partyDungeonLoadingCycle{1: cycle}}
	s.retirePartyDungeonLoadingCycle(1)
	if len(s.partyDungeonLoadingCycles) != 0 || cycle.owners != nil || cycle.preparing != nil || cycle.snapshots != nil || cycle.Ready != nil || cycle.admissions != nil || cycle.Timer != nil {
		t.Fatal("retired cycle retained references")
	}
	if oldSession.partyLoadingSnapshots.Load() != nil || newSession.partyLoadingSnapshots.Load() != newCache {
		t.Fatal("snapshot CAS lost ownership")
	}
	if timer.Stop() || admissionTimer.Stop() {
		t.Fatal("timer was not stopped")
	}
}
func TestPartyDungeonLoadingFinishesAndEmptyPreparationRetires(t *testing.T) {
	p := &gameSession{}
	cache := newPartyLoadingSnapshots()
	cache.owners[p] = 0
	p.partyLoadingSnapshots.Store(cache)
	c := &partyDungeonLoadingCycle{PartyID: 1, snapshots: cache, activationScheduled: true, preparing: map[uint16]*partyLoadingPreparation{1: {}, 2: {}}}
	s := &Service{partyDungeonLoadingCycles: map[uint16]*partyDungeonLoadingCycle{1: c}}
	s.finishPartyLoadingSnapshot(1, c, 1)
	if c.snapshots == nil {
		t.Fatal("released before all phase-1 completions")
	}
	s.finishPartyLoadingSnapshot(1, c, 2)
	if c.preparing != nil || c.snapshotFinished != nil || p.partyLoadingSnapshots.Load() != nil {
		t.Fatal("phase-1 retained payloads")
	}
	newCycle := &partyDungeonLoadingCycle{PartyID: 1, snapshots: newPartyLoadingSnapshots()}
	s.partyDungeonLoadingCycles[1] = newCycle
	s.finishPartyLoadingSnapshot(1, c, 1)
	if newCycle.snapshots == nil {
		t.Fatal("late callback retired replacement")
	}
	s.checkPartyLoadingPreparation(1, newCycle, "test_empty")
	if s.partyDungeonLoadingCycles[1] != nil {
		t.Fatal("empty preparation retained")
	}
}
func TestPartyDungeonLoadingLazyRetirementAndReplacement(t *testing.T) {
	p := &gameSession{selectedCharacterID: 1}
	stale := &partyDungeonLoadingCycle{PartyID: 2, Released: true, released: time.Now().Add(-6 * time.Minute)}
	active := &partyDungeonLoadingCycle{PartyID: 3, started: time.Now().Add(-6 * time.Minute)}
	current := &partyDungeonLoadingCycle{PartyID: 1, Cycle: 4, owners: map[uint16]partyDungeonLoadingOwner{1: {session: p, token: 1}}}
	s := &Service{partyDungeonLoadingCycles: map[uint16]*partyDungeonLoadingCycle{1: current, 2: stale, 3: active}}
	s.partyDungeonLoadingMu.Lock()
	next := s.ensurePartyDungeonLoadingCycleLocked(p, 1, []uint16{1, 4}, map[uint16]partyDungeonLoadingOwner{1: {session: p, token: 2}})
	s.partyDungeonLoadingMu.Unlock()
	defer s.retirePartyDungeonLoadingCycle(1)
	if s.partyDungeonLoadingCycles[2] != nil || s.partyDungeonLoadingCycles[3] != active || next == current || next.Cycle != 5 || current.owners != nil {
		t.Fatal("lazy retirement/replacement changed live ownership")
	}
}
func TestPartyDungeonLoadingMembershipDepartureRetiresCycle(t *testing.T) {
	h := newPartyLeaveHarness(t)
	state := h.service.runtimePartyStateForSession(h.leader)
	id := uint16(state.PartyID)
	h.service.partyDungeonLoadingCycles = map[uint16]*partyDungeonLoadingCycle{id: {PartyID: id}}
	h.dispatchMemberLeave(t)
	if h.service.currentPartyDungeonLoadingCycle(id) != nil {
		t.Fatal("singleton retained loading cycle")
	}
	// Final leader departure also closes the disband path.
	h.service.partyDungeonLoadingCycles[id] = &partyDungeonLoadingCycle{PartyID: id}
	leavePartyThroughDispatch(t, h.service, h.leader)
	if h.service.currentPartyDungeonLoadingCycle(id) != nil {
		t.Fatal("disband retained loading cycle")
	}
}
func TestHellPartyRewardDegradedFlagBelongsToSession(t *testing.T) {
	s := &Service{}
	one, two := &gameSession{}, &gameSession{}
	s.logHellPartyRewardPoolDegraded(one, nil, worldmap.DungeonRoomScene{}, hellPartyRewardResult{})
	if one.hellPartyRewardDegradedLogged.Load() {
		t.Fatal("normal path consumed log")
	}
	for range 2 {
		s.logHellPartyRewardPoolDegraded(one, nil, worldmap.DungeonRoomScene{}, hellPartyRewardResult{Degraded: "test"})
	}
	if !one.hellPartyRewardDegradedLogged.Load() || two.hellPartyRewardDegradedLogged.Load() {
		t.Fatal("degraded lifetime crossed sessions")
	}
	s.logHellPartyRewardPoolDegraded(two, nil, worldmap.DungeonRoomScene{}, hellPartyRewardResult{Degraded: "test"})
	if !two.hellPartyRewardDegradedLogged.Load() {
		t.Fatal("new session lost its own log")
	}
}

func TestPartyDungeonLoadingMemberLeaveReleasesReadySingleton(t *testing.T) {
	for _, preparing := range []bool{false, true} {
		t.Run(map[bool]string{false: "waiting", true: "preparing"}[preparing], func(t *testing.T) {
			s, a, b, ac, _, _ := partyDungeonSyncFixture(t)
			if _, ok := s.bootstrapManagedRuntimePartyForSession(a); !ok {
				t.Fatal("party missing")
			}
			runPartyDungeonSyncEntry(t, s, a)
			s.options.currentClientVersion = "official-24.9"
			partyID, members, _ := s.partyDungeonLoadingBarrierMembers(a)
			_, _, _, _, cycle := s.partyDungeonLoadingBarrierArrive(a, partyID, members)
			if preparing {
				s.partyDungeonLoadingBarrierArrive(b, partyID, members)
				cycle.preparing = make(map[uint16]*partyLoadingPreparation)
				for id, owner := range cycle.owners {
					cycle.preparing[id] = &partyLoadingPreparation{owner: owner, wantTail: true}
				}
				s.releasePartyDungeonLoadingMemberPhase(partyID, cycle, a.selectedCharacterID, cycle.owners[a.selectedCharacterID], true, "prepared", 0)
			}
			if removed, err := s.leaveRuntimePartyDungeonMember(b, b.dungeon.runtime.partyInstance, "test_member_leave", false); err != nil || !removed {
				t.Fatal(removed, err)
			}
			if !partyDungeonSyncConnHasPlacement(t, ac) {
				t.Fatal("ready survivor lost activation on ordinary leave")
			}
			if s.currentPartyDungeonLoadingCycle(partyID) != nil {
				t.Fatal("activated singleton retained cycle")
			}
		})
	}
}

func TestPartyDungeonLoadingDeadlineRetiresAllMissing(t *testing.T) {
	s, a, _, _, _, _ := partyDungeonSyncFixture(t)
	if _, ok := s.bootstrapManagedRuntimePartyForSession(a); !ok {
		t.Fatal("party missing")
	}
	runPartyDungeonSyncEntry(t, s, a)
	s.options.currentClientVersion = "official-24.9"
	partyID, _, _ := s.partyDungeonLoadingBarrierMembers(a)
	cycle := s.currentPartyDungeonLoadingCycle(partyID)
	cycle.Timer.Stop()
	cycle.started = time.Now().Add(-26 * time.Second)
	s.forceReleasePartyDungeonLoadingCycle(partyID, cycle, "test_all_missing")
	if s.currentPartyDungeonLoadingCycle(partyID) != nil || cycle.owners != nil || cycle.preparing != nil || cycle.snapshots != nil {
		t.Fatal("no-survivor deadline retained cycle")
	}
}

func TestPartyDungeonLoadingSingletonLeavesBeforeReleaseDispatch(t *testing.T) {
	for _, departure := range []string{"control", "leave", "disconnect"} {
		t.Run(departure, func(t *testing.T) {
			s, a, b, ac, bc, _ := partyDungeonSyncFixture(t)
			if _, ok := s.bootstrapManagedRuntimePartyForSession(a); !ok {
				t.Fatal("party missing")
			}
			runPartyDungeonSyncEntry(t, s, a)
			s.options.currentClientVersion = "official-24.9"
			partyID := b.dungeon.runtime.partyInstance.key.PartyID
			defer s.retirePartyDungeonLoadingCycle(partyID)
			previous := partyDungeonLoadingBarrierDispatch
			var dispatch func()
			partyDungeonLoadingBarrierDispatch = func(run func()) { dispatch = run }
			defer func() { partyDungeonLoadingBarrierDispatch = previous }()
			for _, member := range []*gameSession{a, b} {
				if err := s.sendFinishLoadingStatus(member, make([]byte, currentFinishLoadingLegacyRequestBodySize)); err != nil {
					t.Fatal(err)
				}
			}
			cycle := s.currentPartyDungeonLoadingCycle(partyID)
			if cycle == nil || !cycle.Released || cycle.preparing != nil || dispatch == nil {
				t.Fatal("did not reach Released-before-dispatch window")
			}
			if partyDungeonSyncConnHasPlacement(t, ac) {
				t.Fatal("survivor already activated")
			}
			switch departure {
			case "leave":
				if removed, err := s.leaveRuntimePartyDungeonMember(b, b.dungeon.runtime.partyInstance, "test_before_dispatch", false); err != nil || !removed {
					t.Fatal(removed, err)
				}
			case "disconnect":
				ctx, cancel := context.WithCancel(context.Background())
				b.ctx = ctx
				cancel()
				s.detachRuntimePartySession(b, "test_before_dispatch")
			}
			if departure != "control" {
				if s.currentPartyDungeonLoadingCycle(partyID) != cycle || !cycle.retireAfterActivation || len(cycle.owners) != 1 || cycle.owners[a.selectedCharacterID].session != a {
					t.Fatal("departure did not retain only the exact healthy survivor")
				}
			}
			dispatch()
			if !partyDungeonSyncConnHasPlacement(t, ac) {
				t.Fatal("healthy survivor lost placement after queued release")
			}
			if departure != "control" {
				if partyDungeonSyncConnHasPlacement(t, bc) {
					t.Fatal("stale dispatcher reintroduced the departed member")
				}
				if s.currentPartyDungeonLoadingCycle(partyID) != nil || cycle.preparing != nil || cycle.snapshots != nil || cycle.owners != nil {
					t.Fatal("activated singleton retained its cycle")
				}
			}
		})
	}
}

func TestPartyDungeonLoadingLastDisconnectRetiresQueuedActivation(t *testing.T) {
	s, a, b, _, _, _ := partyDungeonSyncFixture(t)
	if _, ok := s.bootstrapManagedRuntimePartyForSession(a); !ok {
		t.Fatal("party missing")
	}
	runPartyDungeonSyncEntry(t, s, a)
	s.options.currentClientVersion = "official-24.9"
	partyID, members, ok := s.partyDungeonLoadingBarrierMembers(a)
	if !ok {
		t.Fatal("barrier missing")
	}
	s.partyDungeonLoadingBarrierArrive(a, partyID, members)
	_, _, _, _, cycle := s.partyDungeonLoadingBarrierArrive(b, partyID, members)
	defer s.retirePartyDungeonLoadingCycle(partyID)
	cycle.preparing = make(map[uint16]*partyLoadingPreparation)
	cycle.activationScheduled = true
	cycle.snapshots = newPartyLoadingSnapshots()
	for id, owner := range cycle.owners {
		cycle.preparing[id] = &partyLoadingPreparation{owner: owner, wantTail: true, ready: true, finishBody: make([]byte, 128)}
		cycle.snapshots.owners[owner.session] = owner.epoch
		owner.session.partyLoadingSnapshots.Store(cycle.snapshots)
	}
	owner, plan := cycle.owners[a.selectedCharacterID], cycle.preparing[a.selectedCharacterID]
	key := partyDungeonLoadingAdmissionKey{character: a.selectedCharacterID, phase: 1, tail: true}
	admission := &partyDungeonLoadingAdmission{timer: time.AfterFunc(time.Hour, func() { t.Error("retired admission fired") })}
	cycle.admissions = map[partyDungeonLoadingAdmissionKey]*partyDungeonLoadingAdmission{key: admission}
	timer := time.AfterFunc(time.Hour, func() { t.Error("retired cycle timer fired") })
	cycle.Timer = timer
	// A newer per-session snapshot must survive old-cycle CAS cleanup.
	newCache := newPartyLoadingSnapshots()
	b.partyLoadingSnapshots.Store(newCache)
	for _, member := range []*gameSession{b, a} {
		ctx, cancel := context.WithCancel(context.Background())
		member.ctx = ctx
		cancel()
		s.detachRuntimePartySession(member, "test_all_disconnect_queued")
	}
	if _, exists := s.runtimePartyManagerForService().SnapshotByUser(a.selectedCharacterID, 0); exists {
		t.Fatal("party still exists")
	}
	if s.currentPartyDungeonLoadingCycle(partyID) != nil || cycle.owners != nil || cycle.preparing != nil || cycle.snapshots != nil || cycle.Timer != nil || cycle.admissions != nil || cycle.Ready != nil || cycle.membersAt != nil || cycle.snapshotFinished != nil {
		t.Fatal("disbanded cycle retained references")
	}
	if timer.Stop() || admission.timer.Stop() {
		t.Fatal("disband did not stop all timers")
	}
	if a.partyLoadingSnapshots.Load() != nil || b.partyLoadingSnapshots.Load() != newCache {
		t.Fatal("disband snapshot cleanup lost CAS ownership")
	}
	// Cancellation can leave old callbacks queued while the same party ID is
	// reused. Every old completion/release/retirement must leave the new cycle.
	replacement := &partyDungeonLoadingCycle{PartyID: partyID, Cycle: cycle.Cycle + 1, snapshots: newCache, owners: map[uint16]partyDungeonLoadingOwner{a.selectedCharacterID: owner}}
	s.partyDungeonLoadingCycles[partyID] = replacement
	s.retireDisbandedPartyLoadingCycle(partyID, cycle)
	s.finishPartyLoadingSnapshot(partyID, cycle, a.selectedCharacterID)
	s.finishPartyDungeonLoadingAdmission(cycle, key, admission)
	s.markPartyLoadingPrepared(partyID, cycle, a.selectedCharacterID, plan, "late_prepare")
	s.checkPartyLoadingPreparation(partyID, cycle, "late_watchdog")
	s.forceReleasePartyDungeonLoadingCycle(partyID, cycle, "late_force")
	s.releasePartyDungeonLoadingCycle(partyID, cycle, members, members, "late_dispatch")
	s.releasePartyDungeonLoadingMemberPhase(partyID, cycle, a.selectedCharacterID, owner, true, "late_activation", 1)
	if s.currentPartyDungeonLoadingCycle(partyID) != replacement || replacement.snapshots != newCache || len(replacement.owners) != 1 || b.partyLoadingSnapshots.Load() != newCache {
		t.Fatal("late callback changed replacement cycle or snapshot")
	}
}
