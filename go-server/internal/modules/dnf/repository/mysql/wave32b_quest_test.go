package mysql

import (
	"context"
	"fmt"
	r "longheng.io/server/internal/modules/dnf/repository"
	"strings"
	"testing"
)

func wave32bQuests(n int) []fakeSQLRow {
	rows := make([]fakeSQLRow, n)
	for i := range rows {
		rows[i] = fakeSQLRow{values: []any{int64(i), "active", byte(0), int64(1), int64(0), int64(1), nil}}
	}
	return rows
}
func TestWave32BQuestHeaders(t *testing.T) {
	db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c"}}, {values: []any{"c"}}}, rowsets: []fakeSQLRows{{rows: wave32bQuests(2)}, {}}}
	store := newTestMySQLGroup(t, db).Quest
	got, found, err := r.LoadQuestStatesByIDs(nil, store, "c", 0, 1)
	if err != nil || !found || len(got.States) != 2 || got.States[0].ProgressValue != 1 || len(db.execs) != 3 {
		t.Fatalf("%+v %v %v", got, found, err)
	}
	for _, call := range db.execs {
		if strings.Contains(call.Query, "extra") {
			t.Fatal("extras queried")
		}
	}
	_, found, err = r.LoadQuestStatesByIDs(nil, store, "c")
	if err != nil || !found || len(db.execs) != 4 {
		t.Fatal("existence")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = r.LoadQuestStatesByIDs(ctx, store, "c", 0)
	if err != context.Canceled {
		t.Fatal("cancel")
	}
}
func TestWave32BQuestLocked(t *testing.T) {
	db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c", nil}}}, rowsets: []fakeSQLRows{{rows: wave32bQuests(3)}, {}, {}, {}}}
	store := newTestMySQLGroup(t, db).Quest.(*mysqlQuestStore)
	store.router.lockReads = true
	got, found, err := store.LoadQuestStatesByIDs(nil, "c", 1)
	if err != nil || !found || len(got.States) != 1 || len(db.execs) != 5 || !strings.Contains(db.execs[0].Query, "FOR UPDATE") {
		t.Fatalf("%+v %v %v", got, err, db.execs)
	}
}
func BenchmarkWave32BQuest700To2(b *testing.B) {
	rows := wave32bQuests(700)
	for _, narrow := range []bool{false, true} {
		b.Run(fmt.Sprint(narrow), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c", nil}}}, rowsets: []fakeSQLRows{{rows: rows}, {}, {}, {}}}
				s := &mysqlQuestStore{mysqlStoreBase: mysqlStoreBase{router: mysqlRouter{db: db, readDBs: []string{"dnf"}, tablePrefix: "dnf"}}}
				if narrow {
					db.rows = []fakeSQLRow{{values: []any{"c"}}}
					db.rowsets = []fakeSQLRows{{rows: rows[:2]}, {}}
					if _, _, err := s.LoadQuestStatesByIDs(nil, "c", 0, 1); err != nil {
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
