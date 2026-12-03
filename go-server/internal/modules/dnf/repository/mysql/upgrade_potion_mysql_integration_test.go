//go:build mysql_integration

package mysql

import (
	"context"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/inventory"
	r "longheng.io/server/internal/modules/dnf/repository"
)

func TestUpgradePotionMySQLColdCharacter(t *testing.T) {
	db, _, plan := openWave2DisposableMySQL(t, "upgrade_potion")
	open := func() r.Group {
		t.Helper()
		g, err := NewMySQLGroupFromDB(db, MySQLGroupOptions{DatabasePlan: plan})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	ctx := context.Background()
	g := open()
	for i, id := range []string{"77", "78"} {
		c := r.CharacterRecord{CharacterID: id, AccountID: "acc", Name: "char" + id, Slot: i, Level: 90, Job: "1", Stats: map[string]int64{"gold": 123}, UpdatedAt: time.Now().UTC()}
		if err := g.Character.Save(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	const item = 490001534
	const path = "stackable/490001001/chn_490001534.stk"
	if err := g.Inventory.Save(ctx, r.InventoryRecord{CharacterID: "77", Slots: map[string]r.ItemStack{"0:75": {ItemID: item, Count: 2, Extra: map[string]string{"item_kind": "stackable", "pvf_path": path, "stackable_type": "[item upgrad buff amplify upgrade] 1000"}}}}); err != nil {
		t.Fatal(err)
	}
	now := time.UnixMilli(1800000000750)
	owner, err := inventory.NewOwner(g)
	if err != nil {
		t.Fatal(err)
	}
	used, err := owner.UseStackable(ctx, inventory.Command{SelectedCharacterID: 77, AccountID: "acc", SourceSlotIndex: 75, SourceInstanceValue: 123, ItemTemplateID: item, ItemUsageNow: now, UseUpgradeBuff: &alignedcmd.UpgradeRateBuffResolution{Mode: "amplify", BonusWeight: 10000, DurationMillis: 1800000, PVFPath: path}}, nil)
	if err != nil || used.RemainingCount != 1 {
		t.Fatalf("use %+v: %v", used, err)
	}
	g = open()
	load := func(id string) r.CharacterRecord {
		c, found, err := g.Character.Load(ctx, id)
		if err != nil || !found || c.AccountID != "acc" || c.Stats["gold"] != 123 {
			t.Fatalf("load %s: %+v, %v", id, c, err)
		}
		return c
	}
	a := load("77")
	end := now.Add(30 * time.Minute)
	rows, expired := inventory.UpgradePotionDeadlines(a, end.Add(-time.Millisecond))
	if expired || !rows[item].Equal(end) || a.Stats["upgrade_rate_buff_amplify_source_490001534_bonus"] != 10000 {
		t.Fatalf("cold ledger: %v", a.Stats)
	}
	if rows, _ := inventory.UpgradePotionDeadlines(load("78"), now); len(rows) != 0 {
		t.Fatalf("other character got %v", rows)
	}
	if err := g.CharacterAssets.WithinCharacterAssets(ctx, "77", func(chars r.CharacterRepository, _ r.InventoryRepository, _ r.EquipmentRepository) error {
		c, found, err := chars.Load(ctx, "77")
		if err != nil || !found {
			t.Fatalf("locked read found=%t: %v", found, err)
		}
		if !inventory.PruneExpiredUpgradePotions(c, end) {
			t.Fatal("expiry not detected")
		}
		return r.SaveCharacterFields(ctx, chars, c, r.CharacterFieldStats)
	}); err != nil {
		t.Fatal(err)
	}
	g = open()
	if rows, stale := inventory.UpgradePotionDeadlines(load("77"), end); len(rows) != 0 || stale {
		t.Fatalf("cold expired ledger %v stale=%t", rows, stale)
	}
	inv, found, err := g.Inventory.Load(ctx, "77")
	if err != nil || !found || inv.Slots["0:75"].Count != 1 {
		t.Fatalf("inventory debit: %v %v", inv, err)
	}
}
