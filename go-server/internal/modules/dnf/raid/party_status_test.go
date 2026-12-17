package raid

import (
	"encoding/binary"
	"testing"
)

func TestBuildPartyStatusBodyWireLayout(t *testing.T) {
	rows := []PartyStatusRow{
		{
			GroupNumber:   1,
			MemberCharIDs: []uint16{19, 20},
			UsedCoinCount: 3,
			RoomStage:     -1,
			MonsterHPs:    []uint32{45},
		},
		{
			GroupNumber:   0,
			MemberCharIDs: []uint16{77},
			UsedCoinCount: 0,
			RoomStage:     -1,
		},
	}
	body, err := BuildPartyStatusBody(rows)
	if err != nil {
		t.Fatalf("BuildPartyStatusBody: %v", err)
	}
	off := 0
	if body[off] != 2 {
		t.Fatalf("partyCount = %d, want 2", body[off])
	}
	off++
	// Row 0
	if got := binary.LittleEndian.Uint16(body[off : off+2]); got != 1 {
		t.Fatalf("row0 group = %d, want 1", got)
	}
	off += 2
	if body[off] != 2 {
		t.Fatalf("row0 memberCount = %d, want 2", body[off])
	}
	off++
	if got := binary.LittleEndian.Uint16(body[off : off+2]); got != 19 {
		t.Fatalf("row0 member[0] = %d, want 19", got)
	}
	off += 2
	if got := binary.LittleEndian.Uint16(body[off : off+2]); got != 20 {
		t.Fatalf("row0 member[1] = %d, want 20", got)
	}
	off += 2
	if got := binary.LittleEndian.Uint32(body[off : off+4]); got != 3 {
		t.Fatalf("row0 usedCoins = %d, want 3", got)
	}
	off += 4
	if got := binary.LittleEndian.Uint32(body[off : off+4]); got != 0xFFFFFFFF {
		t.Fatalf("row0 roomStage = %#x, want 0xffffffff", got)
	}
	off += 4
	if body[off] != 1 {
		t.Fatalf("row0 buffCount = %d, want 1", body[off])
	}
	off++
	if got := binary.LittleEndian.Uint32(body[off : off+4]); got != 45 {
		t.Fatalf("row0 buff[0] = %d, want 45", got)
	}
	off += 4
	// Row 1
	if got := binary.LittleEndian.Uint16(body[off : off+2]); got != 0 {
		t.Fatalf("row1 group = %d, want 0", got)
	}
	off += 2
	if body[off] != 1 {
		t.Fatalf("row1 memberCount = %d, want 1", body[off])
	}
	off++
	if got := binary.LittleEndian.Uint16(body[off : off+2]); got != 77 {
		t.Fatalf("row1 member[0] = %d, want 77", got)
	}
	off += 2
	if got := binary.LittleEndian.Uint32(body[off : off+4]); got != 0 {
		t.Fatalf("row1 usedCoins = %d, want 0", got)
	}
	off += 4
	if got := binary.LittleEndian.Uint32(body[off : off+4]); got != 0xFFFFFFFF {
		t.Fatalf("row1 roomStage = %#x, want 0xffffffff", got)
	}
	off += 4
	if body[off] != 0 {
		t.Fatalf("row1 buffCount = %d, want 0", body[off])
	}
	off++
	if off != len(body) {
		t.Fatalf("consumed %d bytes, total len %d", off, len(body))
	}
}

func TestDecodeMonsterStatusReportWireLayoutAndBounds(t *testing.T) {
	body := make([]byte, 5+3*4)
	binary.LittleEndian.PutUint32(body[0:4], 2)
	body[4] = 3
	binary.LittleEndian.PutUint32(body[5:9], 0)
	binary.LittleEndian.PutUint32(body[9:13], 63)
	binary.LittleEndian.PutUint32(body[13:17], 150) // clamped to 100

	got, err := DecodeMonsterStatusReport(body)
	if err != nil {
		t.Fatalf("DecodeMonsterStatusReport: %v", err)
	}
	if got.RoomStage != 2 || len(got.MonsterHPs) != 3 || got.MonsterHPs[0] != 0 || got.MonsterHPs[1] != 63 || got.MonsterHPs[2] != 100 {
		t.Fatalf("got = %+v, want stage=2 hps=[0 63 100]", got)
	}
	if !got.Equal(got.Clone()) {
		t.Fatal("Clone should equal original")
	}
	if _, err := DecodeMonsterStatusReport(body[:4]); err == nil {
		t.Fatal("expected short body error")
	}
	if _, err := DecodeMonsterStatusReport(body[:len(body)-1]); err == nil {
		t.Fatal("expected length mismatch error")
	}
	badCount := make([]byte, 5+(MaxRaidMonsterStatusCount+1)*4)
	badCount[4] = MaxRaidMonsterStatusCount + 1
	if _, err := DecodeMonsterStatusReport(badCount); err == nil {
		t.Fatal("expected max count error")
	}
}
