package dnfbridge

import (
	"encoding/binary"
	"testing"
)

func TestRaidParticipation584DeltaSkipsUnchangedSquad(t *testing.T) {
	// Squad 1 (char 99) stays in dungeon 213 while squad 2 (char 100) enters 215.
	previous := map[uint16]currentRaidParticipationPosition{
		99: {DungeonID: 213, GroupIndex: 1, RunID: "run-a"},
	}
	next := map[uint16]currentRaidParticipationPosition{
		99:  {DungeonID: 213, GroupIndex: 1, RunID: "run-a"},
		100: {DungeonID: 215, GroupIndex: 2, RunID: "run-b"},
	}
	packets, _ := currentRaidParticipationProjection(previous, next, false, nil)
	for _, pkt := range packets {
		dungeonID := binary.LittleEndian.Uint32(pkt.body[1:5])
		if dungeonID == 213 {
			t.Fatalf("unchanged squad in dungeon 213 must not be cleared/rebuilt: %x", pkt.body)
		}
	}
	if len(packets) != 2 {
		t.Fatalf("expected only 2 delta frames (op0+op2 for squad 2), got %d", len(packets))
	}
}

func TestRaidInfoQuerySkipsMode8AndPreservesProfileCacheAcrossDungeonSceneBump(t *testing.T) {
	s, leader, member, lc, _, state := prepareApprovedCurrentRaid(t)
	leader.connectionTownActorOwnerChannel = 23
	member.connectionTownActorOwnerChannel = 23
	req := []byte{2, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(req[1:], state.RaidKey)

	// First open primes compact NOTI 752 once without bursting mode8.
	lc.write.Reset()
	if err := s.handleOnlineRequestRaidInfo(leader, req); err != nil {
		t.Fatal(err)
	}
	profiles1, appearances1 := currentRaidProfileAndAppearanceFrameCounts(t, lc.write.Bytes())
	if appearances1 != 0 {
		t.Fatalf("first roster open must not burst mode8, got %d", appearances1)
	}

	// Entering/leaving a dungeon bumps sceneBootstrapActorGeneration; compact
	// NOTI 752 cache must survive and not resend on subsequent roster opens.
	leader.sceneBootstrapActorGeneration++
	lc.write.Reset()
	if err := s.handleOnlineRequestRaidInfo(leader, req); err != nil {
		t.Fatal(err)
	}
	profiles2, appearances2 := currentRaidProfileAndAppearanceFrameCounts(t, lc.write.Bytes())
	if profiles1 == 0 && profiles2 != 0 {
		t.Fatalf("unexpected profile resend after scene bump: %d", profiles2)
	}
	if profiles2 != 0 || appearances2 != 0 {
		t.Fatalf("reopen after dungeon transition should send 0 profile/mode8 frames, got profiles=%d appearances=%d", profiles2, appearances2)
	}
}
