package repository

import (
	"testing"
	"time"
)

// 合并判据只看身份：同 item、Extra 只差发放记账键、一边还带缓存的 0x77 raw 行 →
// 必须合并（现场：宠物饲料 7:189 ×600 与 7:190 ×300 的 Extra 连 source 都一样）。
func TestCanMergeItemStackIgnoresGrantBookkeepingAndRawRow(t *testing.T) {
	existing := ItemStack{
		ItemID:   24,
		Count:    600,
		RawEntry: make([]byte, 0x77),
		Extra: map[string]string{
			"item_kind":                "stackable",
			"pvf_path":                 "stackable/cash/creature/creature_food.stk",
			"stackable_type":           "[feed]",
			"source":                   "cera_package",
			"last_grant_source":        "cera_package",
			"cera_package_source_item": "490701976",
			"stack_limit":              "1000",
		},
	}
	incoming := ItemStack{
		ItemID: 24,
		Count:  300,
		Extra: map[string]string{
			"item_kind":      "stackable",
			"pvf_path":       "stackable/cash/creature/creature_food.stk",
			"stackable_type": "[feed]",
			"source":         "cera_shop_pet_consumable",
		},
	}
	if !CanMergeItemStack(existing, incoming) {
		t.Fatal("same identity with different grant bookkeeping must merge")
	}
	// 身份键大小写不敏感。
	upper := incoming
	upper.Extra = map[string]string{"stackable_type": "[FEED]", "item_kind": "Stackable"}
	if !CanMergeItemStack(existing, upper) {
		t.Fatal("identity keys must compare case-insensitively")
	}
	// 只有一边写了身份键 → 缺省即兼容。
	sparse := ItemStack{ItemID: 24, Count: 1, Extra: map[string]string{"pvf_path": "stackable/cash/creature/creature_food.stk"}}
	if !CanMergeItemStack(existing, sparse) {
		t.Fatal("missing identity keys must stay compatible")
	}
}

func TestCanMergeItemStackRejectsIdentityAndExpirationConflicts(t *testing.T) {
	expire := time.Date(2028, time.April, 4, 22, 0, 0, 0, time.UTC)
	feed := ItemStack{
		ItemID: 24,
		Count:  300,
		Extra: map[string]string{
			"item_kind":      "stackable",
			"pvf_path":       "stackable/cash/creature/creature_food.stk",
			"stackable_type": "[feed]",
		},
	}
	for _, test := range []struct {
		name     string
		incoming ItemStack
	}{
		{
			name:     "different pvf path",
			incoming: ItemStack{ItemID: 24, Extra: map[string]string{"pvf_path": "stackable/cash/creature/rename_card.stk"}},
		},
		{
			name:     "different stackable type",
			incoming: ItemStack{ItemID: 24, Extra: map[string]string{"stackable_type": "[creature]"}},
		},
		{
			name:     "different item",
			incoming: ItemStack{ItemID: 25, Extra: map[string]string{"stackable_type": "[feed]"}},
		},
		{
			name:     "different bind",
			incoming: ItemStack{ItemID: 24, Bind: true, Extra: map[string]string{"stackable_type": "[feed]"}},
		},
		{
			name:     "both sides carry different instance expiry",
			incoming: ItemStack{ItemID: 24, ExpireAt: expire, Extra: map[string]string{"stackable_type": "[feed]"}},
		},
	} {
		existing := feed
		if test.name == "both sides carry different instance expiry" {
			existing.ExpireAt = expire.Add(time.Hour)
		}
		if CanMergeItemStack(existing, test.incoming) {
			t.Fatalf("%s must not merge", test.name)
		}
	}

	// 只有一边写了实例到期时间 → 仍按可合并处理（另一半只是没投影出这个字段）。
	dated := ItemStack{ItemID: 24, ExpireAt: expire, Extra: map[string]string{"stackable_type": "[feed]", "expire_time": "1838498400"}}
	if !CanMergeItemStack(feed, dated) {
		t.Fatal("one-sided instance expiry must stay mergeable")
	}
	// 身份键冲突比较的是"非空值"，空串视为缺省。
	blank := ItemStack{ItemID: 24, Extra: map[string]string{"pvf_path": "   ", "stackable_type": "[feed]"}}
	if !CanMergeItemStack(feed, blank) {
		t.Fatal("whitespace-only identity key must count as missing")
	}
}

func TestItemStackRestrictionIdentityCompatible(t *testing.T) {
	attach := func(value string) map[string]string { return map[string]string{"attach_type": value} }
	lock := func(state, until string) map[string]string {
		return map[string]string{"equipment_lock_state": state, "equipment_unlock_at": until}
	}
	for _, tc := range []struct {
		name        string
		left, right map[string]string
		want        bool
	}{
		{"inherit", nil, attach("  "), true},
		{"account", nil, attach("account"), false},
		{"account_alias", attach("account"), attach(" [ AcCoUnT ] "), true},
		{"different_attach", attach("account"), attach("trade"), false},
		{"explicit_free", nil, attach("free"), false},
		{"trade", nil, attach("[trade]"), false},
		{"sealing", nil, attach("sealing"), false},
		{"unknown", nil, attach("invalid"), false},
		{"restricted", nil, map[string]string{"trade_restriction": " 1 "}, false},
		{"restriction_zero", nil, map[string]string{"trade_restriction": "0"}, true},
		{"first_equip", nil, map[string]string{"trade_locked_by_first_equip": "1"}, false},
		{"seal_removed", nil, map[string]string{"seal_removed_by_first_equip": "yes"}, false},
		{"first_equip_alias", map[string]string{"trade_locked_by_first_equip": "1"}, map[string]string{"seal_removed_by_first_equip": "TRUE"}, true},
		{"first_equip_false", nil, map[string]string{"trade_locked_by_first_equip": " FALSE ", "seal_removed_by_first_equip": "0"}, true},
		{"active", lock("active", ""), nil, false},
		{"pending", lock("2", "1"), nil, false},
		{"lock_states", lock("1", ""), lock("2", ""), false},
		{"active_alias", lock("1", "ignored"), lock(" LOCKED ", ""), true},
		{"pending_alias", lock("unlocking", " 123 "), lock("pending_unlock", "123"), true},
		{"different_deadline", lock("2", "123"), lock("pending_unlock", "124"), false},
		{"missing_deadline", lock("2", ""), lock("2", "124"), false},
		{"no_lock", lock("0", "123"), nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := ItemStack{ItemID: 24, Count: 2, Extra: tc.left}, ItemStack{ItemID: 24, Count: 1, Extra: tc.right}
			for range 2 {
				if ItemStackRestrictionIdentityCompatible(a, b) != tc.want || CanMergeItemStack(a, b) != tc.want {
					t.Fatalf("left=%v right=%v want compatible=%t", a.Extra, b.Extra, tc.want)
				}
				a, b = b, a
			}
		})
	}
}
