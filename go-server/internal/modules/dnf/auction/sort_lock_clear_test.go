package auction

import (
	"context"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestRegisterClearsSellerSortLockFromEscrowListing(t *testing.T) {
	ctx := context.Background()
	repos := memory.NewMemoryGroup()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	if err := repos.Character.Save(ctx, repo.CharacterRecord{
		CharacterID: "101",
		AccountID:   "acc-seller",
		Name:        "Seller",
		Stats:       map[string]int64{"gold": 100000},
	}); err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 0x77)
	raw[repo.SortLockRowOffset] = 1
	if err := repos.Inventory.Save(ctx, repo.InventoryRecord{
		CharacterID: "101",
		Slots: map[string]repo.ItemStack{
			"0:9": {
				ItemID:   50001,
				Count:    1,
				RawEntry: raw,
				Extra: map[string]string{
					"item_kind":           "equipment",
					"seal_flag":           "1",
					repo.SortLockExtraKey: "1",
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
	owner.now = func() time.Time { return now }

	res, err := owner.Register(ctx, RegisterCommand{
		ListingID:    9001,
		AccountID:    "acc-seller",
		SellerID:     "101",
		SellerName:   "Seller",
		ListType:     0,
		SourceSlot:   9,
		ExpectedID:   50001,
		Count:        1,
		UnitPrice:    5000,
		StartPrice:   5000,
		BuyoutPrice:  5000,
		Duration:     24 * time.Hour,
		ListingLimit: 10,
	})
	if err != nil {
		t.Fatalf("register failed: %v", err)
	}
	if repo.IsSortLocked(res.Listing.Item) {
		t.Fatalf("escrow listing leaked sort_lock Extra: %+v", res.Listing.Item.Extra)
	}
	if len(res.Listing.Item.RawEntry) > repo.SortLockRowOffset && res.Listing.Item.RawEntry[repo.SortLockRowOffset] != 0 {
		t.Fatalf("escrow listing leaked RawEntry[0x60]=%d", res.Listing.Item.RawEntry[repo.SortLockRowOffset])
	}
}
