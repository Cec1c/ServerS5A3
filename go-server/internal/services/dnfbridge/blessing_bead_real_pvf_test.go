package dnfbridge

import (
	"context"
	"encoding/binary"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/inventory"
)

func TestRealPVFBlessingBeadPools(t *testing.T) {
	f := newRealCeraPackageFixture(t, 10003737, 2, 84)
	for _, batch := range []struct{ first, last, title int64 }{
		{10002068, 10002078, 2747574},
		{2683050, 2683060, 2747574},
		{10003733, 10003744, 100330945},
		{10005435, 10005447, 400330047},
	} {
		for id := batch.first; id <= batch.last; id++ {
			def, err := f.catalog.ResolveItem(uint32(id))
			if err != nil {
				t.Fatal(err)
			}
			doc, err := parseDungeonCardPVFDocument(f.catalog.source, def.PVFPath)
			if err != nil {
				t.Fatal(err)
			}
			cards := doc.Ints("monster card id")
			if len(cards) < 2 {
				t.Fatalf("bead %d has no pool", id)
			}
			// Exercise every position, including repeats, without relying on chance.
			for index, want := range cards {
				got, err := resolveCurrentEnchantBeadWithPicker(f.catalog, f.catalog.source, id, batch.title, func(n int) (int, error) {
					if n != len(cards) {
						t.Fatalf("bead %d pool size %d, want %d", id, n, len(cards))
					}
					return index, nil
				})
				if err != nil || got.CardItemID != want || !slices.Equal(got.TargetWhitelist, []int64{batch.title}) ||
					got.TargetEquipmentType != "[title name]" || !slices.Contains(got.AllowedEquipmentTypes, "[title name]") {
					t.Fatalf("bead %d position %d expected card %d on title %d, got %+v err=%v", id, index, want, batch.title, got, err)
				}
			}
		}
	}
}

func TestRealPVFBlessingBeadOverwriteAndReplay(t *testing.T) {
	f := newRealCeraPackageFixture(t, 10003737, 2, 84)
	ctx := context.Background()
	inv := f.inventory(t)
	for slot, id := range map[int16]uint32{10: 100330945, 11: 400330047} {
		title, err := f.catalog.ResolveItem(id)
		if err != nil {
			t.Fatal(err)
		}
		stack, err := buildCurrentDungeonPickupStack(slot, title, 1)
		if err != nil {
			t.Fatal(err)
		}
		inv.Slots["0:"+strconv.Itoa(int(slot))] = stack
	}
	if err := f.repositories.Inventory.Save(ctx, inv); err != nil {
		t.Fatal(err)
	}
	owner, err := inventory.NewOwner(f.repositories)
	if err != nil {
		t.Fatal(err)
	}
	apply := func(slot int16, index int) bool {
		t.Helper()
		cmd := inventory.NewEnchantCommand(alignedcmd.Request{AccountID: "account-1", SelectedCharacterID: 19},
			inventory.EnchantByBeadRequest{BeadSlotIndex: 84, TargetSlotIndex: slot})
		result, err := owner.Enchant(ctx, cmd, func(bead, target int64) (alignedcmd.EnchantBeadResolution, error) {
			return resolveCurrentEnchantBeadWithPicker(f.catalog, f.catalog.source, bead, target, func(n int) (int, error) { return index, nil })
		})
		if err != nil {
			t.Fatal(err)
		}
		return result.Success
	}
	before := f.inventory(t)
	if apply(11, 1) || !reflect.DeepEqual(before, f.inventory(t)) {
		t.Fatal("wrong year mutated inventory")
	}
	// Priest 105 +1 and +2 are separate cards. Both use upgrade stage zero.
	for i, card := range []uint32{10013695, 10013247} {
		if !apply(10, i) {
			t.Fatalf("failed at index %d", i)
		}
		saved := f.inventory(t)
		title := saved.Slots["0:10"]
		row := currentItemListEntryFromStack(0, 10, title)
		if saved.Slots["0:84"].Count != int64(1-i) || title.Extra["enchant_card_id"] != strconv.Itoa(int(card)) ||
			binary.LittleEndian.Uint32(row.data[0x0e:0x12]) != card || row.data[0x12] != 0 {
			t.Fatalf("expected card %d at stage zero and %d remaining", card, 1-i)
		}
	}
	after := f.inventory(t)
	if apply(10, 0) || !reflect.DeepEqual(after, f.inventory(t)) {
		t.Fatal("exhausted bead changed title")
	}
}
