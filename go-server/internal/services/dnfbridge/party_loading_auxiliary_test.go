package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"sync"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/dungeoncmd"
	"longheng.io/server/internal/platform/eventloop"
)

// Both dungeon transports use the real event processor. The original leader
// remains the directory owner, with a deliberately different generation.
func auxiliaryLoadingFixture(t *testing.T) (*Service, *gameSession, *gameSession, *gameSession, *partyDungeonSyncTrace) {
	t.Helper()
	s, canonical, peer, _, _, trace := partyDungeonSyncFixture(t)
	if _, ok := s.bootstrapManagedRuntimePartyForSession(canonical); !ok {
		t.Fatal("canonical party was not registered")
	}
	aux := &gameSession{conn: &partyDungeonSyncConn{charID: 99, trace: trace}, connID: "loading-auxiliary", channel: canonical.channel, residentChannel: canonical.channel}
	s.registerLiveGameSession(aux)
	s.bindGameSessionCharacter(aux, 99)
	s.mu.Lock()
	advanceGameSessionCharacterGeneration(aux)
	s.mu.Unlock()
	bindDungeonSelectorOriginForTestAt(t, s, aux, 38, 1, 450, 234)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		s.partyDungeonLoadingMu.Lock()
		for _, cycle := range s.partyDungeonLoadingCycles {
			if cycle.Timer != nil {
				cycle.Timer.Stop()
			}
			for _, admission := range cycle.admissions {
				if admission.timer != nil {
					admission.timer.Stop()
				}
			}
		}
		s.partyDungeonLoadingCycles = nil
		s.partyDungeonLoadingMu.Unlock()
		cancel()
		for _, session := range []*gameSession{aux, peer} {
			stop, done := context.WithTimeout(context.Background(), 5*time.Second)
			if err := s.stopGameSessionEvents(stop, session); err != nil {
				t.Errorf("stop loop: %v", err)
			}
			done()
		}
	})
	for _, session := range []*gameSession{aux, peer} {
		session.ctx = ctx
		if err := s.startGameSessionEvents(ctx, session); err != nil {
			t.Fatal(err)
		}
		if session.events == nil || session.events.loop == nil {
			t.Fatal("real loop missing")
		}
	}
	body := make([]byte, dungeoncmd.SelectDungeonRequestSize)
	binary.LittleEndian.PutUint32(body, 700)
	auxiliaryLoadingCall(t, s, aux, func() error { return s.handleDungeonSelectUpper(aux, body) })
	for _, session := range []*gameSession{aux, peer} {
		auxiliaryLoadingCall(t, s, session, func() error {
			// The synthetic PVF has no profession tables. Only the unrelated
			// post-finish segment is preset; placement and op37/op30 remain real.
			session.postFinishLoadingPlayerStateSent = true
			return nil
		})
		if !s.partyDungeonPostStartMapPlacementPending(session) {
			t.Fatal("entry did not defer placement")
		}
	}
	return s, canonical, aux, peer, trace
}

func TestAuxiliaryLoadingRejectsRetiredBindings(t *testing.T) {
	for _, phase := range []byte{0, 1} {
		for _, change := range []string{"canonical_generation", "transport_generation", "canonical_replaced", "unregistered", "canonical_account", "transport_account", "canonical_provenance", "transport_provenance", "membership"} {
			t.Run(fmt.Sprintf("phase%d/%s", phase, change), func(t *testing.T) {
				auxiliaryLoadingRetirementCase(t, phase, change, false)
			})
		}
		for _, change := range []string{"canonical_generation", "transport_generation", "unregistered", "transport_account"} {
			t.Run(fmt.Sprintf("capacity/phase%d/%s", phase, change), func(t *testing.T) {
				auxiliaryLoadingRetirementCase(t, phase, change, true)
			})
		}
	}
}

func TestAuxiliaryLoadingRejectsWrongAccountAtAdmission(t *testing.T) {
	for _, side := range []string{"canonical", "transport"} {
		t.Run(side, func(t *testing.T) {
			s, canonical, aux, peer, _ := auxiliaryLoadingFixture(t)
			partyID := uint16(runtimePartyStateSnapshot(canonical).PartyID)
			s.partyDungeonLoadingBarrierArrive(aux, partyID, []uint16{99, 100})
			_, _, _, _, cycle := s.partyDungeonLoadingBarrierArrive(peer, partyID, []uint16{99, 100})
			auxiliaryLoadingCall(t, s, aux, func() error {
				s.mu.Lock()
				defer s.mu.Unlock()
				if side == "canonical" {
					canonical.accountID = "other-account"
				} else {
					aux.accountID = "other-account"
				}
				return nil
			})
			// Even a newly captured route may not authorize mismatched accounts.
			owner := s.capturePartyDungeonLoadingOwner(aux)
			if _, _, accepted := s.claimPartyDungeonLoadingAdmission(partyID, cycle, partyDungeonLoadingAdmissionKey{character: 99}, owner); accepted {
				t.Fatal("cross-account route admitted")
			}
		})
	}
}

func auxiliaryLoadingRetirementCase(t *testing.T, phase byte, change string, capacity bool) {
	t.Helper()
	s, canonical, aux, peer, _ := auxiliaryLoadingFixture(t)
	partyID := uint16(runtimePartyStateSnapshot(canonical).PartyID)
	members := []uint16{99, 100}
	s.partyDungeonLoadingBarrierArrive(aux, partyID, members)
	_, _, _, _, cycle := s.partyDungeonLoadingBarrierArrive(peer, partyID, members)
	owner := cycle.owners[99]
	activated := false
	plan := &partyLoadingPreparation{owner: owner, ready: phase == 1, activation: []func() error{func() error { activated = true; return nil }}}
	s.partyDungeonLoadingMu.Lock()
	cycle.preparing = map[uint16]*partyLoadingPreparation{99: plan}
	s.partyDungeonLoadingMu.Unlock()
	before := aux.conn.(*partyDungeonSyncConn).frames()
	entered, open := make(chan struct{}), make(chan struct{})
	var once sync.Once
	openGate := func() { once.Do(func() { close(open) }) }
	defer openGate()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	gateDone := make(chan error, 1)
	go func() {
		gateDone <- s.callGameSession(ctx, aux, "auxiliary-loading-retire", func() error {
			close(entered)
			select {
			case <-open:
			case <-ctx.Done():
				return ctx.Err()
			}
			if change == "unregistered" {
				s.unregisterLiveGameSession(aux)
				return nil
			}
			if change == "membership" {
				// Leave the old cache in place: manager removal must still retire
				// the frozen loading membership instead of reviving that cache.
				s.runtimePartyManagerForService().Leave(99, canonical.characterGeneration)
				return nil
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			switch change {
			case "canonical_generation":
				advanceGameSessionCharacterGeneration(canonical)
			case "transport_generation":
				advanceGameSessionCharacterGeneration(aux)
			case "canonical_replaced":
				s.gameSessions[99] = &gameSession{selectedCharacterID: 99, characterGeneration: canonical.characterGeneration}
			case "canonical_account":
				canonical.accountID = "other-account"
			case "transport_account":
				aux.accountID = "other-account"
			case "canonical_provenance":
				canonical.accountFromToken = !canonical.accountFromToken
			case "transport_provenance":
				aux.accountFromToken = !aux.accountFromToken
			}
			return nil
		})
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("gate did not start")
	}
	if capacity {
		for i := 0; i < gameSessionEventQueueSize; i++ {
			if err := aux.events.loop.Submit(eventloop.Event{Type: "auxiliary-loading-filler", Data: gameSessionEventTask{source: "auxiliary-loading-filler", run: func() error { return nil }}, Priority: eventloop.PriorityMedium, Context: ctx}); err != nil {
				t.Fatal(err)
			}
		}
	}
	released := make(chan struct{})
	go func() {
		s.releasePartyDungeonLoadingMemberPhase(partyID, cycle, 99, owner, true, "auxiliary-retirement", phase)
		close(released)
	}()
	if capacity {
		select {
		case <-released:
		case <-ctx.Done():
			t.Fatal("capacity admission did not return")
		}
		s.partyDungeonLoadingMu.Lock()
		admission := cycle.admissions[partyDungeonLoadingAdmissionKey{character: 99, phase: phase, tail: true}]
		retrying := admission != nil && admission.timer != nil
		s.partyDungeonLoadingMu.Unlock()
		if !retrying {
			t.Fatal("capacity failure did not retain an actual retry")
		}
	} else {
		for aux.events.loop.QueueLengths().Medium == 0 {
			select {
			case <-released:
				t.Fatal("valid auxiliary was rejected before queueing")
			case <-ctx.Done():
				t.Fatal("release never queued")
			case <-time.After(time.Millisecond):
			}
		}
	}
	openGate()
	select {
	case err := <-gateDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("gate did not finish")
	}
	select {
	case <-released:
	case <-ctx.Done():
		t.Fatal("release did not finish")
	}
	// A synchronous sentinel drains the accepted stale event/fillers even when
	// the async processor has rejected its generation before invoking run.
	auxiliaryLoadingCall(t, s, aux, func() error { return nil })
	if _, _, accepted := s.claimPartyDungeonLoadingAdmission(partyID, cycle, partyDungeonLoadingAdmissionKey{character: 99, phase: phase, tail: true}, owner); accepted {
		t.Fatal("retry recaptured a replacement route")
	}
	if phase == 0 {
		s.markPartyLoadingPrepared(partyID, cycle, 99, plan, "late-prepare")
		if plan.ready {
			t.Fatal("retired preparation published readiness")
		}
	}
	s.checkPartyLoadingPreparation(partyID, cycle, "prepare_watchdog")
	deadline := time.Now().Add(time.Second)
	for {
		s.partyDungeonLoadingMu.Lock()
		pending := len(cycle.admissions)
		s.partyDungeonLoadingMu.Unlock()
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("retired admission retained a retry")
		}
		time.Sleep(time.Millisecond)
	}
	auxiliaryLoadingCall(t, s, aux, func() error {
		if activated || !s.partyDungeonPostStartMapPlacementPending(aux) || !bytes.Equal(before, aux.conn.(*partyDungeonSyncConn).frames()) {
			return fmt.Errorf("retired phase %d consumed placement, activated or wrote", phase)
		}
		return nil
	})
}

func auxiliaryLoadingCall(t *testing.T, s *Service, session *gameSession, run func() error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.callGameSession(ctx, session, "auxiliary-loading-test", run); err != nil {
		t.Fatal(err)
	}
}

func TestAuxiliaryLoadingRealEventLoop(t *testing.T) {
	s, canonical, aux, peer, trace := auxiliaryLoadingFixture(t)
	for i, session := range []*gameSession{aux, peer} {
		auxiliaryLoadingCall(t, s, session, func() error {
			return s.sendFinishLoadingStatus(session, make([]byte, currentFinishLoadingLegacyRequestBodySize))
		})
		if i == 0 {
			for _, id := range []uint16{99, 100} {
				if firstPartyDungeonSyncStep(trace.orderedSteps(t), id, 37, func(step partyDungeonSyncStep) bool { return step.Classification == 0 }) >= 0 {
					t.Fatal("released before all op37 arrivals")
				}
			}
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		ready := true
		for _, session := range []*gameSession{aux, peer} {
			auxiliaryLoadingCall(t, s, session, func() error {
				g := session.finishLoadingGateSnapshot()
				ready = ready && g.State && g.Completion
				return nil
			})
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("real-loop auxiliary loading never released:\n%s", testPacketLogText(t, s))
		}
		time.Sleep(time.Millisecond)
	}
	for _, id := range []uint16{99, 100} {
		steps := trace.orderedSteps(t)
		placement := firstPartyDungeonSyncStep(steps, id, 120, func(step partyDungeonSyncStep) bool { return len(step.Body) == 2 })
		state := firstPartyDungeonSyncStep(steps, id, 37, func(step partyDungeonSyncStep) bool { return step.Classification == 0 })
		completion := firstPartyDungeonSyncStep(steps, id, 30, nil)
		if placement < 0 || state <= placement || completion <= state {
			t.Fatalf("member %d placement/state/completion = %d/%d/%d", id, placement, state, completion)
		}
	}
	if owner, _ := s.onlineGameSession(99); owner != canonical {
		t.Fatal("auxiliary stole directory ownership")
	}
	if aux.characterGeneration == canonical.characterGeneration {
		t.Fatal("fixture must distinguish transport and canonical generations")
	}
}
