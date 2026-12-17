package inventory

import (
	"context"
	"encoding/binary"
	"testing"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestWriteCommonItemListEntryRespectsUnsealedFirstEquipAndSortLockByte(t *testing.T) {
	rawUnsealed := make([]byte, currentItemListEntrySize)
	rawUnsealed[0x0D] = 1
	rawUnsealed[SortLockRowOffset] = 0

	// 首次穿戴解封后：seal_flag 已删除，Bind=true，带 seal_removed_by_first_equip="1" 与蓝锁。
	unsealed := dnfrepo.ItemStack{
		ItemID:   100390003,
		Count:    1,
		Bind:     true,
		RawEntry: rawUnsealed,
		Extra: map[string]string{
			"item_kind":                   "equipment",
			"seal_removed_by_first_equip": "1",
			"trade_locked_by_first_equip": "1",
			SortLockExtraKey:              "1",
		},
	}
	updateBody := buildCommonItemListUpdateBody(listTypeMain, []commonItemListEntry{{slot: 10, stack: unsealed}})
	if len(updateBody) != 3+currentItemListEntrySize {
		t.Fatalf("update body len = %d want %d", len(updateBody), 3+currentItemListEntrySize)
	}
	row := updateBody[3:]
	if row[0x0D] != 0 {
		t.Fatalf("unsealed equipment projected byte 0x0D = %d, want 0 (must not re-seal on upgrade/amplify op14)", row[0x0D])
	}
	if row[SortLockRowOffset] != SortLockRowLocked {
		t.Fatalf("sort-locked equipment projected byte 0x60 = %d, want 1", row[SortLockRowOffset])
	}

	// 仍处于封装态且无蓝锁（但 RawEntry[0x60] 有历史脏值 1）。
	rawSealed := make([]byte, currentItemListEntrySize)
	rawSealed[SortLockRowOffset] = 1
	sealed := dnfrepo.ItemStack{
		ItemID:   100390004,
		Count:    1,
		Bind:     true,
		RawEntry: rawSealed,
		Extra: map[string]string{
			"item_kind": "equipment",
			"seal_flag": "1",
		},
	}
	sealedRow := buildCommonItemListUpdateBody(listTypeMain, []commonItemListEntry{{slot: 11, stack: sealed}})[3:]
	if sealedRow[0x0D] != 1 {
		t.Fatalf("sealed equipment projected byte 0x0D = %d, want 1", sealedRow[0x0D])
	}
	if sealedRow[SortLockRowOffset] != SortLockRowUnlocked {
		t.Fatalf("unlocked equipment projected byte 0x60 = %d, want 0 (stale raw byte must clear)", sealedRow[SortLockRowOffset])
	}
}

func TestSortUpdatesEquipmentLockSlotMetadataAndAccountCargoClearsSortLock(t *testing.T) {
	ctx := context.Background()
	repos := memory.NewMemoryGroup()
	if err := repos.Account.Save(ctx, dnfrepo.AccountRecord{
		AccountID: "acc1",
		Metadata:  map[string]string{"account_cargo_created": "true", "account_cargo_level": "16"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repos.AccountInventory.Save(ctx, dnfrepo.AccountInventoryRecord{
		AccountID: "acc1",
		Slots:     map[string]dnfrepo.ItemStack{},
	}); err != nil {
		t.Fatal(err)
	}
	rawWithSortLock := make([]byte, currentItemListEntrySize)
	rawWithSortLock[SortLockRowOffset] = 1
	if err := repos.Inventory.Save(ctx, dnfrepo.InventoryRecord{
		CharacterID: "77",
		Slots: map[string]dnfrepo.ItemStack{
			"0:12": {
				ItemID: 100200,
				Count:  1,
				Extra: map[string]string{
					"item_kind":            "equipment",
					"equipment_lock_state": "1",
					"equipment_lock_slot":  "12",
				},
			},
			"0:13": {
				ItemID:   100300,
				Count:    1,
				RawEntry: rawWithSortLock,
				Extra: map[string]string{
					"item_kind":      "equipment",
					SortLockExtraKey: "1",
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	owner, err := NewOwner(repos)
	if err != nil {
		t.Fatal(err)
	}
	sortRes, err := owner.Sort(ctx, Command{
		AccountID:           "acc1",
		SelectedCharacterID: 77,
		SourceListType:      listTypeMain,
		Category:            1,
	})
	if err != nil || !sortRes.Changed {
		t.Fatalf("sort result=%+v err=%v", sortRes, err)
	}
	inv, _, err := repos.Inventory.Load(ctx, "77")
	if err != nil {
		t.Fatal(err)
	}
	// 0:12 (未打蓝锁，带黄锁) 整理到 0:9；0:13 (带蓝锁) 留在 0:13。
	moved, ok := inv.Slots["0:9"]
	if !ok || moved.ItemID != 100200 {
		t.Fatalf("expected item 100200 sorted to 0:9, slots=%+v", inv.Slots)
	}
	if moved.Extra["equipment_lock_slot"] != "9" {
		t.Fatalf("equipment_lock_slot = %q, want 9", moved.Extra["equipment_lock_slot"])
	}
	if _, ok := inv.Slots["0:13"]; !ok || !IsSortLocked(inv.Slots["0:13"]) {
		t.Fatalf("expected sort-locked item 100300 to stay at 0:13, slots=%+v", inv.Slots)
	}

	// 将带蓝锁的 0:13 移入账号金库 12:0：必须清除 sort_lock 与 RawEntry[0x60]。
	moveCmd := NewMoveCommand(alignedcmd.Request{AccountID: "acc1", SelectedCharacterID: 77}, MoveItemspaceRequest{
		SourceListType:       listTypeMain,
		SourceSlotIndex:      13,
		DestinationListType:  listTypeAccountCargo,
		DestinationSlotIndex: 0,
		MoveCount:            1,
	})
	moveRes, err := owner.Move(ctx, moveCmd)
	if err != nil || !moveRes.Changed {
		t.Fatalf("account cargo move res=%+v err=%v", moveRes, err)
	}
	cargo, _, err := repos.AccountInventory.Load(ctx, "acc1")
	if err != nil {
		t.Fatal(err)
	}
	deposited, ok := cargo.Slots["12:0"]
	if !ok || deposited.ItemID != 100300 {
		t.Fatalf("expected deposited item at 12:0, cargo=%+v", cargo.Slots)
	}
	if IsSortLocked(deposited) {
		t.Fatalf("account cargo deposit leaked sort_lock Extra: %+v", deposited.Extra)
	}
	if len(deposited.RawEntry) > SortLockRowOffset && deposited.RawEntry[SortLockRowOffset] != 0 {
		t.Fatalf("account cargo deposit leaked RawEntry[0x60]=%d", deposited.RawEntry[SortLockRowOffset])
	}
	_ = binary.LittleEndian
}
