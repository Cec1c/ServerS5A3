package dnfbridge

import (
	"encoding/binary"
	"testing"

	"longheng.io/server/internal/modules/dnf/raid"
)

func TestCurrentRaidPartyStatusRowsAndPacketEncoding(t *testing.T) {
	state := runtimeRaidState{
		Started: true,
		Members: []runtimeRaidMemberState{
			{CharID: 30, GroupIndex: 2, SlotOrder: 0},
			{CharID: 19, GroupIndex: 1, SlotOrder: 0},
			{CharID: 20, GroupIndex: 1, SlotOrder: 1},
			{CharID: 44, GroupIndex: 0, SlotOrder: 0},
		},
		Battle: &runtimeRaidBattle{
			Mode:     1,
			RunCoins: map[string]uint32{"run-1": 2, "run-2": 1},
		},
	}

	// Only group 1 is in dungeon; in-town group 2 and unassigned member 44 must NOT appear
	// so compact status board does not render blank rows for returned/in-town squads.
	positions := map[uint16]currentRaidParticipationPosition{
		19: {DungeonID: 210, GroupIndex: 1, RunID: "run-1"},
		20: {DungeonID: 210, GroupIndex: 1, RunID: "run-1"},
	}
	pkt, sig, ok, err := currentRaidPartyStatusPacket(state, positions)
	if err != nil || !ok {
		t.Fatalf("currentRaidPartyStatusPacket ok=%v err=%v", ok, err)
	}
	if pkt.opcode != raid.RaidPartyStatusMsgID {
		t.Fatalf("opcode = %d, want %d", pkt.opcode, raid.RaidPartyStatusMsgID)
	}
	if sig == ([32]byte{}) {
		t.Fatal("expected non-zero signature")
	}
	body := pkt.body
	if body[0] != 1 {
		t.Fatalf("partyCount = %d, want 1", body[0])
	}
	if g := binary.LittleEndian.Uint16(body[1:3]); g != 1 {
		t.Fatalf("row0 group = %d, want 1", g)
	}
	if body[3] != 2 {
		t.Fatalf("row0 members = %d, want 2", body[3])
	}
	if m0 := binary.LittleEndian.Uint16(body[4:6]); m0 != 19 {
		t.Fatalf("row0 m0 = %d, want 19", m0)
	}
	if m1 := binary.LittleEndian.Uint16(body[6:8]); m1 != 20 {
		t.Fatalf("row0 m1 = %d, want 20", m1)
	}
	if coins := binary.LittleEndian.Uint32(body[8:12]); coins != 2 {
		t.Fatalf("row0 coins = %d, want 2", coins)
	}

	// Two separate runs sharing GroupIndex=1 must split into 2 rows (not collapse into 1).
	twoSameGroupPositions := map[uint16]currentRaidParticipationPosition{
		19: {DungeonID: 210, GroupIndex: 1, RunID: "run-1"},
		20: {DungeonID: 210, GroupIndex: 1, RunID: "run-2"},
	}
	rows := currentRaidPartyStatusRows(state, twoSameGroupPositions)
	if len(rows) != 2 {
		t.Fatalf("same-group two runs len = %d, want 2 (%+v)", len(rows), rows)
	}
	if rows[0].GroupNumber != 1 || len(rows[0].MemberCharIDs) != 1 || rows[0].MemberCharIDs[0] != 19 || rows[0].UsedCoinCount != 2 {
		t.Fatalf("row0 = %+v, want group=1 member=[19] coins=2", rows[0])
	}
	if rows[1].GroupNumber != 1 || len(rows[1].MemberCharIDs) != 1 || rows[1].MemberCharIDs[0] != 20 || rows[1].UsedCoinCount != 1 {
		t.Fatalf("row1 = %+v, want group=1 member=[20] coins=1", rows[1])
	}

	// When all squads return to town, NOTI 634 sends 0 rows to clear compact status board cleanly.
	emptyPkt, _, emptyOK, err := currentRaidPartyStatusPacket(state, nil)
	if err != nil || !emptyOK {
		t.Fatalf("empty packet ok=%v err=%v", emptyOK, err)
	}
	if len(emptyPkt.body) != 1 || emptyPkt.body[0] != 0 {
		t.Fatalf("empty packet body = %x, want 00", emptyPkt.body)
	}
}
