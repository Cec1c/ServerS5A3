package dnfbridge

import (
	"context"
	"encoding/binary"
	"os"
	"reflect"
	"testing"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

const saviorTriumphShortSwordDrawing = "" +
	"[name]\n" +
	"`圣耀救赎短剑  设计图`\n" +
	"[grade]\n" +
	"96\n" +
	"[rarity]\n" +
	"4\n" +
	"[usable job]\n" +
	"`[all]`\n" +
	"[/usable job]\n" +
	"[attach type]\n" +
	"`[trade]`\n" +
	"[minimum level]\n" +
	"90\n" +
	"[stackable type]\n" +
	"`[recipe]` 1\n" +
	"[string data]\n" +
	"`[weaving]`\n" +
	"[/string data]\n" +
	"[need material]\n" +
	"10158964 25\n" +
	"[/need material]\n" +
	"[input item]\n" +
	"101000497 1 10158964 40 10159623 128 10157918 50\n" +
	"[/input item]\n" +
	"[output item]\n" +
	"101000728 1\n" +
	"[/output item]\n" +
	"[maintain ability]\n" +
	"`normal`\n" +
	"[maintain socket stat]\n"

const antonMedalAmuletDrawing = "" +
	"[name]\n" +
	"`安徒恩的征伐勋章 - 项链  设计图`\n" +
	"[grade]\n" +
	"84\n" +
	"[rarity]\n" +
	"6\n" +
	"[usable job]\n" +
	"`[all]`\n" +
	"[/usable job]\n" +
	"[attach type]\n" +
	"`[trade]`\n" +
	"[minimum level]\n" +
	"84\n" +
	"[stackable type]\n" +
	"`[recipe]` 1\n" +
	"[string data]\n" +
	"`[weaving]`\n" +
	"[/string data]\n" +
	"[monster card id]\n" +
	"0\n" +
	"[/monster card id]\n" +
	"[need material]\n" +
	"10093971 175\n" +
	"[/need material]\n" +
	"[input item]\n" +
	"100300210 1 10093972 210 3160 500 3167 500 10000224 1\n" +
	"[/input item]\n" +
	"[output item]\n" +
	"100300214 1\n" +
	"[/output item]\n" +
	"[need skill]\n" +
	"[/need skill]\n" +
	"[maintain ability]\n" +
	"`normal`\n" +
	"[minimum itemmaking level]\n" +
	"`amulet` 8\n"

func TestSaviorTriumphAndAntonMedalUpgradeEndToEnd(t *testing.T) {
	source := cosmosAccessoryTestSource{
		"monster/monster.lst": "",
		"equipment/equipment.lst": "101000497 `character/swordman/weapon/ssword/101000497.equ`\n" +
			"101000728 `character/swordman/weapon/ssword/101000728.equ`\n" +
			"100300210 `character/common/amulet/100300210.equ`\n" +
			"100300214 `character/common/amulet/100300214.equ`\n",
		"equipment/character/swordman/weapon/ssword/101000497.equ": "[equipment type]\n`[weapon]`\n[grade]\n90\n[attach type]\n`[trade]`\n[durability]\n35\n",
		"equipment/character/swordman/weapon/ssword/101000728.equ": "[equipment type]\n`[weapon]`\n[grade]\n96\n[attach type]\n`[trade]`\n[durability]\n35\n",
		"equipment/character/common/amulet/100300210.equ":          "[equipment type]\n`[amulet]`\n[grade]\n84\n[attach type]\n`[trade]`\n[durability]\n40\n",
		"equipment/character/common/amulet/100300214.equ":          "[equipment type]\n`[amulet]`\n[grade]\n84\n[attach type]\n`[trade]`\n[durability]\n40\n",
		"stackable/stackable.lst": "10159667 `10159001/10159667.stk`\n" +
			"10095691 `10095001/10095691.stk`\n" +
			"10158964 `10158001/10158964.stk`\n" +
			"10159623 `10159001/10159623.stk`\n" +
			"10157918 `10157001/10157918.stk`\n" +
			"10093971 `10093001/10093971.stk`\n" +
			"10093972 `10093001/10093972.stk`\n" +
			"3160 `material/3160.stk`\n" +
			"3167 `material/3167.stk`\n" +
			"10000224 `indexnamed/furnace.stk`\n",
		"stackable/10159001/10159667.stk": saviorTriumphShortSwordDrawing,
		"stackable/10095001/10095691.stk": antonMedalAmuletDrawing,
		"stackable/10158001/10158964.stk": "[stackable type]\n`[material]`\n[stack limit]\n999\n",
		"stackable/10159001/10159623.stk": "[stackable type]\n`[material]`\n[stack limit]\n999\n",
		"stackable/10157001/10157918.stk": "[stackable type]\n`[material]`\n[stack limit]\n999\n",
		"stackable/10093001/10093971.stk": "[stackable type]\n`[material]`\n[stack limit]\n999\n",
		"stackable/10093001/10093972.stk": "[stackable type]\n`[material]`\n[stack limit]\n999\n",
		"stackable/material/3160.stk":     "[stackable type]\n`[material]`\n[stack limit]\n999\n",
		"stackable/material/3167.stk":     "[stackable type]\n`[material]`\n[stack limit]\n999\n",
		"stackable/indexnamed/furnace.stk": "[stackable type]\n`[material]`\n[stack limit]\n999\n",
	}

	ctx := context.Background()
	repos := dnfrepomemory.NewMemoryGroup()
	items, err := newPVFDungeonDropCatalog(source)
	if err != nil {
		t.Fatal(err)
	}

	rawWeapon := make([]byte, currentItemListEntryWireSize)
	binary.LittleEndian.PutUint16(rawWeapon[0:2], 9)
	binary.LittleEndian.PutUint32(rawWeapon[2:6], 101000497)
	binary.LittleEndian.PutUint32(rawWeapon[6:10], 11111)
	rawWeapon[0x0A] = 12
	binary.LittleEndian.PutUint16(rawWeapon[0x0B:0x0D], 35)

	rawMedal := make([]byte, currentItemListEntryWireSize)
	binary.LittleEndian.PutUint16(rawMedal[0:2], 10)
	binary.LittleEndian.PutUint32(rawMedal[2:6], 100300210)
	binary.LittleEndian.PutUint32(rawMedal[6:10], 22222)
	rawMedal[0x0A] = 10
	binary.LittleEndian.PutUint16(rawMedal[0x0B:0x0D], 40)

	// Intentionally give EXACT op25 crafting materials (40 refined terranium, NOT 40+25=65;
	// and ZERO Anton nerve cells 10093971) to prove shop-price [need material] is NOT double-charged.
	inventory := dnfrepo.InventoryRecord{
		CharacterID: "29",
		Slots: map[string]dnfrepo.ItemStack{
			"0:9":   {ItemID: 101000497, Count: 1, RawEntry: rawWeapon, Extra: map[string]string{"item_kind": "equipment", "pvf_path": "equipment/character/swordman/weapon/ssword/101000497.equ"}},
			"0:10":  {ItemID: 100300210, Count: 1, RawEntry: rawMedal, Extra: map[string]string{"item_kind": "equipment", "pvf_path": "equipment/character/common/amulet/100300210.equ"}},
			"0:69":  {ItemID: 10159667, Count: 1},
			"0:70":  {ItemID: 10095691, Count: 1},
			"0:121": {ItemID: 10158964, Count: 40},
			"0:122": {ItemID: 10159623, Count: 128},
			"0:123": {ItemID: 10157918, Count: 50},
			"0:124": {ItemID: 10093972, Count: 210},
			"0:125": {ItemID: 3160, Count: 500},
			"0:126": {ItemID: 3167, Count: 500},
			"0:127": {ItemID: 10000224, Count: 1},
		},
	}
	for _, err := range []error{
		repos.Character.Save(ctx, dnfrepo.CharacterRecord{CharacterID: "29", AccountID: "acct-raid-all", Level: 90, Stats: map[string]int64{"gold": 0}}),
		repos.Inventory.Save(ctx, inventory),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}

	service := &Service{
		options:        options{accountID: "acct-raid-all", gameUpperHeader: gameUpperHeaderChannel13, gameUpperBodyCodec: gameUpperBodyCodecPlain},
		pvfItemCatalog: items,
		repositoryProvider: func() (dnfrepo.Group, bool) {
			return repos, true
		},
	}
	session := &gameSession{selectedCharacterID: 29, itemListMigrationsDone: true}

	// 1. Upgrade Savior's Glory Short Sword -> Savior's Triumph Short Sword
	if _, err := service.commitCurrentEquipmentRecipeCompound(ctx, session, currentEquipmentRecipeCompoundRequest{
		SourceSlot: 69, SourceItemID: -1, Count: 1,
	}); err != nil {
		t.Fatalf("savior triumph upgrade failed: %v", err)
	}
	// 2. Upgrade Anton Expedition Medal Amulet
	if _, err := service.commitCurrentEquipmentRecipeCompound(ctx, session, currentEquipmentRecipeCompoundRequest{
		SourceSlot: 70, SourceItemID: -1, Count: 1,
	}); err != nil {
		t.Fatalf("anton medal upgrade failed: %v", err)
	}

	after, _, err := repos.Inventory.Load(ctx, "29")
	if err != nil {
		t.Fatal(err)
	}
	if got := after.Slots["0:9"]; got.ItemID != 101000728 || len(got.RawEntry) != currentItemListEntryWireSize || got.RawEntry[0x0A] != 12 {
		t.Fatalf("upgraded weapon=%+v want item=101000728 reinforce=12", got)
	}
	if got := after.Slots["0:10"]; got.ItemID != 100300214 || len(got.RawEntry) != currentItemListEntryWireSize || got.RawEntry[0x0A] != 10 {
		t.Fatalf("upgraded medal=%+v want item=100300214 reinforce=10", got)
	}
	for _, consumed := range []string{"0:69", "0:70", "0:121", "0:122", "0:123", "0:124", "0:125", "0:126", "0:127"} {
		if stack, exists := after.Slots[consumed]; exists && stack.Count > 0 {
			t.Fatalf("slot %s should be consumed, got %+v", consumed, stack)
		}
	}
}

// TestRealPVFAllRaidUpgradeRecipes audits EVERY raid & 90A/90B upgrade drawing
// in the real Script.pvf (123 drawings total) end-to-end through both document
// admission and upgrade planning.
func TestRealPVFAllRaidUpgradeRecipes(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("real PVF required")
	}
	archive, err := platformpvf.LoadArchive(platformpvf.Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	recipes, err := newPVFEquipmentRecipeCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	items, err := newPVFDungeonDropCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}

	verifyOne := func(family string, id int64, wantInput, wantOutput int64, wantNeed []equipmentRecipeItemStack, wantKeepSockets bool) {
		t.Helper()
		entry, found, err := recipes.Recipe(id)
		if err != nil || !found {
			t.Fatalf("%s drawing %d found=%t err=%v", family, id, found, err)
		}
		if len(entry.Materials) == 0 || entry.Materials[0].ItemID != wantInput ||
			len(entry.Outputs) != 1 || entry.Outputs[0].ItemID != wantOutput {
			t.Fatalf("%s drawing %d input/output=%v/%v want=%d/%d", family, id, entry.Materials, entry.Outputs, wantInput, wantOutput)
		}
		if wantNeed != nil && !reflect.DeepEqual(entry.ExtraMaterials, wantNeed) {
			t.Fatalf("%s drawing %d need=%v want=%v", family, id, entry.ExtraMaterials, wantNeed)
		}
		if _, err := currentEquipmentRecipeUpgradeDocument(entry, archive); err != nil {
			t.Fatalf("%s drawing %d document rejected: %v", family, id, err)
		}
		inv := dnfrepo.InventoryRecord{Slots: map[string]dnfrepo.ItemStack{
			"0:9": {ItemID: entry.Materials[0].ItemID, Count: 1},
		}}
		plan, err := planCurrentEquipmentRecipeUpgrade(entry, items, &inv, 1)
		if err != nil {
			t.Fatalf("%s drawing %d plan rejected: %v", family, id, err)
		}
		if plan.KeepSockets != wantKeepSockets || plan.Output.ItemID != uint32(entry.Outputs[0].ItemID) {
			t.Fatalf("%s drawing %d plan=%+v wantKeepSockets=%t", family, id, plan, wantKeepSockets)
		}
	}

	// 1. Luke Raid: 37 Savior's Triumph weapon upgrade drawings
	for id, shape := range currentSaviorTriumphUpgradeShapes {
		verifyOne("savior_triumph", id, shape.input, shape.output,
			[]equipmentRecipeItemStack{{10158964, 25}}, shape.maintainSocket)
	}
	// 2. Anton Raid: 6 Expedition / Empyrean Medal accessory upgrade drawings
	for id, shape := range currentAntonMedalUpgradeShapes {
		verifyOne("anton_medal", id, shape.input, shape.output,
			[]equipmentRecipeItemStack{{10093971, 175}}, false)
	}
	// 3. Anton Raid: 9 Greedy / Infinite Devourer upgrade drawings
	for id, shape := range currentInfiniteDevourerUpgradeShapes {
		verifyOne("devourer", id, shape.input, shape.output,
			[]equipmentRecipeItemStack{{10093974, 30}}, false)
	}
	// 4. Luke Raid: 3 Heblon's Monarch upgrade drawings
	for _, tc := range []struct{ id, in, out int64 }{
		{10304471, 100344513, 100344527},
		{10304472, 100352817, 100352839},
		{10304473, 100390005, 100390011},
	} {
		verifyOne("heblon", tc.id, tc.in, tc.out,
			[]equipmentRecipeItemStack{{10159142, 950}}, true)
	}
	// 5. Fiend War Raid: 18 Cosmos accessory upgrade drawings
	for id, shape := range currentCosmosAccessoryUpgradeShapes {
		verifyOne("cosmos", id, shape.input, shape.output,
			[]equipmentRecipeItemStack{{490007850, 48}}, true)
	}
	// 6. Luke Raid: 25 Lv90B armor upgrade drawings (10159624..10159648)
	//    + 25 Lv90A armor upgrade drawings (10304545..10304569)
	for _, rng := range [][2]int64{{10159624, 10159648}, {10304545, 10304569}} {
		for id := rng[0]; id <= rng[1]; id++ {
			entry, found, err := recipes.Recipe(id)
			if err != nil || !found {
				t.Fatalf("armor drawing %d found=%t err=%v", id, found, err)
			}
			if _, err := currentEquipmentRecipeUpgradeDocument(entry, archive); err != nil {
				t.Fatalf("armor drawing %d document rejected: %v", id, err)
			}
			inv := dnfrepo.InventoryRecord{Slots: map[string]dnfrepo.ItemStack{
				"0:9": {ItemID: entry.Materials[0].ItemID, Count: 1},
			}}
			plan, err := planCurrentEquipmentRecipeUpgrade(entry, items, &inv, 1)
			if err != nil {
				t.Fatalf("armor drawing %d plan rejected: %v", id, err)
			}
			if !plan.KeepSockets || plan.Output.ItemID != uint32(entry.Outputs[0].ItemID) {
				t.Fatalf("armor drawing %d unexpected plan=%+v", id, plan)
			}
		}
	}
}
