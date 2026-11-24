package mysql

import (
	"context"
	"database/sql"
	"fmt"
	r "longheng.io/server/internal/modules/dnf/repository"
	"strings"
	"testing"
)

func wave32bItems(n int) []fakeSQLRow {
	rows := make([]fakeSQLRow, n)
	for i := range rows {
		rows[i] = fakeSQLRow{values: []any{fmt.Sprintf("0:%d", i), int64(1), int64(2), false, nil, []byte{1, 2}}}
	}
	return rows
}
func TestWave32BInventoryKeys(t *testing.T) {
	rows := wave32bItems(2)
	rows = append(rows, fakeSQLRow{values: []any{"0:0 ", int64(9), int64(2), false, nil, []byte{}}})
	db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c"}}, {values: []any{"c"}}, {err: sql.ErrNoRows}}, rowsets: []fakeSQLRows{{rows: rows}, {rows: []fakeSQLRow{{values: []any{"0:0", "x", "v"}}, {values: []any{"0:0 ", "x", "bad"}}}}}}
	store := newTestMySQLGroup(t, db).Inventory
	got, found, err := r.LoadInventorySlotKeys(nil, store, "c", []string{"0:0", "0:1", "0:0"}, nil)
	if err != nil || !found || len(got.Slots) != 2 || got.Slots["0:0"].Extra["x"] != "v" || len(db.execs) != 3 {
		t.Fatalf("%+v %v %v %v", got, found, err, db.execs)
	}
	if !strings.Contains(db.execs[1].Query, "IN (?,?)") {
		t.Fatal(db.execs)
	}
	_, found, err = r.LoadInventorySlotKeys(nil, store, "c", nil, nil)
	if err != nil || !found || len(db.execs) != 4 {
		t.Fatal("existence query")
	}
	_, found, err = r.LoadInventorySlotKeys(nil, store, "missing", nil, nil)
	if err != nil || found {
		t.Fatal("missing")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = r.LoadInventorySlotKeys(ctx, store, "c", nil, nil)
	if err != context.Canceled || len(db.execs) != 5 {
		t.Fatal("cancel")
	}
}
func TestWave32BInventoryLockedTracked(t *testing.T) {
	for _, tracked := range []bool{false, true} {
		db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c", nil}}}, rowsets: []fakeSQLRows{{rows: wave32bItems(3)}, {}, {}, {}}}
		store := newTestMySQLGroup(t, db).Inventory.(*mysqlBagStore)
		store.trackSlotChanges = tracked
		store.router.lockReads = !tracked
		got, found, err := store.LoadInventorySlotKeys(nil, "c", []string{"0:0"}, nil)
		if err != nil || !found || len(got.Slots) != 1 || len(db.execs) != 4 {
			t.Fatalf("%+v %v", got, err)
		}
		if tracked && (store.loadedSnapshot == nil || len(store.loadedSnapshot.Slots) != 3) {
			t.Fatal("partial before-image")
		}
	}
}
func BenchmarkWave32BInventory400To2(b *testing.B) {
	rows := wave32bItems(400)
	for _, narrow := range []bool{false, true} {
		b.Run(fmt.Sprint(narrow), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c", nil}}}, rowsets: []fakeSQLRows{{rows: rows}, {}, {}, {}}}
				s := &mysqlBagStore{mysqlStoreBase: mysqlStoreBase{router: mysqlRouter{db: db, readDBs: []string{"dnf"}, tablePrefix: "dnf"}}}
				if narrow {
					db.rows = []fakeSQLRow{{values: []any{"c"}}}
					db.rowsets = []fakeSQLRows{{rows: rows[:2]}, {}}
					if _, _, err := s.LoadInventorySlotKeys(nil, "c", []string{"0:0", "0:1"}, nil); err != nil {
						b.Fatal(err)
					}
				} else {
					if _, _, err := s.Load(context.Background(), "c"); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
