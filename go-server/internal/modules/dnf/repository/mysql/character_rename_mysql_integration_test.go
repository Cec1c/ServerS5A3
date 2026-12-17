//go:build mysql_integration

package mysql

import (
	"context"
	"errors"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/characterdata"
	"longheng.io/server/internal/modules/dnf/itemplacement"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestRenameRepositoryParity(t *testing.T) {
	database, _, plan := openWave2DisposableMySQL(t, "rename_parity")
	for _, backend := range []string{"mysql", "memory"} {
		t.Run(backend, func(t *testing.T) {
			stores := memory.NewMemoryGroup()
			reload := func() {
				if backend == "mysql" {
					group, err := NewMySQLGroupFromDB(database, MySQLGroupOptions{DatabasePlan: plan})
					if err != nil {
						t.Fatal(err)
					}
					stores = group
				}
			}
			reload()
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Second)
			if err := stores.Account.Save(ctx, repo.AccountRecord{AccountID: "owner", State: "active", UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			for index, old := range []string{"鬼泣未二觉测试", "旧名字"} {
				id := []string{"77", "78"}[index]
				row := repo.CharacterRecord{CharacterID: id, AccountID: "owner", Name: old, Slot: index, Job: "0", Level: 90, UpdatedAt: now, Stats: map[string]int64{"gold": 5678}}
				if err := stores.Character.Save(ctx, row); err != nil {
					t.Fatal(err)
				}
				request := characterdata.RenameRequest{AccountID: "owner", CharacterID: id, Slot: index, OldName: old, NewName: "test11", Now: now}
				if index == 1 {
					if err := characterdata.Rename(ctx, stores, request); !errors.Is(err, characterdata.ErrRenameUnavailable) {
						t.Fatal("missing card", err)
					}
					if err := stores.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: id, UpdatedAt: now, Slots: map[string]repo.ItemStack{"0:65": {ItemID: 2660698, Count: 2}}}); err != nil {
						t.Fatal(err)
					}
					resolve := func(_ repo.CharacterRecord, stack repo.ItemStack) (characterdata.RenameCardPolicy, repo.ItemStack, error) {
						return characterdata.RenameCardPolicy{MinimumLevel: 1, Slots: itemplacement.SlotPolicy{ListType: repo.MainInventoryListType, Start: 65, End: 120}}, stack, nil
					}
					for range 2 {
						if _, err := characterdata.UseRenameCard(ctx, stores, "owner", id, 65, now, resolve); err != nil {
							t.Fatal(err)
						}
						reload()
					}
					bag, _, err := stores.Inventory.Load(ctx, id)
					if err != nil || bag.Slots["0:65"].Count != 1 {
						t.Fatal("card count", err, bag)
					}
					request.NewName = "TEST11"
					if err := characterdata.Rename(ctx, stores, request); !errors.Is(err, repo.ErrCharacterNameExists) {
						t.Fatal("duplicate", err)
					}
					request.NewName = "摇一摇测试名"
				}
				for range 2 {
					if err := characterdata.Rename(ctx, stores, request); err != nil {
						t.Fatal(id, err)
					}
					reload()
					request.Now = request.Now.Add(time.Hour)
				}
				saved, found, err := stores.Character.Load(ctx, id)
				if err != nil || !found || saved.Name != request.NewName || saved.Stats[characterdata.RenameEntitlementStat] != 0 || saved.Stats["gold"] != 5678 {
					t.Fatal(id, err, saved)
				}
			}
		})
	}
}
