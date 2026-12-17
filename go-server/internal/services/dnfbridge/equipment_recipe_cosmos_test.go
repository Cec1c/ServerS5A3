package dnfbridge

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"reflect"
	"testing"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

const cosmosAccessoryUpgradeDrawing = "" +
	"[name]\n" +
	"`(启明星的指引) 北境星云 制作图`\n" +
	"[grade]\n" +
	"84\n" +
	"[rarity]\n" +
	"4\n" +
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
	"490007850 48\n" +
	"[/need material]\n" +
	"[input item]\n" +
	"100312425 1 10000224 3 3262 500 10158124 14 10158964 20\n" +
	"[/input item]\n" +
	"[output item]\n" +
	"400310071 1\n" +
	"[/output item]\n" +
	"[maintain ability]\n" +
	"`normal`\n" +
	"[minimum itemmaking level]\n" +
	"`wrist` 8\n" +
	"[maintain socket stat]\n"

type cosmosAccessoryTestSource map[string]string

func (s cosmosAccessoryTestSource) ReadText(relativePath string) (string, error) {
	value, found := s[relativePath]
	if !found {
		return "", errors.New("cosmos accessory test path not found: " + relativePath)
	}
	return value, nil
}

func cosmosAccessoryRecipeTestSource() cosmosAccessoryTestSource {
	return cosmosAccessoryTestSource{
		"monster/monster.lst": "",
		"equipment/equipment.lst": "100312425 `character/common/wrist/100312425.equ`\n" +
			"400310071 `character/common/wrist/400310071.equ`\n",
		"equipment/character/common/wrist/100312425.equ": "[equipment type]\n`[wrist]`\n[grade]\n91\n[attach type]\n`[trade]`\n[durability]\n40\n",
		"equipment/character/common/wrist/400310071.equ": "[equipment type]\n`[wrist]`\n[grade]\n91\n[attach type]\n`[trade]`\n[durability]\n40\n",
		"stackable/stackable.lst": "490007866 `490007001/chn_490007866.stk`\n" +
			"490007850 `490007001/dark_matter.stk`\n" +
			"10000224 `indexnamed/furnace.stk`\n" +
			"3262 `material/cube.stk`\n" +
			"10158124 `10158001/10158124.stk`\n" +
			"10158964 `10158001/10158964.stk`\n",
		"stackable/490007001/chn_490007866.stk": cosmosAccessoryUpgradeDrawing,
		"stackable/490007001/dark_matter.stk":   "[stackable type]\n`[material]`\n[stack limit]\n999\n",
		"stackable/indexnamed/furnace.stk":      "[stackable type]\n`[material]`\n[stack limit]\n999\n",
		"stackable/material/cube.stk":           "[stackable type]\n`[material]`\n[stack limit]\n999\n",
		"stackable/10158001/10158124.stk":       "[stackable type]\n`[material]`\n[stack limit]\n999\n",
		"stackable/10158001/10158964.stk":       "[stackable type]\n`[material]`\n[stack limit]\n999\n",
	}
}

func TestCosmosAccessoryUpgradeTreatsNeedMaterialAsPurchasePrice(t *testing.T) {
	source := cosmosAccessoryRecipeTestSource()
	recipes, err := newPVFEquipmentRecipeCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	entry, found, err := recipes.Recipe(490007866)
	if err != nil || !found {
		t.Fatalf("drawing found=%t err=%v", found, err)
	}
	document, err := currentEquipmentRecipeUpgradeDocument(entry, recipes.source)
	if err != nil {
		t.Fatalf("owned cosmos accessory drawing rejected: %v", err)
	}
	if _, found, err := currentEquipmentRecipeCompoundQualificationTokens(document, "need material"); err != nil || found {
		t.Fatalf("purchase price leaked into crafting document found=%t err=%v", found, err)
	}
	want := []equipmentRecipeItemStack{
		{100312425, 1},
		{10000224, 3},
		{3262, 500},
		{10158124, 14},
		{10158964, 20},
	}
	if !reflect.DeepEqual(entry.Materials, want) {
		t.Fatalf("crafting materials=%v want=%v", entry.Materials, want)
	}
}

func TestCosmosAccessoryUpgradeGenericNeedMaterialGateRemainsClosed(t *testing.T) {
	source := cosmosAccessoryRecipeTestSource()
	source["stackable/stackable.lst"] += "490007899 `490007001/chn_490007866.stk`\n"
	recipes, err := newPVFEquipmentRecipeCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	entry, found, err := recipes.Recipe(490007899)
	if err != nil || !found {
		t.Fatalf("unknown drawing found=%t err=%v", found, err)
	}
	if _, err := currentEquipmentRecipeUpgradeDocument(entry, recipes.source); err == nil {
		t.Fatal("same shape under an unproven item ID was admitted")
	}
}

func TestCosmosAccessoryUpgradeCommitsAndPreservesAbilityAndSockets(t *testing.T) {
	ctx := context.Background()
	repos := dnfrepomemory.NewMemoryGroup()
	source := cosmosAccessoryRecipeTestSource()

	raw := make([]byte, currentItemListEntryWireSize)
	binary.LittleEndian.PutUint16(raw[0:2], 9)
	binary.LittleEndian.PutUint32(raw[2:6], 100312425)
	binary.LittleEndian.PutUint32(raw[6:10], 54321)
	raw[0x0A] = 12 // 强化/增幅等级 +12
	binary.LittleEndian.PutUint16(raw[0x0B:0x0D], 40)
	raw[currentEquipmentVectorOffset] = 2
	binary.LittleEndian.PutUint32(raw[currentEquipmentVectorOffset+1:], 111)
	binary.LittleEndian.PutUint32(raw[currentEquipmentVectorOffset+5:], 222)

	inventory := dnfrepo.InventoryRecord{CharacterID: "19", Slots: map[string]dnfrepo.ItemStack{
		"0:9":   {ItemID: 100312425, Count: 1, RawEntry: raw, Extra: map[string]string{"item_kind": "equipment", "pvf_path": "equipment/character/common/wrist/100312425.equ"}},
		"0:69":  {ItemID: 490007866, Count: 2},
		"0:121": {ItemID: 10000224, Count: 5},
		"0:122": {ItemID: 10158964, Count: 30},
		"0:123": {ItemID: 490007850, Count: 48}, // 购买价暗物质不得被二次扣除
	}}
	goldCubeSlot, ok := dnfrepo.AccountWarehouseSlotForItem(3262)
	if !ok {
		t.Fatal("missing account warehouse slot for 3262")
	}
	epicSoulSlot, ok := dnfrepo.AccountWarehouseSlotForItem(10158124)
	if !ok {
		t.Fatal("missing account warehouse slot for 10158124")
	}
	for _, err := range []error{
		repos.Character.Save(ctx, dnfrepo.CharacterRecord{CharacterID: "19", AccountID: "account-1", Level: 90, Stats: map[string]int64{"gold": 0}}),
		repos.Inventory.Save(ctx, inventory),
		repos.AccountInventory.Save(ctx, dnfrepo.AccountInventoryRecord{AccountID: "account-1", Slots: map[string]dnfrepo.ItemStack{
			dnfrepo.AccountSharedInventorySlotKey(goldCubeSlot): {ItemID: 3262, Count: 1000},
			dnfrepo.AccountSharedInventorySlotKey(epicSoulSlot): {ItemID: 10158124, Count: 20},
		}}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}

	items, err := newPVFDungeonDropCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{
		options:        options{accountID: "account-1", gameUpperHeader: gameUpperHeaderChannel13, gameUpperBodyCodec: gameUpperBodyCodecPlain},
		pvfItemCatalog: items,
		repositoryProvider: func() (dnfrepo.Group, bool) {
			return repos, true
		},
	}
	session := &gameSession{selectedCharacterID: 19, itemListMigrationsDone: true}
	result, err := service.commitCurrentEquipmentRecipeCompound(ctx, session, currentEquipmentRecipeCompoundRequest{
		SourceSlot:   69,
		SourceItemID: -1,
		Count:        1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outputs != 1 {
		t.Fatalf("result=%+v", result)
	}

	after, _, err := repos.Inventory.Load(ctx, "19")
	if err != nil {
		t.Fatal(err)
	}
	upgraded := after.Slots["0:9"]
	if upgraded.ItemID != 400310071 || upgraded.Count != 1 {
		t.Fatalf("upgraded slot 0:9 = %+v", upgraded)
	}
	if len(upgraded.RawEntry) != currentItemListEntryWireSize || upgraded.RawEntry[0x0A] != 12 {
		t.Fatalf("reinforce/amplify not preserved: len=%d lvl=%d", len(upgraded.RawEntry), upgraded.RawEntry[0x0A])
	}
	if upgraded.RawEntry[currentEquipmentVectorOffset] != 2 ||
		binary.LittleEndian.Uint32(upgraded.RawEntry[currentEquipmentVectorOffset+1:]) != 111 ||
		binary.LittleEndian.Uint32(upgraded.RawEntry[currentEquipmentVectorOffset+5:]) != 222 {
		t.Fatalf("sockets not preserved: %x", upgraded.RawEntry[currentEquipmentVectorOffset:currentEquipmentVectorOffset+9])
	}
	for slot, want := range map[string]int64{"0:69": 1, "0:121": 2, "0:122": 10, "0:123": 48} {
		if after.Slots[slot].Count != want {
			t.Errorf("slot %s count=%d want=%d", slot, after.Slots[slot].Count, want)
		}
	}
	account, _, err := repos.AccountInventory.Load(ctx, "account-1")
	if err != nil {
		t.Fatal(err)
	}
	if got := account.Slots[dnfrepo.AccountSharedInventorySlotKey(goldCubeSlot)].Count; got != 500 {
		t.Errorf("gold cube balance=%d want=500", got)
	}
	if got := account.Slots[dnfrepo.AccountSharedInventorySlotKey(epicSoulSlot)].Count; got != 6 {
		t.Errorf("epic soul balance=%d want=6", got)
	}
}

func TestRealPVFEquipmentRecipeCosmosAccessoryUpgrades(t *testing.T) {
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
	for id, shape := range currentCosmosAccessoryUpgradeShapes {
		entry, found, err := recipes.Recipe(id)
		if err != nil || !found {
			t.Fatalf("drawing %d found=%t err=%v", id, found, err)
		}
		if len(entry.Materials) != 5 || entry.Materials[0].ItemID != shape.input ||
			len(entry.Outputs) != 1 || entry.Outputs[0].ItemID != shape.output {
			t.Fatalf("drawing %d input/output=%v/%v", id, entry.Materials, entry.Outputs)
		}
		if !reflect.DeepEqual(entry.ExtraMaterials, []equipmentRecipeItemStack{{490007850, 48}}) {
			t.Fatalf("drawing %d purchase price=%v", id, entry.ExtraMaterials)
		}
		if _, err := currentEquipmentRecipeUpgradeDocument(entry, archive); err != nil {
			t.Fatalf("drawing %d rejected: %v entry=%+v", id, err, entry)
		}
		inv := dnfrepo.InventoryRecord{Slots: map[string]dnfrepo.ItemStack{
			"0:9": {ItemID: shape.input, Count: 1},
		}}
		plan, err := planCurrentEquipmentRecipeUpgrade(entry, items, &inv, 1)
		if err != nil {
			t.Fatalf("drawing %d plan rejected: %v", id, err)
		}
		if !plan.KeepSockets || plan.Output.ItemID != uint32(shape.output) {
			t.Fatalf("drawing %d unexpected plan=%+v", id, plan)
		}
	}
}
