package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"testing"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfinventory "longheng.io/server/internal/modules/dnf/inventory"
	dnfitemlock "longheng.io/server/internal/modules/dnf/itemlock"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func TestSortMainBagReemitsItemLockSnapshotOp251WithUpdatedSlot(t *testing.T) {
	ctx := context.Background()
	f := newRefreshCostFixture(t)
	f.warmUp(t)

	inv, found, err := f.group.Inventory.Load(ctx, "19")
	if err != nil || !found {
		t.Fatalf("load inventory: found=%t err=%v", found, err)
	}
	inv = dnfrepo.CloneInventory(inv)
	// 清空装备分页（9..64），仅在槽 14 放一件 PVF 已知装备 9001 并打上黄锁（未打蓝锁），
	// 整理主背包装备分页后它会从槽 14 移到槽 9，op13 之后必须补发 op251 且槽位更新为 9。
	for slot := 9; slot <= 64; slot++ {
		delete(inv.Slots, fmt.Sprintf("0:%d", slot))
	}
	inv.Slots["0:14"] = dnfrepo.ItemStack{
		ItemID: 9001,
		Count:  1,
		Extra: map[string]string{
			"item_kind":            "equipment",
			"equipment_lock_state": "1",
			"equipment_lock_slot":  "14",
		},
	}
	if err := f.group.Inventory.Save(ctx, inv); err != nil {
		t.Fatal(err)
	}

	f.buffer.write.Reset()
	handled, err := f.service.handleAlignedGameCommand(f.session, byte(dnfenum.GameCmdCommand), uint16(dnfenum.CmdPacketSortItem), []byte{0, 1})
	if err != nil || !handled {
		t.Fatalf("sort dispatch handled=%t err=%v", handled, err)
	}
	frames := splitSortLockFrames(t, f.buffer.write.Bytes())
	var op251Body []byte
	var sawOp13 bool
	for _, frame := range frames {
		if frame.Header.Classification == 0 && frame.Header.MsgID == uint16(dnfenum.CmdPacketLeaveParty) {
			sawOp13 = true
		}
		if frame.Header.Classification == 0 && frame.Header.MsgID == dnfitemlock.LockListMessageID {
			if !sawOp13 {
				t.Fatalf("op251 item lock snapshot must arrive AFTER op13 container rebuild")
			}
			op251Body = frame.Body
		}
	}
	if len(op251Body) < 6 {
		t.Fatalf("expected op251 item lock snapshot after sort op13, frames=%d op251=%x", len(frames), op251Body)
	}
	count := binary.LittleEndian.Uint16(op251Body[0:2])
	if count != 1 {
		t.Fatalf("op251 count=%d want 1 (body=%x)", count, op251Body)
	}
	listType := op251Body[2]
	slot := int16(binary.LittleEndian.Uint16(op251Body[3:5]))
	state := op251Body[5]
	if listType != 0 || slot != 9 || state != 1 {
		t.Fatalf("op251 entry=(list=%d slot=%d state=%d), want (0, 9, 1)", listType, slot, state)
	}
}

func TestSortLockedItemRejectedByAccountCargoOp19(t *testing.T) {
	ctx := context.Background()
	f := newRefreshCostFixture(t)
	f.service.pvfItemCatalog = currentCargoFixtureCatalog(t)
	account, found, err := f.group.Account.Load(ctx, "dnf:1")
	if err != nil || !found {
		t.Fatalf("load account: found=%t err=%v", found, err)
	}
	if account.Metadata == nil {
		account.Metadata = make(map[string]string)
	}
	account.Metadata["account_cargo_level"] = "8"
	if err := f.group.Account.Save(ctx, account); err != nil {
		t.Fatal(err)
	}
	stack := dnfrepo.ItemStack{ItemID: 417, Count: 1, Extra: map[string]string{dnfrepo.SortLockExtraKey: "1"}}
	if err := f.group.Inventory.Save(ctx, dnfrepo.InventoryRecord{CharacterID: "19", Slots: map[string]dnfrepo.ItemStack{"0:65": stack}}); err != nil {
		t.Fatal(err)
	}
	if err := f.group.AccountInventory.Save(ctx, dnfrepo.AccountInventoryRecord{AccountID: "dnf:1", Slots: map[string]dnfrepo.ItemStack{}}); err != nil {
		t.Fatal(err)
	}

	body := make([]byte, 28)
	binary.LittleEndian.PutUint16(body[1:3], 65)
	binary.LittleEndian.PutUint32(body[7:11], 1)
	body[11] = 12
	f.buffer.write.Reset()
	handled, err := f.service.handleAlignedGameCommand(f.session, byte(dnfenum.GameCmdCommand), uint16(dnfenum.CmdPacketMoveItemspace), body)
	if err != nil || !handled {
		t.Fatalf("op19 dispatch: handled=%t err=%v", handled, err)
	}
	frames := splitSortLockFrames(t, f.buffer.write.Bytes())
	if len(frames) != 1 || frames[0].Header.Classification != 1 || frames[0].Header.MsgID != 19 || !bytes.Equal(frames[0].Body, []byte{0, 17, 0, 12}) {
		t.Fatalf("expected op19 rejection for main bag to account cargo, got %+v", frames)
	}
	bag, found, err := f.group.Inventory.Load(ctx, "19")
	if err != nil || !found {
		t.Fatalf("load inventory: found=%t err=%v", found, err)
	}
	got := bag.Slots["0:65"]
	if got.ItemID != stack.ItemID || got.Count != stack.Count || got.Extra[dnfrepo.SortLockExtraKey] != "1" {
		t.Fatalf("original slot or sort lock changed: %+v", got)
	}
	cargo, found, err := f.group.AccountInventory.Load(ctx, "dnf:1")
	if err != nil || !found || len(cargo.Slots) != 0 {
		t.Fatalf("account cargo after rejection: found=%t err=%v slots=%+v", found, err, cargo.Slots)
	}
}

func TestDisjointRejectsSortLockedEquipment(t *testing.T) {
	catalog, err := newPVFDungeonDropCatalog(dungeonDropCatalogTestSource{
		"monster/monster.lst":     "",
		"stackable/stackable.lst": "",
		"equipment/equipment.lst": "1001 `equipment/test_coat.equ`\n",
		"equipment/test_coat.equ": "[name] `Test Coat`\n[rarity] 2\n[price] 1000\n[equipment type] `[coat]` 0\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	inv := &dnfrepo.InventoryRecord{
		CharacterID: "77",
		Slots: map[string]dnfrepo.ItemStack{
			"0:9": {
				ItemID: 1001,
				Count:  1,
				Extra: map[string]string{
					"item_kind":                 "equipment",
					dnfinventory.SortLockExtraKey: "1",
				},
			},
		},
	}
	resolve := func(def dungeonDropItemDefinition, doc *dnfpvf.Document) ([]currentDisjointReward, error) {
		return []currentDisjointReward{{ItemID: 3037, Count: 10}}, nil
	}
	if _, err := currentPlanDisjointItemSource(catalog, inv, dnfrepo.MainInventoryListType, 9, resolve); err == nil {
		t.Fatalf("expected sort-locked equipment to be rejected by disjoint planner")
	}
}

func TestCurrentItemListEntryExplicitUnsealClearsStaleRawSealByte(t *testing.T) {
	raw := make([]byte, currentItemListEntryWireSize)
	raw[0x0D] = 1 // 历史脏字节
	stack := dnfrepo.ItemStack{
		ItemID:   100390003,
		Count:    1,
		Bind:     true,
		RawEntry: raw,
		Extra: map[string]string{
			"item_kind":                   "equipment",
			"seal_removed_by_first_equip": "1",
			"trade_locked_by_first_equip": "1",
		},
	}
	entry := currentItemListEntryFromStack(dnfrepo.MainInventoryListType, 9, stack)
	if entry.data[0x0D] != 0 {
		t.Fatalf("explicitly unsealed equipment must clear stale raw 0x0D=1, got %d", entry.data[0x0D])
	}
}
