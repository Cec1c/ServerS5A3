package dnfbridge

import (
	"errors"
	"slices"
	"testing"
)

func newEnchantBeadTestCatalog(t *testing.T) (*pvfDungeonDropCatalog, dungeonDropCatalogTestSource) {
	t.Helper()
	source := dungeonDropCatalogTestSource{
		"monster/monster.lst":             "",
		"stackable/stackable.lst":         "8801 `bead/fire_bead.stk`\n8802 `bead/plain_bead.stk`\n9001 `card/fire_card.stk`\n",
		"equipment/equipment.lst":         "700 `weapon/test_coat.equ`\n701 `weapon/test_sword.equ`\n",
		"stackable/bead/fire_bead.stk":    "[name] `Fire Bead`\n[stackable type] `[material]`\n[monster card id] 9001\n[bead limited usable item] 700 701\n",
		"stackable/bead/plain_bead.stk":   "[name] `Plain Bead`\n[stackable type] `[material]`\n",
		"stackable/card/fire_card.stk":    "[name] `Fire Card`\n[string data] `icon.img` `[coat]` `[weapon]`\n[enchant index] 0 1 2\n",
		"equipment/weapon/test_coat.equ":  "[name] `Test Coat`\n[equipment type] `[coat]`\n[durability] 57\n",
		"equipment/weapon/test_sword.equ": "[name] `Test Sword`\n[equipment type] `[weapon]`\n[durability] 57\n",
	}
	catalog, err := newPVFDungeonDropCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	return catalog, source
}

func TestResolveCurrentEnchantBeadMetadata(t *testing.T) {
	catalog, source := newEnchantBeadTestCatalog(t)
	resolution, err := resolveCurrentEnchantBeadMetadata(catalog, source, 8801, 700)
	if err != nil {
		t.Fatalf("resolve error = %v", err)
	}
	if resolution.CardItemID != 9001 {
		t.Fatalf("card id = %d, want 9001", resolution.CardItemID)
	}
	if len(resolution.TargetWhitelist) != 2 || resolution.TargetWhitelist[0] != 700 || resolution.TargetWhitelist[1] != 701 {
		t.Fatalf("whitelist = %v", resolution.TargetWhitelist)
	}
	if len(resolution.AllowedEquipmentTypes) != 2 || resolution.AllowedEquipmentTypes[0] != "[coat]" || resolution.AllowedEquipmentTypes[1] != "[weapon]" {
		t.Fatalf("allowed types = %v, want icon entry skipped", resolution.AllowedEquipmentTypes)
	}
	if len(resolution.UpgradeCounts) != 3 || resolution.UpgradeCounts[0] != 0 || resolution.UpgradeCounts[1] != 1 || resolution.UpgradeCounts[2] != 2 {
		t.Fatalf("upgrade counts = %v", resolution.UpgradeCounts)
	}
	if resolution.TargetKind != "equipment" || resolution.TargetEquipmentType != "[coat]" {
		t.Fatalf("target = %+v", resolution)
	}
	if resolution.CardPVFPath != "stackable/card/fire_card.stk" {
		t.Fatalf("card path = %q", resolution.CardPVFPath)
	}
}

func TestResolveCurrentEnchantBeadMetadataInvalidBeads(t *testing.T) {
	catalog, source := newEnchantBeadTestCatalog(t)
	tests := []struct {
		name string
		bead int64
	}{
		{name: "bead without card", bead: 8802},
		{name: "unknown bead", bead: 9999},
		{name: "equipment as bead", bead: 700},
		{name: "zero bead", bead: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resolution, err := resolveCurrentEnchantBeadMetadata(catalog, source, tc.bead, 700)
			if err != nil {
				t.Fatalf("resolve error = %v", err)
			}
			if resolution.CardItemID != 0 {
				t.Fatalf("card id = %d, want 0 for invalid bead", resolution.CardItemID)
			}
		})
	}
}

func TestResolveCurrentEnchantBeadMetadataUnresolvedTarget(t *testing.T) {
	catalog, source := newEnchantBeadTestCatalog(t)
	resolution, err := resolveCurrentEnchantBeadMetadata(catalog, source, 8801, 9999)
	if err != nil {
		t.Fatalf("resolve error = %v", err)
	}
	if resolution.CardItemID != 9001 {
		t.Fatalf("card id = %d, want 9001", resolution.CardItemID)
	}
	if resolution.TargetKind != "" {
		t.Fatalf("target kind = %q, want empty for unresolved target", resolution.TargetKind)
	}
}

func TestResolveCurrentEnchantBeadCardPool(t *testing.T) {
	_, source := newEnchantBeadTestCatalog(t)
	source["stackable/stackable.lst"] += "9002 `card/second.stk`\n"
	source["stackable/card/second.stk"] = "[string data] `[weapon]`\n[enchant index] 0 3\n"
	const path = "stackable/bead/fire_bead.stk"
	const pool = "[stackable type] `[enchant waste]` 0\n[bead limited usable item] 701\n[monster card id] "
	source[path] = pool + "9001 9002 9001\n"
	catalog, err := newPVFDungeonDropCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int64{9001, 9002, 9001} {
		calls := 0
		got, err := resolveCurrentEnchantBeadWithPicker(catalog, source, 8801, 701, func(n int) (int, error) {
			calls++
			if n != 3 {
				t.Fatalf("pool length %d, want 3", n)
			}
			return i, nil
		})
		if err != nil || calls != 1 || got.CardItemID != want || !slices.Equal(got.TargetWhitelist, []int64{701}) {
			t.Fatalf("index=%d calls=%d got=%+v err=%v", i, calls, got, err)
		}
		if i == 1 && (got.CardPVFPath != "stackable/card/second.stk" || !slices.Equal(got.AllowedEquipmentTypes, []string{"[weapon]"}) || !slices.Equal(got.UpgradeCounts, []int64{0, 3})) {
			t.Fatalf("wrong card metadata: %+v", got)
		}
	}
	for _, bad := range []int{-1, 3} {
		got, err := resolveCurrentEnchantBeadWithPicker(catalog, source, 8801, 701, func(int) (int, error) { return bad, nil })
		if err == nil || got.CardItemID != 0 {
			t.Fatalf("invalid index %d resolved: %+v err=%v", bad, got, err)
		}
	}
	fail := errors.New("draw failed")
	got, err := resolveCurrentEnchantBeadWithPicker(catalog, source, 8801, 701, func(int) (int, error) { return 0, fail })
	if !errors.Is(err, fail) || got.CardItemID != 0 {
		t.Fatalf("draw failed open: %+v err=%v", got, err)
	}
	source[path] = pool + "9001 9999\n[enchant index] 9001\n"
	got, err = resolveCurrentEnchantBeadWithPicker(catalog, source, 8801, 701, func(int) (int, error) { return 1, nil })
	if err != nil || got.CardItemID != 0 {
		t.Fatalf("unresolved card fell back: %+v err=%v", got, err)
	}
}

func TestResolveCurrentEnchantBeadPreservesFixedCards(t *testing.T) {
	const kind = "[stackable type] `[enchant waste]` 0\n"
	for _, script := range []string{
		kind + "[bead limited usable item] 701\n[monster card id] 9001",
		kind + "[enchant index] 9001",
		kind + "[monster card id] 9001 9999",
		kind + "[bead limited usable item] 700 701\n[monster card id] 9001 9999",
		kind + "[target item id] 701\n[monster card id] 9001 9999",
		"[stackable type] `[material]` 0\n[bead limited usable item] 701\n[monster card id] 9001 9999",
	} {
		catalog, source := newEnchantBeadTestCatalog(t)
		source["stackable/bead/fire_bead.stk"] = script + "\n"
		got, err := resolveCurrentEnchantBeadWithPicker(catalog, source, 8801, 701, func(int) (int, error) { t.Fatal("unexpected draw"); return 0, nil })
		if err != nil || got.CardItemID != 9001 {
			t.Fatalf("script=%q got=%+v err=%v", script, got, err)
		}
	}
}

func TestEnchantBeadCardDrawBounds(t *testing.T) {
	if _, err := randomBeadCardIndex(0); err == nil {
		t.Fatal("accepted an empty draw")
	}
	if _, err := chooseBeadCard([]int64{1, 2}, nil); err == nil {
		t.Fatal("accepted a nil picker")
	}
	for _, n := range []int{1, 3, 282, 546} {
		i, err := randomBeadCardIndex(n)
		if err != nil || i < 0 || i >= n {
			t.Fatalf("n=%d index=%d err=%v", n, i, err)
		}
	}
}
