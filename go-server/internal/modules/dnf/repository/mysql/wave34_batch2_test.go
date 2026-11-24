package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestWave34AccountParentLock(t *testing.T) {
	db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"a"}}}}
	r := mysqlRouter{db: db, readDBs: []string{"primary"}, tablePrefix: "dnf", lockReads: true}
	found, err := r.lockAccountRow(context.Background(), "a")
	if err != nil || !found || len(db.execs) != 1 || !strings.HasSuffix(db.execs[0].Query, " FOR UPDATE") || strings.Contains(db.execs[0].Query, "metadata") {
		t.Fatal(found, err, db.execs)
	}
}
func TestWave34AccountInventoryKeys(t *testing.T) {
	db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"a"}}}, rowsets: []fakeSQLRows{{rows: []fakeSQLRow{{values: []any{"12:1", int64(7), int64(2), false, nil, []byte{1}}}, {values: []any{"12:01", int64(8), int64(3), false, nil, nil}}}}, {rows: []fakeSQLRow{{values: []any{"12:1", "k", "v"}}}}}}
	s := newTestMySQLGroup(t, db).AccountInventory
	got, found, err := repository.LoadAccountInventorySlotKeys(context.Background(), s, "a", []string{"12:1", "12:1"})
	if err != nil || !found || len(got.Slots) != 1 || got.Slots["12:1"].Extra["k"] != "v" {
		t.Fatal(got, found, err)
	}
	if len(db.execs) != 3 || len(db.execs[1].Args) != 2 {
		t.Fatal(db.execs)
	}
}

func TestWave34AccountInventoryFallbacks(t *testing.T) {
	for _, mode := range []string{"locked", "tracked", "empty", "no-match", "missing", "error", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			db := &fakeSQLDB{}
			store := newTestMySQLGroup(t, db).AccountInventory.(*mysqlAccountInventoryStore)
			keys := []string{"0:354"}
			ctx := context.Background()
			switch mode {
			case "locked":
				store.router.lockReads = true
			case "tracked":
				store.trackSlotChanges = true
			case "empty":
				keys = nil
			}
			full := mode == "locked" || mode == "tracked" || mode == "empty"
			db.rows = []fakeSQLRow{{values: []any{"a"}}}
			if full {
				db.rows = []fakeSQLRow{{values: []any{"a", nil}}}
				db.rowsets = []fakeSQLRows{{rows: []fakeSQLRow{{values: []any{"0:354", int64(1), int64(2), false, nil, nil}}, {values: []any{"0:355", int64(2), int64(3), false, nil, nil}}}}, {}}
			}
			sentinel := errors.New("query failed")
			if mode == "missing" {
				db.rows = []fakeSQLRow{{err: sql.ErrNoRows}}
			}
			if mode == "error" {
				db.rows = []fakeSQLRow{{err: sentinel}}
			}
			if mode == "cancel" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			got, found, err := repository.LoadAccountInventorySlotKeys(ctx, store, "a", keys)
			switch mode {
			case "error":
				if !errors.Is(err, sentinel) {
					t.Fatal(err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) || len(db.execs) != 0 {
					t.Fatal(err, db.execs)
				}
			case "missing":
				if err != nil || found || len(db.execs) != 1 {
					t.Fatal(found, err, db.execs)
				}
			case "no-match":
				if err != nil || !found || len(got.Slots) != 0 || len(db.execs) != 2 {
					t.Fatal(got, found, err, db.execs)
				}
			default:
				want := 1
				if mode == "empty" {
					want = 2
				}
				if err != nil || !found || len(got.Slots) != want || strings.Contains(db.execs[1].Query, " IN (") {
					t.Fatal(got, found, err, db.execs)
				}
				if mode == "tracked" && (store.loadedSnapshot == nil || len(store.loadedSnapshot.Slots) != 2) {
					t.Fatal("partial before-image")
				}
				if mode == "locked" && !strings.HasSuffix(db.execs[0].Query, " FOR UPDATE") {
					t.Fatal("lost parent lock")
				}
			}
		})
	}
}

type wave34bFullAccountInventory struct {
	repository.AccountInventoryRepository
}

func TestWave34AccountInventoryMemoryAndFallbackIsolation(t *testing.T) {
	g := memory.NewMemoryGroup()
	ctx := context.Background()
	if _, ok := g.AccountInventory.(repository.AccountInventorySlotKeysReader); !ok {
		t.Fatal("memory optional reader missing")
	}
	source := repository.AccountInventoryRecord{AccountID: "a", Slots: map[string]repository.ItemStack{"x": {Count: 1, RawEntry: []byte{1}, Extra: map[string]string{"k": "v"}}, "y": {Count: 2}}}
	if err := g.AccountInventory.Save(ctx, source); err != nil {
		t.Fatal(err)
	}
	for _, store := range []repository.AccountInventoryRepository{g.AccountInventory, wave34bFullAccountInventory{g.AccountInventory}} {
		got, found, err := repository.LoadAccountInventorySlotKeys(nil, store, "a", []string{"x", "x", "missing"})
		if err != nil || !found || len(got.Slots) != 1 {
			t.Fatal(got, found, err)
		}
		got.Slots["x"].RawEntry[0] = 9
		got.Slots["x"].Extra["k"] = "mutated"
		full, _, _ := g.AccountInventory.Load(ctx, "a")
		if !reflect.DeepEqual(full, source) {
			t.Fatal("projection poisoned memory", full)
		}
		empty, _, _ := repository.LoadAccountInventorySlotKeys(ctx, store, "a", nil)
		if len(empty.Slots) != 2 {
			t.Fatal("empty-key fallback drift")
		}
	}
	source.Slots["x"] = repository.ItemStack{Count: 99}
	_ = g.AccountInventory.Save(ctx, source)
	got, _, _ := repository.LoadAccountInventorySlotKeys(ctx, g.AccountInventory, "a", []string{"x"})
	if got.Slots["x"].Count != 99 {
		t.Fatal("stale projection")
	}
}
func TestWave34SettlementLocksAndDeltaTracking(t *testing.T) {
	for _, guild := range []bool{false, true} {
		t.Run(fmt.Sprint("guild=", guild), func(t *testing.T) {
			state, _, router := newDeathDeltaSQL(t)
			seedDeathDeltaState(t, router)
			state.calls = nil
			u := &mysqlCharacterSettlementUnitOfWork{router: router}
			ctx := context.Background()
			apply := func(g repository.Group) error {
				a := g.Account.(*characterSettlementAccountRepository)
				ai := g.AccountInventory.(*characterSettlementAccountInventoryRepository)
				eq := g.Equipment.(*characterSettlementScopedEquipmentRepository).base.(*mysqlEquipmentStore)
				if !eq.trackEntryChanges || !a.accounts.(*mysqlAccountStore).trackMetadataChanges || !ai.accounts.(*mysqlAccountInventoryStore).trackSlotChanges {
					t.Fatal("delta flags missing")
				}
				if a.accounts.(*mysqlAccountStore).loadedSnapshot != nil {
					t.Fatal("lock-only read hydrated metadata")
				}
				count := len(state.calls)
				for i := 0; i < 3; i++ {
					if id, err := a.accountID(ctx); err != nil || id != "acct-77" {
						t.Fatal(id, err)
					}
					if id, err := ai.accountID(ctx); err != nil || id != "acct-77" {
						t.Fatal(id, err)
					}
				}
				if len(state.calls) != count {
					t.Fatal("verified owner reread")
				}
				for _, call := range state.calls {
					if strings.Contains(call.Query, "account_metadata") {
						t.Fatal("lock fetched metadata", call.Query)
					}
				}
				_, _, err := g.Account.Load(ctx, "acct-77")
				if err == nil && a.accounts.(*mysqlAccountStore).loadedSnapshot == nil {
					t.Fatal("callback Load did not populate delta")
				}
				return err
			}
			var err error
			if guild {
				err = u.WithinGuildSettlement(ctx, repository.GuildOwner{AccountID: "acct-77", CharacterID: "77"}, "receipt", apply)
			} else {
				err = u.WithinCharacterSettlement(ctx, "77", apply)
			}
			if err != nil {
				t.Fatal(err)
			}
			account, character, settings := -1, -1, -1
			for i, c := range state.calls {
				if !strings.HasSuffix(c.Query, " FOR UPDATE") {
					continue
				}
				if strings.HasPrefix(c.Query, "SELECT account_id FROM ") && account < 0 {
					account = i
				}
				if strings.HasPrefix(c.Query, "SELECT character_id, account_id FROM ") && character < 0 {
					character = i
				}
				if strings.Contains(c.Query, "dnf_settings`") && settings < 0 {
					settings = i
				}
			}
			if account < 0 || character <= account || (guild && (settings < 0 || settings >= account)) {
				t.Fatal("lock order", settings, account, character)
			}
		})
	}
}
func TestWave34SingleOwnerUOWTracking(t *testing.T) {
	for _, kind := range []string{"rental", "cera", "trade-warehouse", "warehouse-trade"} {
		t.Run(kind, func(t *testing.T) {
			_, _, router := newDeathDeltaSQL(t)
			ctx := context.Background()
			var err error
			check := func(a repository.AccountRepository, c repository.CharacterRepository, i repository.InventoryRepository, e repository.EquipmentRepository) error {
				if !a.(*rentalScopedAccountRepository).base.(*mysqlAccountStore).trackMetadataChanges || !c.(*rentalScopedCharacterRepository).base.(*mysqlCharStore).trackStatChanges || !i.(*rentalScopedInventoryRepository).base.(*mysqlBagStore).trackSlotChanges || !e.(*rentalScopedEquipmentRepository).base.(*mysqlEquipmentStore).trackEntryChanges {
					t.Fatal("single-owner flags missing")
				}
				return nil
			}
			switch kind {
			case "rental":
				err = (&mysqlRentalAssetUnitOfWork{router: router}).WithinRentalAssets(ctx, "a", "77", check)
			case "cera":
				err = (&mysqlCeraShopAssetUnitOfWork{router: router}).WithinCeraShopAssets(ctx, "a", "77", "scope", func(a repository.AccountRepository, c repository.CharacterRepository, i repository.InventoryRepository, e repository.EquipmentRepository, s repository.SettingsRepository) error {
					if !s.(*ceraShopScopedSettingsRepository).base.(*mysqlSettingsStore).cacheLockedReads {
						t.Fatal("settings cache missing")
					}
					return check(a, c, i, e)
				})
			case "trade-warehouse":
				err = (&mysqlCharacterTradeUnitOfWork{router: router}).withinCharacterInventoryGroup(ctx, []string{"77", "78"}, "77", func(c repository.CharacterRepository, i repository.InventoryRepository, a repository.AccountInventoryRepository) error {
					if c.(*characterTradeScopedCharacterRepository).base.(*mysqlCharStore).trackStatChanges {
						t.Fatal("multi-owner character tracked")
					}
					if !a.(*characterSettlementAccountInventoryRepository).accounts.(*mysqlAccountInventoryStore).trackSlotChanges {
						t.Fatal("single warehouse untracked")
					}
					return nil
				})
			case "warehouse-trade":
				err = (&mysqlCharacterTradeUnitOfWork{router: router}).WithinCharacterWarehouseTrade(ctx, []string{"77", "78"}, []string{"a", "b"}, func(c repository.CharacterRepository, i repository.InventoryRepository, a repository.AccountInventoryRepository) error {
					if c.(*characterTradeScopedCharacterRepository).base.(*mysqlCharStore).trackStatChanges || i.(*characterTradeScopedInventoryRepository).base.(*mysqlBagStore).trackSlotChanges || a.(*warehouseTradeScopedAccountRepository).base.(*mysqlAccountInventoryStore).trackSlotChanges {
						t.Fatal("multi-owner tracking enabled")
					}
					return nil
				})
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestWave34ParentLockErrors(t *testing.T) {
	sentinel := errors.New("failure")
	for _, row := range []fakeSQLRow{{err: sql.ErrNoRows}, {err: sentinel}, {values: []any{"foreign"}}} {
		db := &fakeSQLDB{rows: []fakeSQLRow{row}}
		r := mysqlRouter{db: db, readDBs: []string{"primary"}, lockReads: true}
		found, err := r.lockAccountRow(context.Background(), "a")
		if found || row.err == sentinel && !errors.Is(err, sentinel) || row.err != sentinel && err != nil {
			t.Fatal(found, err)
		}
	}
}
func BenchmarkWave34Batch2SettlementAccountLock(b *testing.B) {
	metadata := fakeSQLRows{}
	for i := 0; i < 150; i++ {
		metadata.rows = append(metadata.rows, fakeSQLRow{values: []any{fmt.Sprint(i), "value"}})
	}
	for _, before := range []bool{true, false} {
		b.Run(fmt.Sprint("before=", before), func(b *testing.B) {
			db := &fakeSQLDB{}
			r := mysqlRouter{db: db, readDBs: []string{"primary"}, tablePrefix: "dnf", lockReads: true}
			store := &mysqlAccountStore{mysqlStoreBase: mysqlStoreBase{router: r}, trackMetadataChanges: true}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				db.execs = db.execs[:0]
				db.rowsets = []fakeSQLRows{metadata}
				store.loadedSnapshot = nil
				if before {
					db.rows = []fakeSQLRow{{values: []any{"a", "active", int64(0), nil, nil, nil}}}
					if _, found, err := store.Load(context.Background(), "a"); err != nil || !found {
						b.Fatal(found, err)
					}
				} else {
					db.rows = []fakeSQLRow{{values: []any{"a"}}}
					if found, err := r.lockAccountRow(context.Background(), "a"); err != nil || !found {
						b.Fatal(found, err)
					}
				}
			}
			b.ReportMetric(float64(len(db.execs)), "queries/op")
			rows := 0
			if before {
				rows = 150
			}
			b.ReportMetric(float64(rows), "metadata_rows/op")
		})
	}
}
func BenchmarkWave34Batch2AccountInventoryKeys(b *testing.B) {
	all := fakeSQLRows{}
	for i := 0; i < 400; i++ {
		all.rows = append(all.rows, fakeSQLRow{values: []any{fmt.Sprintf("0:%d", i), int64(i + 1), int64(1), false, nil, []byte{1, 2}}})
	}
	subset := fakeSQLRows{rows: all.rows[:2]}
	for _, before := range []bool{true, false} {
		b.Run(fmt.Sprint("before=", before), func(b *testing.B) {
			db := &fakeSQLDB{}
			r := mysqlRouter{db: db, readDBs: []string{"primary"}, tablePrefix: "dnf", now: time.Now}
			store := &mysqlAccountInventoryStore{mysqlStoreBase: mysqlStoreBase{router: r}}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				db.execs = db.execs[:0]
				if before {
					db.rows = []fakeSQLRow{{values: []any{"a", nil}}}
					db.rowsets = []fakeSQLRows{all, {}}
					if rec, found, err := store.Load(context.Background(), "a"); err != nil || !found || len(rec.Slots) != 400 {
						b.Fatal(found, err)
					}
				} else {
					db.rows = []fakeSQLRow{{values: []any{"a"}}}
					db.rowsets = []fakeSQLRows{subset, {}}
					if rec, found, err := store.LoadAccountInventorySlotKeys(context.Background(), "a", []string{"0:0", "0:1"}); err != nil || !found || len(rec.Slots) != 2 {
						b.Fatal(found, err)
					}
				}
			}
			b.ReportMetric(float64(len(db.execs)), "queries/op")
			rows := 2
			if before {
				rows = 400
			}
			b.ReportMetric(float64(rows), "item_rows/op")
		})
	}
}
