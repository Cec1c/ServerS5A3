package itemtransfer

import (
	"encoding/binary"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

func TestSealedRequiresExplicitEvidenceAndHonorsOverrides(t *testing.T) {
	for _, tc := range []struct {
		name       string
		extra      map[string]string
		rawSeal    byte
		bind, want bool
	}{
		{"bind_alone", nil, 0, true, false},
		{"raw", nil, 1, false, true},
		{"flag", map[string]string{"seal_flag": "1"}, 0, true, true},
		{"zero_over_raw", map[string]string{"seal_flag": "0"}, 1, true, false},
		{"invalid_over_raw", map[string]string{"seal_flag": "oops"}, 1, true, false},
		{"alias", map[string]string{"seal": "1"}, 0, false, true},
		{"primary_over_alias", map[string]string{"seal_flag": "0", "seal": "1"}, 1, false, false},
		{"first_equip", map[string]string{"seal_flag": "1", "trade_locked_by_first_equip": "yes"}, 1, false, false},
		{"removed", map[string]string{"seal_removed_by_first_equip": "TRUE"}, 1, false, false},
		{"false_flag", map[string]string{"trade_locked_by_first_equip": " FALSE "}, 1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := repo.ItemStack{Bind: tc.bind, Extra: tc.extra, RawEntry: make([]byte, 119)}
			s.RawEntry[13] = tc.rawSeal
			if Sealed(s) != tc.want {
				t.Fatalf("sealed=%t", Sealed(s))
			}
		})
	}
}

func TestExpiryEvidenceCannotBeRelaxedByOtherProjection(t *testing.T) {
	now := time.Unix(1700000000, 0)
	for _, tc := range []struct {
		name   string
		mutate func(*repo.ItemStack)
		want   bool
	}{
		{"none", func(*repo.ItemStack) {}, false},
		{"expire_at", func(s *repo.ItemStack) { s.ExpireAt = now }, true},
		{"extra_decimal", func(s *repo.ItemStack) { s.Extra["expire_unix"] = "1700000000" }, true},
		{"extra_hex", func(s *repo.ItemStack) { s.Extra["expire_time"] = "0x6553f100" }, true},
		{"raw_offset", func(s *repo.ItemStack) { binary.LittleEndian.PutUint32(s.RawEntry[0x38:0x3c], uint32(now.Unix())) }, true},
		{"future_projection_cannot_hide_raw", func(s *repo.ItemStack) {
			s.ExpireAt = now.Add(time.Hour)
			s.Extra["expire_time"] = "1800000000"
			binary.LittleEndian.PutUint32(s.RawEntry[0x38:0x3c], uint32(now.Unix()-1))
		}, true},
		{"unrelated_bytes", func(s *repo.ItemStack) { binary.LittleEndian.PutUint32(s.RawEntry[0x34:0x38], 1) }, false},
		{"future", func(s *repo.ItemStack) {
			s.ExpireAt = now.Add(time.Second)
			binary.LittleEndian.PutUint32(s.RawEntry[0x38:0x3c], uint32(now.Unix()+1))
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := repo.ItemStack{RawEntry: make([]byte, 119), Extra: map[string]string{}}
			tc.mutate(&s)
			if Expired(s, now) != tc.want {
				t.Fatalf("expired=%t", Expired(s, now))
			}
		})
	}
}
