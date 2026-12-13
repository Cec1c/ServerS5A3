package dnfbridge

import "testing"

func TestPartyRebindUsesGenerationCapturedBeforeOldSocketUnbind(t *testing.T) {
	f, replacement := newTwoSocketLeaderFixture(t)
	f.formPartyThroughClientAccept(t)
	s, old := f.service, f.leader
	id := old.selectedCharacterID
	s.mu.Lock()
	prior, next := s.replaceGameSessionLocked(id, replacement)
	s.mu.Unlock()
	s.unbindGameSession(old)
	if prior == old.characterGeneration {
		t.Fatal("old generation did not advance")
	}
	s.rebindManagedRuntimePartySession(prior, next)
	if got, ok := s.runtimePartyManagerForService().SnapshotByUser(id, next.generation); !ok || len(got.Members) != 2 || got.Leader != id {
		t.Fatalf("lost membership after delayed rebind: %+v", got)
	}
}

func TestPartylessBindingRetiresOnlyItsOwnPendingRequests(t *testing.T) {
	for _, action := range []string{"disconnect", "select", "switch", "exit", "handover", "replace"} {
		t.Run(action, func(t *testing.T) {
			f, aux := newTwoSocketLeaderFixture(t)
			s, p := f.service, f.leader
			m := s.runtimePartyManagerForService()
			id, gen := p.selectedCharacterID, p.characterGeneration
			if _, ok := m.RecordOnlinePeerRequest(id, gen, 1, 1, 1); !ok ||
				!m.RecordInvite(2, 2, id, gen, 0, 0) ||
				!m.RecordInvite(3, 3, id, aux.characterGeneration, 0, 0) {
				t.Fatal("seed requests")
			}
			switch action {
			case "disconnect":
				s.unregisterLiveGameSession(aux)
				s.unbindGameSession(p)
			case "select":
				s.resetGameSessionForCharacterSelect(p)
			case "switch":
				s.bindGameSessionCharacter(p, 500)
			case "exit":
				if err := s.handleCurrentChannelExit(p, []byte{0}, "test"); err != nil {
					t.Fatal(err)
				}
			case "handover":
				s.unbindGameSession(p)
			case "replace":
				s.promoteResidentGameSession(aux, id)
				s.unbindGameSession(p)
			}
			if _, ok := m.ConsumePeerRequest(id, gen, 1, 1, 1); ok {
				t.Fatal("incoming trade still pending")
			}
			if _, ok := m.ConsumePeerRequest(2, 2, id, gen, 0); ok {
				t.Fatal("outgoing invite still pending")
			}
			if _, ok := m.ConsumePeerRequest(3, 3, id, aux.characterGeneration, 0); !ok {
				t.Fatal("other generation lost")
			}
		})
	}
}

func TestPartyThreeSocketPromotionAndLateClose(t *testing.T) {
	f, second := newTwoSocketLeaderFixture(t)
	f.formPartyThroughClientAccept(t)
	s, first := f.service, f.leader
	id := first.selectedCharacterID
	third := &gameSession{conn: &bufferConn{}, connID: "third", channel: f.channel, residentChannel: f.channel}
	s.bindGameSessionCharacter(third, id)
	m := s.runtimePartyManagerForService()
	before, ok := m.SnapshotByUser(id, first.characterGeneration)
	if !ok {
		t.Fatal("original leader missing")
	}
	for _, next := range []*gameSession{second, third, second} {
		s.promoteResidentGameSession(next, id)
		if after, ok := m.SnapshotByUser(id, next.characterGeneration); !ok || after.ID != before.ID || len(after.Members) != 2 || after.Leader != id {
			t.Fatalf("handover: %+v", after)
		}
	}
	if !m.RecordInvite(id, second.characterGeneration, 1, 1, 0, 0) {
		t.Fatal("seed replacement prompt")
	}
	s.unbindGameSession(first)
	s.unbindGameSession(third)
	if after, ok := m.SnapshotByUser(id, second.characterGeneration); !ok || after.ID != before.ID {
		t.Fatalf("late close: %+v", after)
	}
	if _, ok := m.ConsumePeerRequest(id, second.characterGeneration, 1, 1, 0); !ok {
		t.Fatal("late close removed replacement prompt")
	}
}
