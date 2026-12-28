package inventory

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestEventPermanentArmorPreservesInstance(t *testing.T) {
	g, req, now := eventItemFixture(t, EventPermanentArmor)

	got, err := ApplyEventItem(context.Background(), g, req, now)
	if err != nil {
		t.Fatalf("ApplyEventItem() error = %v, want nil", err)
	}
	if got.Remaining != 0 {
		t.Fatalf("Remaining = %d, want 0", got.Remaining)
	}
	if got.Target.ItemID != 201 {
		t.Fatalf("Target.ItemID = %d, want 201", got.Target.ItemID)
	}
	if !got.Target.ExpireAt.IsZero() {
		t.Fatalf("Target.ExpireAt = %v, want zero value", got.Target.ExpireAt)
	}
	if !got.Target.Bind {
		t.Fatal("Target.Bind = false, want true")
	}
	if got.Target.Extra["enchant_card_id"] != "12345" {
		t.Fatalf("Target.Extra[enchant_card_id] = %v, want 12345", got.Target.Extra["enchant_card_id"])
	}

	raw := got.Target.RawEntry
	if len(raw) != currentItemListEntrySize {
		t.Fatalf("len(Target.RawEntry) = %d, want currentItemListEntrySize %d", len(raw), currentItemListEntrySize)
	}
	if v := binary.LittleEndian.Uint32(raw[0x0e:]); v != 12345 {
		t.Fatalf("RawEntry u32 LE at 0x0e = %d, want 12345", v)
	}
	if raw[0x12] != 3 {
		t.Fatalf("RawEntry byte at 0x12 = %d, want 3", raw[0x12])
	}
	if v := binary.LittleEndian.Uint32(raw[0x38:]); v != 0 {
		t.Fatalf("RawEntry u32 LE at 0x38 = %d, want 0", v)
	}
	if raw[10] != 12 {
		t.Fatalf("RawEntry byte at 10 = %d, want 12", raw[10])
	}
	if raw[0x59] != 7 {
		t.Fatalf("RawEntry byte at 0x59 = %d, want 7", raw[0x59])
	}
	if got.Target.Extra["raw_entry_hex"] != hex.EncodeToString(raw) {
		t.Fatalf("Target.Extra[raw_entry_hex] = %v, want %s", got.Target.Extra["raw_entry_hex"], hex.EncodeToString(raw))
	}
}
