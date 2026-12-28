package dnfbridge

import (
	"testing"
	"time"
)

func TestAntonClosedMapOp72WholePartyReturnKeepsParty(t *testing.T) {
	for _, tc := range []struct {
		name           string
		dungeonState   byte
		phaseCompleted bool
	}{
		{name: "leg_cleared_state3", dungeonState: 3, phaseCompleted: false},
		{name: "leg_hidden_phase_completed", dungeonState: 2, phaseCompleted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := syntheticRaidTablePartyFixture(t)
			s := f.service
			s.raidMu.Lock()
			for _, st := range s.raids {
				st.Battle.Dungeons[0].State = tc.dungeonState
				st.Battle.PhaseCompleted = tc.phaseCompleted
			}
			s.raidMu.Unlock()

			if err := raidTableDispatch(s, f.leader, []byte{1, 2}); err != nil {
				t.Fatalf("op72 {1,2} after map close failed: %v", err)
			}
			if !f.leaderRuntime.townReturnOp24Sent || !f.memberRuntime.townReturnOp24Sent {
				t.Fatalf("whole party op24 missing after map close: leader=%v member=%v",
					f.leaderRuntime.townReturnOp24Sent, f.memberRuntime.townReturnOp24Sent)
			}
			for _, p := range []*gameSession{f.leader, f.member} {
				if err := s.commitPendingDungeonReturnForSceneRequest(p, "closed-map-op72-town"); err != nil {
					t.Fatalf("town confirmation failed for %d: %v", p.selectedCharacterID, err)
				}
				party, found := s.runtimePartyManagerForService().SnapshotByUser(p.selectedCharacterID, 0)
				if !found || party.Leader != f.leader.selectedCharacterID || len(party.Members) != 2 || p.dungeon.runtime != nil {
					t.Fatalf("party must remain intact after closed-map op72 return: found=%v members=%d runtime=%v",
						found, len(party.Members), p.dungeon.runtime)
				}
			}
		})
	}
}

func TestAntonClosedMapAutoForceReturnWholePartyKeepsParty(t *testing.T) {
	for _, tc := range []struct {
		name           string
		dungeonState   byte
		phaseCompleted bool
	}{
		{name: "single_leg_closed", dungeonState: 3, phaseCompleted: false},
		{name: "phase1_completed", dungeonState: 2, phaseCompleted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := syntheticRaidTablePartyFixture(t)
			s := f.service
			var raidKey uint32
			s.raidMu.Lock()
			for key, st := range s.raids {
				raidKey = key
				st.Battle.Dungeons[0].State = tc.dungeonState
				st.Battle.PhaseCompleted = tc.phaseCompleted
			}
			s.raidMu.Unlock()

			s.queueCurrentAntonClosedMapReturns(raidKey)

			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				f.leader.dungeon.mu.Lock()
				lSent := f.leaderRuntime.townReturnOp24Sent
				lOwner := f.leaderRuntime.raidClosedMapReturn
				f.leader.dungeon.mu.Unlock()
				f.member.dungeon.mu.Lock()
				mSent := f.memberRuntime.townReturnOp24Sent
				mOwner := f.memberRuntime.raidClosedMapReturn
				f.member.dungeon.mu.Unlock()
				if lSent && mSent && lOwner != nil && mOwner != nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !f.leaderRuntime.townReturnOp24Sent || !f.memberRuntime.townReturnOp24Sent {
				t.Fatalf("auto closed-map op24 not sent: leader=%v member=%v",
					f.leaderRuntime.townReturnOp24Sent, f.memberRuntime.townReturnOp24Sent)
			}
			for _, p := range []*gameSession{f.leader, f.member} {
				if err := s.commitPendingDungeonReturnForSceneRequest(p, "auto-closed-map-town"); err != nil {
					t.Fatalf("town confirmation failed for %d: %v", p.selectedCharacterID, err)
				}
				party, found := s.runtimePartyManagerForService().SnapshotByUser(p.selectedCharacterID, 0)
				if !found || party.Leader != f.leader.selectedCharacterID || len(party.Members) != 2 || p.dungeon.runtime != nil {
					t.Fatalf("party must remain intact after auto closed-map return: found=%v members=%d runtime=%v",
						found, len(party.Members), p.dungeon.runtime)
				}
			}
		})
	}
}
