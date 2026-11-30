package mysql

import (
	"context"
	"errors"
	"fmt"
	r "longheng.io/server/internal/modules/dnf/repository"
	"strings"
	"testing"
)

func wave33EquipmentRows(n int) []fakeSQLRow {
	rows := make([]fakeSQLRow, n)
	for i := range rows {
		rows[i] = fakeSQLRow{values: []any{fmt.Sprint(i), int16(i), int64(i + 100), false, nil, []byte{1, 2}}}
	}
	return rows
}
func TestWave33EquipmentSubset(t *testing.T) {
	t.Run("existence", func(t *testing.T) {
		db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c"}}}}
		got, found, err := r.LoadEquipmentEntryKeys(nil, newTestMySQLGroup(t, db).Equipment, "c")
		if err != nil || !found || got.CharacterID != "c" || got.Entries != nil || len(db.execs) != 1 {
			t.Fatal(got, found, err, db.execs)
		}
	})
	t.Run("missing", func(t *testing.T) {
		db := &fakeSQLDB{}
		_, found, err := r.LoadEquipmentEntryKeys(nil, newTestMySQLGroup(t, db).Equipment, "c", "30")
		if err != nil || found || len(db.execs) != 1 {
			t.Fatal(found, err)
		}
	})
	t.Run("keys-and-slots-exact", func(t *testing.T) {
		rows := wave33EquipmentRows(4)
		rows[0].values[0] = "K"
		rows[1].values[0] = "k"
		rows[2].values[0] = "K "
		rows[3].values[0] = "noncanonical"
		rows[3].values[1] = int16(26)
		db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c"}}}, rowsets: []fakeSQLRows{{rows: rows}, {rows: []fakeSQLRow{{values: []any{"K", "x", "good"}}, {values: []any{"k", "x", "bad"}}, {values: []any{"noncanonical", "x", "other"}}}}}}
		got, found, err := r.LoadEquipmentEntrySubset(nil, newTestMySQLGroup(t, db).Equipment, "c", []string{"K", "K"}, []int{26, 26})
		if err != nil || !found || len(got.Entries) != 2 || got.Entries["K"].Extra["x"] != "good" || got.Entries["noncanonical"].SlotIndex != 26 {
			t.Fatal(got, err)
		}
		if len(db.execs) != 3 || !strings.Contains(db.execs[1].Query, "entry_key IN (?) OR slot_index IN (?)") || len(db.execs[1].Args) != 3 || len(db.execs[2].Args) != 3 || db.execs[2].Args[1] != "K" || db.execs[2].Args[2] != "noncanonical" {
			t.Fatal(db.execs)
		}
	})
	t.Run("empty-extras-skip", func(t *testing.T) {
		db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c"}}}}
		got, found, err := r.LoadEquipmentEntriesBySlots(nil, newTestMySQLGroup(t, db).Equipment, "c", 26)
		if err != nil || !found || len(got.Entries) != 0 || len(db.execs) != 2 {
			t.Fatal(got, err, db.execs)
		}
	})
	for _, tracked := range []bool{false, true} {
		t.Run(fmt.Sprint("fallback-", tracked), func(t *testing.T) {
			db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c", nil}}}, rowsets: []fakeSQLRows{{rows: wave33EquipmentRows(30)}, {}}}
			s := newTestMySQLGroup(t, db).Equipment.(*mysqlEquipmentStore)
			s.router.lockReads = !tracked
			s.trackEntryChanges = tracked
			got, found, err := s.LoadEquipmentEntrySubset(nil, "c", nil, []int{26})
			if err != nil || !found || len(got.Entries) != 1 || len(db.execs) != 3 || strings.Contains(db.execs[1].Query, " IN (") {
				t.Fatal(got, err, db.execs)
			}
			if tracked {
				got.Entries["26"].RawEntry[0] = 99
				if len(s.loadedSnapshot.Entries) != 30 || s.loadedSnapshot.Entries["26"].RawEntry[0] != 1 {
					t.Fatal("partial or aliased tracked before-image")
				}
			}
		})
	}
	t.Run("errors-cancel", func(t *testing.T) {
		failure := errors.New("row error")
		db := &fakeSQLDB{rows: []fakeSQLRow{{err: failure}}}
		store := newTestMySQLGroup(t, db).Equipment
		_, found, err := r.LoadEquipmentEntryKeys(nil, store, "c")
		if err != failure || found {
			t.Fatal(found, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, _, err = r.LoadEquipmentEntryKeys(ctx, store, "c")
		if err != context.Canceled || len(db.execs) != 1 {
			t.Fatal(err, db.execs)
		}
	})
}
func BenchmarkWave33Equipment30To1(b *testing.B) {
	rows := wave33EquipmentRows(30)
	for _, narrow := range []bool{false, true} {
		b.Run(fmt.Sprint(narrow), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c", nil}}}, rowsets: []fakeSQLRows{{rows: rows}, {}}}
				s := &mysqlEquipmentStore{mysqlStoreBase: mysqlStoreBase{router: mysqlRouter{db: db, readDBs: []string{"dnf"}, tablePrefix: "dnf"}}}
				var err error
				if narrow {
					db.rows = []fakeSQLRow{{values: []any{"c"}}}
					db.rowsets = []fakeSQLRows{{rows: rows[26:27]}, {}}
					_, _, err = s.LoadEquipmentEntrySubset(nil, "c", nil, []int{26})
				} else {
					_, _, err = s.Load(context.Background(), "c")
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
