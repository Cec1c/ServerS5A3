package equip

import (
	"testing"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func TestRemoveSealOnFirstEquipmentUseHandlesLegacyRawEntryOnly(t *testing.T) {
	raw := make([]byte, 119)
	raw[0x0D] = 1
	source := dnfrepo.ItemStack{
		ItemID:   1001,
		Count:    1,
		RawEntry: raw,
		Extra:    map[string]string{"item_kind": "equipment"},
	}
	entry := dnfrepo.EquipmentEntry{
		SlotIndex: 12,
		ItemID:    1001,
		RawEntry:  append([]byte(nil), raw...),
		Extra:     map[string]string{"item_kind": "equipment"},
	}

	got := removeSealOnFirstEquipmentUse(entry, source)
	if !got.Bind {
		t.Fatal("历史 RawEntry[0x0D]==1 首次穿戴后应变为角色绑定")
	}
	if got.RawEntry[0x0D] != 0 {
		t.Fatalf("历史 RawEntry[0x0D] 未清零: %d", got.RawEntry[0x0D])
	}
	if got.Extra["seal_removed_by_first_equip"] != "1" || got.Extra["trade_locked_by_first_equip"] != "1" {
		t.Fatalf("未写入首次穿戴解封标记: %+v", got.Extra)
	}
	if raw[0x0D] != 1 {
		t.Fatal("不应原地污染调用方 source.RawEntry")
	}
}
