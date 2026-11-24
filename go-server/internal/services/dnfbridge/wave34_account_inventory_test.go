package dnfbridge

import (
	"context"
	"longheng.io/server/internal/modules/dnf/inventory"
	r "longheng.io/server/internal/modules/dnf/repository"
	"reflect"
	"testing"
)

type wave34AccountInventorySpy struct {
	r.AccountInventoryRepository
	keys      []string
	fullLoads int
}

func (s *wave34AccountInventorySpy) Load(ctx context.Context, id string) (r.AccountInventoryRecord, bool, error) {
	s.fullLoads++
	return s.AccountInventoryRepository.Load(ctx, id)
}
func (s *wave34AccountInventorySpy) LoadAccountInventorySlotKeys(ctx context.Context, id string, keys []string) (r.AccountInventorySlotKeys, bool, error) {
	s.keys = append([]string(nil), keys...)
	return r.LoadAccountInventorySlotKeys(ctx, s.AccountInventoryRepository, id, keys)
}
func TestWave34AccountInventoryAuctionAndTradeNarrowReads(t *testing.T) {
	f := newOnlineCrystalTradeFixture(t, nil)
	spy := &wave34AccountInventorySpy{AccountInventoryRepository: f.repositories.AccountInventory}
	f.repositories.AccountInventory = spy
	key := r.AccountSharedInventorySlotKey(onlineCrystalTradeSlot)
	slots, err := f.service.currentAuctionSourceSlots(context.Background(), f.repositories, f.offerer, currentAuctionRegisterRequest{AccountOwned: true, ListType: 0, Slot: onlineCrystalTradeSlot})
	if err != nil || len(slots) != 1 || slots[key].ItemID != onlineCrystalTradeItemID || spy.fullLoads != 0 || !reflect.DeepEqual(spy.keys, []string{key}) {
		t.Fatal(slots, err, spy)
	}
	spy.keys = nil
	stack, found, err := f.service.loadOnlineItemTradeOfferStack(context.Background(), f.repositories, f.offerer, inventory.MoveItemspaceRequest{SourceListType: 0, SourceSlotIndex: onlineCrystalTradeSlot})
	if err != nil || !found || stack.ItemID != onlineCrystalTradeItemID || spy.fullLoads != 0 || !reflect.DeepEqual(spy.keys, []string{key}) {
		t.Fatal(stack, found, err, spy)
	}
}
