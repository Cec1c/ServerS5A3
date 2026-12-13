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

const terraLightsabreDrawingFixture = "" +
	"[name]\n`泰拉 : 复苏之风光剑  设计图`\n" +
	"[stackable type]\n`[recipe]` 1\n" +
	"[minimum level]\n90\n" +
	"[usable job]\n`[all]`\n[/usable job]\n" +
	"[string data]\n`[weaving]`\n[/string data]\n" +
	"[input item]\n101040491 1 10159144 800\n[/input item]\n" +
	"[output item]\n101040483 1\n[/output item]\n" +
	"[success rate]\n10000\n" +
	"[maintain ability]\n`normal`\n" +
	"[broadcast type]\n0\n" +
	"[need material]\n10158964 3\n[/need material]\n"

func terraLightsabreTestSource() devourerTestSource {
	return devourerTestSource{
		"monster/monster.lst": "",
		"equipment/equipment.lst": "101040491 `character/swordman/weapon/beamsword/101040491.equ`\n" +
			"101040483 `character/swordman/weapon/beamsword/101040483.equ`\n",
		"equipment/character/swordman/weapon/beamsword/101040491.equ": "[equipment type]\n`[weapon]`\n[grade]\n90\n[attach type]\n`[trade]`\n[durability]\n35\n",
		"equipment/character/swordman/weapon/beamsword/101040483.equ": "[equipment type]\n`[weapon]`\n[grade]\n90\n[attach type]\n`[trade]`\n[durability]\n35\n",
		"stackable/stackable.lst": "10159266 `10159001/10159266.stk`\n" +
			"10159144 `10159001/10159144.stk`\n" +
			"10158964 `10158001/10158964.stk`\n" +
			"99990001 `10159001/unlisted.stk`\n",
		"stackable/10159001/10159266.stk": terraLightsabreDrawingFixture,
		"stackable/10159001/unlisted.stk": terraLightsabreDrawingFixture,
		"stackable/10159001/10159144.stk": "[stackable type]\n`[material]`\n[stack limit]\n10000\n",
		"stackable/10158001/10158964.stk": "[stackable type]\n`[material]`\n[stack limit]\n10000\n",
	}
}

func TestTerraReconstructionLightsabreDrawingCommitsAndPreservesReinforce(t *testing.T) {
	source := terraLightsabreTestSource()
	items, err := newPVFDungeonDropCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	recipes, err := newPVFEquipmentRecipeCatalog(source)
	if err != nil {
		t.Fatal(err)
	}

	// Non-whitelisted drawing carrying [need material] + [success rate] must stay rejected.
	unlisted, found, err := recipes.Recipe(99990001)
	if err != nil || !found {
		t.Fatalf("unlisted found=%t err=%v", found, err)
	}
	if _, err := currentEquipmentRecipeUpgradeDocument(unlisted, source); !errors.Is(err, errCurrentEquipmentRecipeCompoundUnsupported) {
		t.Fatalf("unlisted drawing err=%v, want unsupported", err)
	}

	// Whitelisted lightsabre drawing commits atomically without charging shop price 10158964.
	repos := dnfrepomemory.NewMemoryGroup()
	ctx := context.Background()
	if err := repos.Character.Save(ctx, dnfrepo.CharacterRecord{CharacterID: "19", AccountID: "account-1", Level: 90, Name: "blade", Stats: map[string]int64{"gold": 0}}); err != nil {
		t.Fatal(err)
	}
	rawWeapon := make([]byte, currentItemListEntryWireSize)
	binary.LittleEndian.PutUint16(rawWeapon[0:2], 9)
	binary.LittleEndian.PutUint32(rawWeapon[2:6], 101040491)
	binary.LittleEndian.PutUint32(rawWeapon[6:10], 777)
	rawWeapon[0x0A] = 12 // +12 reinforce
	if err := repos.Inventory.Save(ctx, dnfrepo.InventoryRecord{
		CharacterID: "19",
		Slots: map[string]dnfrepo.ItemStack{
			"0:9":   {ItemID: 101040491, Count: 1, RawEntry: rawWeapon, Extra: map[string]string{"item_kind": "equipment", "ext_data0": "12", "enchant_card_id": "10001234", "value_a": "10001234"}},
			"0:69":  {ItemID: 10159266, Count: 2},
			"0:121": {ItemID: 10159144, Count: 1000},
			"0:122": {ItemID: 10158964, Count: 10}, // shop price material must NOT be consumed
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repos.AccountInventory.Save(ctx, dnfrepo.AccountInventoryRecord{AccountID: "account-1", Slots: map[string]dnfrepo.ItemStack{}}); err != nil {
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
	res, err := service.commitCurrentEquipmentRecipeCompound(ctx, session, currentEquipmentRecipeCompoundRequest{SourceSlot: 69, SourceItemID: -1, Count: 1})
	if err != nil {
		t.Fatalf("commit Terra Reconstruction lightsabre failed: %v", err)
	}
	if res.Outputs != 1 || res.RecipeItemID != 10159266 {
		t.Fatalf("unexpected result=%+v", res)
	}
	after, _, err := repos.Inventory.Load(ctx, "19")
	if err != nil {
		t.Fatal(err)
	}
	upgraded := after.Slots["0:9"]
	if upgraded.ItemID != 101040483 || upgraded.Count != 1 {
		t.Fatalf("upgraded slot=%+v want item=101040483", upgraded)
	}
	if upgraded.RawEntry[0x0A] != 12 || upgraded.Extra["enchant_card_id"] != "10001234" {
		t.Fatalf("upgraded lost reinforce/enchant: ext=%d extra=%+v", upgraded.RawEntry[0x0A], upgraded.Extra)
	}
	if after.Slots["0:69"].Count != 1 {
		t.Fatalf("drawing remaining=%d want 1", after.Slots["0:69"].Count)
	}
	if after.Slots["0:121"].Count != 200 {
		t.Fatalf("purification stone remaining=%d want 200", after.Slots["0:121"].Count)
	}
	if after.Slots["0:122"].Count != 10 {
		t.Fatalf("refined terranium (shop price) changed to %d, want untouched 10", after.Slots["0:122"].Count)
	}
}

func TestRealPVFEquipmentRecipeTerraReconstructionAll37Drawings(t *testing.T) {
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
	if len(currentTerraReconstructionUpgradeShapes) != 37 {
		t.Fatalf("expected 37 Terra Reconstruction shapes, got %d", len(currentTerraReconstructionUpgradeShapes))
	}
	for id, shape := range currentTerraReconstructionUpgradeShapes {
		entry, found, err := recipes.Recipe(id)
		if err != nil || !found {
			t.Fatalf("drawing %d found=%t err=%v", id, found, err)
		}
		if len(entry.Materials) != 2 || entry.Materials[0].ItemID != shape.input || entry.Materials[0].Count != 1 ||
			entry.Materials[1].ItemID != 10159144 || entry.Materials[1].Count != 800 ||
			len(entry.Outputs) != 1 || entry.Outputs[0].ItemID != shape.output || entry.Outputs[0].Count != 1 {
			t.Fatalf("drawing %d payload mismatch: materials=%v outputs=%v", id, entry.Materials, entry.Outputs)
		}
		if !reflect.DeepEqual(entry.ExtraMaterials, []equipmentRecipeItemStack{{10158964, 3}}) {
			t.Fatalf("drawing %d shop price=%v", id, entry.ExtraMaterials)
		}
		if _, err := currentEquipmentRecipeUpgradeDocument(entry, archive); err != nil {
			t.Fatalf("drawing %d rejected: %v", id, err)
		}
		if _, err := items.ResolveItem(uint32(shape.input)); err != nil {
			t.Fatalf("drawing %d input %d unresolved: %v", id, shape.input, err)
		}
		if _, err := items.ResolveItem(uint32(shape.output)); err != nil {
			t.Fatalf("drawing %d output %d unresolved: %v", id, shape.output, err)
		}
	}
}
