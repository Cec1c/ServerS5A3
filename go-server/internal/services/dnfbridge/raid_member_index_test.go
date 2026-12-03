package dnfbridge

import (
	"testing"

	"longheng.io/server/internal/modules/dnf/raid"
)

func TestRuntimeRaidIndexRejectsConflictingLegacyRejoin(t *testing.T) {
	s, a, _ := prepareCurrentRaidTest(t)
	first := s.createRuntimeRaid(a, a.selectedCharacterID, raid.InfoRequest{})
	second := s.createRuntimeRaid(nil, 91, raid.InfoRequest{})
	if _, joined := s.rejoinRuntimeRaid(second.RaidKey, a.selectedCharacterID); joined {
		t.Fatal("legacy rejoin added a character already in another raid")
	}
	if state, ok := s.runtimeRaidForMember(a.selectedCharacterID); !ok || state.RaidKey != first.RaidKey {
		t.Fatal("rejected rejoin changed the original membership")
	}
}
