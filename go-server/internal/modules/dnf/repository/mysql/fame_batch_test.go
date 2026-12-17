package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/collectbox"
	"longheng.io/server/internal/modules/dnf/repository"
)

func fameTestShards(t *testing.T, n int) (*sql.DB, MySQLGroupOptions) {
	t.Helper()
	dsn := os.Getenv("DNFBRIDGE_PLAYER_TEST_DSN")
	if dsn == "" {
		t.Skip("disposable MySQL required")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var shards []string
	for i := range n {
		name := fmt.Sprintf("pr1_test_%d_%d", time.Now().UnixNano(), i)
		if _, err := db.Exec("CREATE DATABASE " + name); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DROP DATABASE " + name); err != nil {
				t.Error(err)
			}
		})
		shards = append(shards, name)
	}
	opts := MySQLGroupOptions{DatabasePlan: repository.DatabasePlan{WriteDatabases: shards}}
	if err := EnsureMySQLSchema(t.Context(), db, SchemaOptions{AutoCreate: true, DatabasePlan: opts.DatabasePlan}); err != nil {
		t.Fatal(err)
	}
	return db, opts
}

type fameSQLCounter struct {
	SQLDB
	queries []string
}

func (c *fameSQLCounter) QueryContext(ctx context.Context, q string, args ...any) (SQLRows, error) {
	c.queries = append(c.queries, q)
	return c.SQLDB.QueryContext(ctx, q, args...)
}

func (c *fameSQLCounter) QueryRowContext(ctx context.Context, q string, args ...any) SQLRow {
	c.queries = append(c.queries, q)
	return c.SQLDB.QueryRowContext(ctx, q, args...)
}

func TestFameBatchProjectionAndSharding(t *testing.T) {
	db, opts := fameTestShards(t, 2)
	counter := &fameSQLCounter{SQLDB: SQLDBAdapter{DB: db}}
	g, err := NewMySQLGroup(counter, opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	past := now.Add(-time.Hour)
	slot := collectbox.RegisteredSlotKey(5, 0)
	ids := []string{"101"}
	for i := 102; ; i++ {
		id := strconv.Itoa(i)
		if pickDatabase(id, 2) != pickDatabase(ids[0], 2) {
			ids = append(ids, id)
			break
		}
	}
	for _, id := range ids {
		eq := repository.EquipmentRecord{CharacterID: id, Entries: map[string]repository.EquipmentEntry{
			"12": {SlotIndex: 12, ItemID: 10012, RawEntry: []byte{1, 3, 5}, Bind: true, Extra: map[string]string{"byte_57": "8", "enchant_card_id": "701"}},
			"13": {SlotIndex: 13, ItemID: 10013, ExpireAt: past},
		}}
		if err := g.Equipment.Save(ctx, eq); err != nil {
			t.Fatal(err)
		}
	}
	pet := repository.PetRecord{CharacterID: ids[0], EquippedKey: "on", Entries: map[string]repository.PetEntry{
		"on":  {PetKey: "on", ItemID: 301, Level: 51, Extra: map[string]string{"value_a": "401", "byte_12": "3", "other": "ignored"}, AppliedClearTokens: map[string]bool{"once": true}, AppliedClearTokenOrder: []string{"once"}},
		"off": {PetKey: "off", ItemID: 302, Extra: map[string]string{"value_a": "402"}},
	}, Artifacts: map[string]repository.ItemStack{"red": {ItemID: 501, Count: 1, ExpireAt: past, Extra: map[string]string{"sample": "1"}}}}
	if err := g.Pet.Save(ctx, pet); err != nil {
		t.Fatal(err)
	}
	inv := repository.InventoryRecord{CharacterID: ids[0], Slots: map[string]repository.ItemStack{slot: {ItemID: 601, Count: 1, Extra: map[string]string{"noise": "1"}}, "1:2": {ItemID: 602, Count: 1}}, Warehouse: map[string]repository.ItemStack{slot: {ItemID: 603, Count: 1}}}
	if err := g.Inventory.Save(ctx, inv); err != nil {
		t.Fatal(err)
	}
	counter.queries = nil
	cached := repository.NewRedisCachedCharacterRepository(g.Character, nil, repository.RedisCacheOptions{})
	batch := cached.(repository.FameInputsBatchReader)
	got, err := batch.LoadFameInputsBatch(ctx, []string{"", ids[0], " " + ids[0] + " ", ids[1]})
	if err != nil || len(got) != 2 {
		t.Fatal(err, got)
	}
	count := len(counter.queries)
	if count != 12 {
		t.Fatalf("7+5 queries, got %v", counter.queries)
	}
	for _, q := range counter.queries {
		for _, bad := range []string{"inventory_item_extra", "pet_clear_tokens", "pet_artifact_extra", "warehouse", "SELECT *"} {
			if strings.Contains(q, bad) {
				t.Fatal(q)
			}
		}
		if strings.Contains(q, "inventory_items") && !strings.Contains(q, "collection_name = 'slots' AND entry_key LIKE '101:%'") {
			t.Fatal(q)
		}
	}
	counter.queries = nil
	for _, id := range ids {
		eq, found, err := g.Equipment.Load(ctx, id)
		if err != nil || !found || !reflect.DeepEqual(eq.Entries, got[id].Equipment.Entries) {
			t.Fatalf("equipment %s: %#v %#v %v", id, eq.Entries, got[id].Equipment.Entries, err)
		}
		p, _, err := g.Pet.Load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		inv, _, err := g.Inventory.Load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		b := got[id]
		if id == ids[1] {
			if b.EquippedPet != nil || len(b.CollectBoxSlots)+len(b.PetArtifacts) != 0 {
				t.Fatal(b)
			}
			continue
		}
		want := p.Entries[p.EquippedKey]
		if b.EquippedPet == nil || b.EquippedPet.PetKey != "on" || b.EquippedPet.ItemID != want.ItemID || b.EquippedPet.Level != want.Level || !reflect.DeepEqual(b.EquippedPet.Extra, map[string]string{"value_a": "401", "byte_12": "3"}) {
			t.Fatal(b.EquippedPet)
		}
		if len(b.CollectBoxSlots) != 1 || b.CollectBoxSlots[slot].ItemID != inv.Slots[slot].ItemID || b.CollectBoxSlots[slot].ItemID != 601 || len(b.CollectBoxSlots[slot].Extra) != 0 {
			t.Fatal(b.CollectBoxSlots)
		}
		if art := b.PetArtifacts["red"]; art.ItemID != p.Artifacts["red"].ItemID || !art.ExpireAt.Equal(past) || len(art.Extra) != 0 {
			t.Fatal(art)
		}
	}
	t.Logf("two shards: %d projected queries vs %d single reads", count, len(counter.queries))
	if len(counter.queries) <= count {
		t.Fatal("batch did not reduce reads")
	}
	counter.queries = nil
	var many []string
	for i := 1000; len(many) < 201; i++ {
		if pickDatabase(strconv.Itoa(i), 2) == 0 {
			many = append(many, strconv.Itoa(i))
		}
	}
	rows, err := batch.LoadFameInputsBatch(ctx, many)
	if err != nil || len(rows) != 201 || len(counter.queries) != 10 {
		t.Fatal(err, len(rows), len(counter.queries))
	}
	for _, q := range counter.queries {
		if strings.Count(q, "?") > 200 {
			t.Fatal(q)
		}
	}
}
