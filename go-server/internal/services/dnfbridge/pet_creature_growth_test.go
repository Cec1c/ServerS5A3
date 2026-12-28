package dnfbridge

import (
	"encoding/binary"
	"testing"

	"longheng.io/server/internal/modules/dnf/creaturestate"
	dnfpet "longheng.io/server/internal/modules/dnf/pet"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

// 完整的 op515 action106 链路测试：wire 解析 -> PVF 校验 -> 事务换型号+扣矿石 -> ACK/物品回包。
// 用 stub PVF 构造与真 PVF 一致的机械型号链和矿石定义，不依赖实机。
func TestCurrentCreatureGrowthUpgradeModel(t *testing.T) {
	const (
		charID      = uint16(19)
		oreItem     = int64(2683441)
		petStage4   = int64(100330625)
		petCPhysical = int64(100330626)
	)
	// PVF：机械型号链（孵化段 + physical C 型）+ 矿石 [creature growth] mode0。
	source := bridgePetCatalogFixture()
	source["equipment/equipment.lst"] =
		"100330534\t`creature/chn_mechanic/chn_mechanic_1_0_0_100330534.equ`\n" +
		"100330623\t`creature/chn_mechanic/chn_mechanic_2_0_0_100330623.equ`\n" +
		"100330624\t`creature/chn_mechanic/chn_mechanic_3_0_0_100330624.equ`\n" +
		"100330625\t`creature/chn_mechanic/chn_mechanic_4_0_0_100330625.equ`\n" +
		"100330626\t`creature/chn_mechanic/chn_mechanic_5_physical_1_100330626.equ`\n"
	source["equipment/creature/chn_mechanic/chn_mechanic_5_physical_1_100330626.equ"] =
		"[name] `迷你战争领主`\n[equipment type] `[creature]`\n"
	source["stackable/stackable.lst"] = "2683441 `cash/growth/ore.stk`\n"
	source["stackable/cash/growth/ore.stk"] = "[action type]\n\t`[creature growth]`\t0\t1\t1\t2\t3\n"

	petCatalog, err := dnfpet.NewPVFCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	itemCatalog := &pvfDungeonDropCatalog{
		source: source,
		itemCache: map[uint32]dungeonDropItemDefinition{
			uint32(oreItem): {ItemID: uint32(oreItem), Kind: dungeonDropItemStackable, PVFPath: "stackable/cash/growth/ore.stk"},
		},
	}

	r := memory.NewMemoryGroup()
	ctx := t.Context()
	for _, e := range []error{
		r.Character.Save(ctx, repo.CharacterRecord{CharacterID: "19", AccountID: "dnf:1"}),
		r.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: "19", Slots: map[string]repo.ItemStack{
			"0:80": {ItemID: oreItem, Count: 100},
			"7:6": {ItemID: petStage4, Count: 1, Extra: map[string]string{
				"creature_serial_or_handle": "7", "creature_key": "7",
				"item_kind": "equipment", "equipment_type": "[creature]",
				"pvf_path": "equipment/creature/chn_mechanic/chn_mechanic_4_0_0_100330625.equ",
			}},
		}}),
		// 宠物记录（dnf_pet_entries）必须与背包同步，否则 ReconcileInventory 会拒绝全部宠物操作。
		r.Pet.Save(ctx, repo.PetRecord{CharacterID: "19", Entries: map[string]repo.PetEntry{
			"7": {PetKey: "7", CreatureKey: 7, ItemID: petStage4, SourceListType: 7, SourceSlotIndex: 6},
		}}),
	} {
		if e != nil {
			t.Fatal(e)
		}
	}

	conn := &bufferConn{}
	p := &gameSession{conn: conn, connID: "creature-growth", selectedCharacterID: charID, characterGeneration: 1}
	s := &Service{
		options: options{accountID: "dnf:1", currentClientVersion: "official-24.9", gameUpperHeader: gameUpperHeaderServer16, gameUpperBodyCodec: gameUpperBodyCodecPlain},
		pvfItemCatalog: itemCatalog,
		petCatalog:     petCatalog,
		gameSessions:   map[uint16]*gameSession{charID: p},
		repositoryProvider: func() (repo.Group, bool) { return r, true },
	}

	// body: source slot=80, list=0, instance=0, action=106, petSlot=6, branch=1
	body := make([]byte, 19)
	binary.LittleEndian.PutUint16(body[0:2], 80)
	body[2] = 0
	binary.LittleEndian.PutUint32(body[7:11], creatureGrowthActionIndex)
	binary.LittleEndian.PutUint32(body[11:15], 6)
	binary.LittleEndian.PutUint32(body[15:19], 1)

	handled, err := s.handleCurrentCreatureGrowth(p, body)
	if err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}

	bag, found, err := r.Inventory.Load(ctx, "19")
	if err != nil || !found {
		t.Fatalf("load inventory: found=%v err=%v", found, err)
	}
	if got := bag.Slots["0:80"].Count; got != 50 {
		t.Fatalf("ore remaining=%d want 50", got)
	}
	if got := bag.Slots["7:6"].ItemID; got != petCPhysical {
		t.Fatalf("pet item=%d want %d", got, petCPhysical)
	}
	if got := bag.Slots["7:6"].Extra["pvf_path"]; got != "equipment/creature/chn_mechanic/chn_mechanic_5_physical_1_100330626.equ" {
		t.Fatalf("pet pvf_path=%q", got)
	}
	petRecord, petFound, err := r.Pet.Load(ctx, "19")
	if err != nil || !petFound {
		t.Fatalf("load pet record: found=%v err=%v", petFound, err)
	}
	if got := petRecord.Entries["7"].ItemID; got != petCPhysical {
		t.Fatalf("pet entry item=%d want %d (pet_entries must sync with inventory)", got, petCPhysical)
	}
	// 修复后应能通过 creaturestate 的一致性校验（之前这里就是失败点）。
	if _, err := creaturestate.ReconcileInventory(ctx, "19", r.Inventory, r.Equipment, r.Pet); err != nil {
		t.Fatalf("reconcile after growth: %v", err)
	}
	if conn.write.Len() == 0 {
		t.Fatal("no ACK/item refresh packets sent")
	}
	// 成功必须有 op12 系统文字提示（聊天区可见）。
	if count := countCreatureGrowthNoticePackets(t, conn.write.Bytes()); count == 0 {
		t.Fatal("no op12 system notice on success")
	}
}

// 矿石不足：事务回滚、不换成，且发带中文原因的 op12 系统提示。
func TestCurrentCreatureGrowthInsufficientNotice(t *testing.T) {
	const charID = uint16(19)
	source := bridgePetCatalogFixture()
	source["equipment/equipment.lst"] =
		"100330625\t`creature/chn_mechanic/chn_mechanic_4_0_0_100330625.equ`\n" +
		"100330626\t`creature/chn_mechanic/chn_mechanic_5_physical_1_100330626.equ`\n"
	source["stackable/stackable.lst"] = "2683441 `cash/growth/ore.stk`\n"
	source["stackable/cash/growth/ore.stk"] = "[action type]\n\t`[creature growth]`\t0\t1\t1\t2\t3\n"
	petCatalog, err := dnfpet.NewPVFCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	itemCatalog := &pvfDungeonDropCatalog{source: source, itemCache: map[uint32]dungeonDropItemDefinition{
		2683441: {ItemID: 2683441, Kind: dungeonDropItemStackable, PVFPath: "stackable/cash/growth/ore.stk"},
	}}
	r := memory.NewMemoryGroup()
	ctx := t.Context()
	for _, e := range []error{
		r.Character.Save(ctx, repo.CharacterRecord{CharacterID: "19", AccountID: "dnf:1"}),
		r.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: "19", Slots: map[string]repo.ItemStack{
			"0:80": {ItemID: 2683441, Count: 3}, // 远低于所需 50
			"7:6":  {ItemID: 100330625, Count: 1},
		}}),
	} {
		if e != nil {
			t.Fatal(e)
		}
	}
	conn := &bufferConn{}
	p := &gameSession{conn: conn, connID: "creature-growth-fail", selectedCharacterID: charID, characterGeneration: 1}
	s := &Service{
		options: options{accountID: "dnf:1", currentClientVersion: "official-24.9", gameUpperHeader: gameUpperHeaderServer16, gameUpperBodyCodec: gameUpperBodyCodecPlain},
		pvfItemCatalog: itemCatalog, petCatalog: petCatalog,
		gameSessions:       map[uint16]*gameSession{charID: p},
		repositoryProvider: func() (repo.Group, bool) { return r, true },
	}
	body := make([]byte, 19)
	binary.LittleEndian.PutUint16(body[0:2], 80)
	binary.LittleEndian.PutUint32(body[7:11], creatureGrowthActionIndex)
	binary.LittleEndian.PutUint32(body[11:15], 6)
	binary.LittleEndian.PutUint32(body[15:19], 1)
	handled, err := s.handleCurrentCreatureGrowth(p, body)
	if err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	bag, _, _ := r.Inventory.Load(ctx, "19")
	if got := bag.Slots["7:6"].ItemID; got != 100330625 {
		t.Fatalf("pet must not change on insufficient material, got %d", got)
	}
	if count := countCreatureGrowthNoticePackets(t, conn.write.Bytes()); count == 0 {
		t.Fatal("no op12 system notice on failure")
	}
}

func countCreatureGrowthNoticePackets(t *testing.T, wire []byte) int {
	t.Helper()
	count := 0
	for _, frame := range splitAllCurrentGameServerUpperPackets(t, wire) {
		if frame.Header.MsgID == currentAreaChatNotifyOpcode {
			count++
		}
	}
	return count
}

func TestCurrentCreatureGrowthIgnoresOtherAction(t *testing.T) {
	s := &Service{}
	p := &gameSession{}
	body := make([]byte, 19)
	binary.LittleEndian.PutUint32(body[7:11], 190) // 黄金成长胶囊
	handled, err := s.handleCurrentCreatureGrowth(p, body)
	if handled || err != nil {
		t.Fatalf("other action must pass through: handled=%v err=%v", handled, err)
	}
}
