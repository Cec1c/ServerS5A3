package dnfbridge

import (
	"testing"
	"time"
)

func TestRealPVFAntonPartyRevealWaitsForViewerChoice(t *testing.T) {
	f, sessions := r195MovieStageFixture(t, "anton_phase0")
	early, late := sessions[0], sessions[1]
	flow := f.state.Battle.RewardFlow[0]
	flow.AutoSelectAt = time.Now().Add(5 * time.Minute)
	flow.PartySelectAfter = nil

	dispatchAntonCardRequest(t, f, early, 659, []byte{1})
	dispatchAntonCardRequest(t, f, early, 660, []byte{1, 0})
	if card := flow.Party[early.selectedCharacterID]; card == nil || !card.Committed || len(currentAntonPartyDisplayItems(card.Plan)) == 0 {
		t.Fatal("fixture requires a committed teammate card with visible items")
	}
	conn := late.conn.(*bufferConn)
	conn.write.Reset()
	dispatchAntonCardRequest(t, f, late, 659, []byte{1})
	if err := f.service.sendCurrentAntonRewardFlowProjection(late, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	wire := r195ReadFiendRewardWire(t, conn.write.Bytes())
	if len(wire.owners[1]) == 0 || len(wire.items) != 0 {
		t.Fatalf("viewer must receive its own selection page before any real teammate reward: %+v", wire)
	}
	if flow.PartySelectAfter[late.selectedCharacterID].IsZero() || currentRaidOwnerRewardsCommitted(flow, late.selectedCharacterID) {
		t.Fatal("viewer must retain its independent choice window")
	}

	conn.write.Reset()
	dispatchAntonCardRequest(t, f, late, 660, []byte{1, 0})
	wire = r195ReadFiendRewardWire(t, conn.write.Bytes())
	if got := wire.owners[1]; len(got) != 2 || got[0] != late.selectedCharacterID || got[1] != early.selectedCharacterID || len(wire.items) < 2 {
		t.Fatalf("viewer's own flip must also restore its teammate's committed reward: %+v", wire)
	}
}
