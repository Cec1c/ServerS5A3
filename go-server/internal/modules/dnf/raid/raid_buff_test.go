package raid

import (
	"encoding/binary"
	"os"
	"testing"

	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestDecodeRaidBuffSystemRequestAndBuildNoti633(t *testing.T) {
	req, err := DecodeRaidBuffSystemRequest([]byte{0x03, 0x01, 0x00, 0x05, 0x00})
	if err != nil {
		t.Fatalf("DecodeRaidBuffSystemRequest error: %v", err)
	}
	if req.BuffType != RaidBuffRestore || req.TargetGroup != 1 || req.TargetCharID != 5 {
		t.Fatalf("decoded = %+v", req)
	}
	if _, err := DecodeRaidBuffSystemRequest([]byte{0x05, 0x01, 0x00, 0x05, 0x00}); err == nil {
		t.Fatal("expected out-of-range buff type error")
	}

	body, err := BuildRaidBuffStatusBody([]RaidBuffBucket{
		{
			BuffType: RaidBuffRestore,
			Entries: []RaidBuffEntry{
				{GroupNumber: 1, TargetCharID: 5, ActiveEndUnix: 1700000060, CooldownEndUnix: 1700000240},
			},
		},
		{
			BuffType: RaidBuffAttackBonus,
			Entries: []RaidBuffEntry{
				{GroupNumber: RaidBuffAllGroups, TargetCharID: 0, ActiveEndUnix: 1700000030, CooldownEndUnix: 1700000420},
			},
		},
	})
	if err != nil {
		t.Fatalf("BuildRaidBuffStatusBody error: %v", err)
	}
	// Expected: 1 + 2*(2 + 12) = 29 bytes, sorted by BuffType (1 before 3).
	if len(body) != 29 {
		t.Fatalf("len(body) = %d, want 29", len(body))
	}
	if body[0] != 2 {
		t.Fatalf("bucketCount = %d, want 2", body[0])
	}
	if body[1] != RaidBuffAttackBonus || body[2] != 1 {
		t.Fatalf("bucket0 header = (%d, %d)", body[1], body[2])
	}
	if g := binary.LittleEndian.Uint16(body[3:5]); g != RaidBuffAllGroups {
		t.Fatalf("bucket0 group = %#x, want 0xffff", g)
	}
	if activeEnd := binary.LittleEndian.Uint32(body[7:11]); activeEnd != 1700000030 {
		t.Fatalf("bucket0 activeEnd = %d", activeEnd)
	}
	if cdEnd := binary.LittleEndian.Uint32(body[11:15]); cdEnd != 1700000420 {
		t.Fatalf("bucket0 cdEnd = %d", cdEnd)
	}
	if body[15] != RaidBuffRestore || body[16] != 1 {
		t.Fatalf("bucket1 header = (%d, %d)", body[15], body[16])
	}
	if g := binary.LittleEndian.Uint16(body[17:19]); g != 1 {
		t.Fatalf("bucket1 group = %d, want 1", g)
	}
	if charID := binary.LittleEndian.Uint16(body[19:21]); charID != 5 {
		t.Fatalf("bucket1 charID = %d, want 5", charID)
	}
}

func TestLoadRaidBuffSpecsRealPVF(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("requires current PVF")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"etc/raid/anton.etc.buff", "etc/raid/luke/luke.etc.buff"} {
		specs, err := LoadRaidBuffSpecs(archive, p)
		if err != nil {
			t.Fatalf("LoadRaidBuffSpecs(%s) error: %v", p, err)
		}
		defaults := DefaultRaidBuffSpecs()
		if len(specs) != len(defaults) {
			t.Fatalf("%s len = %d, want %d", p, len(specs), len(defaults))
		}
		for k, want := range defaults {
			if got := specs[k]; got != want {
				t.Fatalf("%s spec[%d] = %+v, want %+v", p, k, got, want)
			}
		}
	}
}
