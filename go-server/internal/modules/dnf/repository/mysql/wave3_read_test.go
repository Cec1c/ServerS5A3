package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/repository"
)

type wave3AppearanceReader interface {
	LoadCharacterAppearanceStats(context.Context, string) (map[string]int64, bool, error)
}

func TestWave3AppearanceSingleStatementFreshOwnership(t *testing.T) {
	db := &fakeSQLDB{rows: []fakeSQLRow{
		{values: []any{int64(11), int64(22), int64(33)}},
		{values: []any{int64(44), int64(55), nil}},
		{err: sql.ErrNoRows}, {err: errors.New("database unavailable")},
	}}
	store := newCharacterSelectionIdentityStore(t, db)
	reader, ok := any(store).(wave3AppearanceReader)
	if !ok {
		t.Fatal("missing narrow appearance read capability")
	}
	first, found, err := reader.LoadCharacterAppearanceStats(context.Background(), "19")
	if err != nil || !found || first["name_tag_item_id"] != 11 || first["name_tag_expire_time"] != 22 || first["clone_title_item_id"] != 33 {
		t.Fatalf("first=%v found=%v err=%v", first, found, err)
	}
	first["name_tag_item_id"] = 999
	second, found, err := reader.LoadCharacterAppearanceStats(context.Background(), "19")
	if err != nil || !found || second["name_tag_item_id"] != 44 || second["clone_title_item_id"] != 0 {
		t.Fatalf("fresh=%v found=%v err=%v", second, found, err)
	}
	if _, found, err := reader.LoadCharacterAppearanceStats(context.Background(), "missing"); found || err != nil {
		t.Fatalf("missing: %v %v", found, err)
	}
	if _, _, err := reader.LoadCharacterAppearanceStats(context.Background(), "19"); err == nil {
		t.Fatal("database error hidden")
	}
	if len(db.execs) != 4 {
		t.Fatalf("queries=%d", len(db.execs))
	}
	for _, call := range db.execs {
		if !strings.Contains(call.Query, "BINARY x.stat_key=BINARY") || strings.Contains(call.Query, "x.character_id=c.character_id") || !strings.Contains(call.Query, "LEFT JOIN") || !strings.Contains(call.Query, "stat_key='clone_title_item_id'") || strings.Contains(call.Query, "ORDER BY") || strings.Contains(call.Query, "FOR UPDATE") {
			t.Fatalf("unexpected projection SQL: %s", call.Query)
		}
		if len(call.Args) != 2 || call.Args[0] != call.Args[1] {
			t.Fatalf("args=%v", call.Args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := reader.LoadCharacterAppearanceStats(ctx, "19"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel=%v", err)
	}
	if len(db.execs) != 4 {
		t.Fatal("cancelled read touched SQL")
	}
}

func TestWave3AppearancePreservesLockedAndLegacyFallback(t *testing.T) {
	for _, mode := range []string{"locked", "tracked", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			rows, sets := ownershipCharacterResult("19")
			db := &fakeSQLDB{rows: rows, rowsets: sets}
			store := newCharacterSelectionIdentityStore(t, db)
			if mode == "locked" {
				store.router.lockReads = true
			}
			if mode == "tracked" {
				store.trackStatChanges = true
			}
			if mode == "legacy" {
				env := store.router.environment()
				env.mirrorStatsAuthoritative = false
				store.router.env = env
			}
			reader, ok := any(store).(wave3AppearanceReader)
			if !ok {
				t.Fatal("missing narrow appearance read capability")
			}
			_, found, err := reader.LoadCharacterAppearanceStats(context.Background(), "19")
			if err != nil || !found {
				t.Fatalf("found=%v err=%v", found, err)
			}
			if len(db.execs) < 4 {
				t.Fatalf("must retain full fallback, queries=%d", len(db.execs))
			}
		})
	}
}

func wave3StatsFixture(n int) []fakeSQLRow {
	rows := make([]fakeSQLRow, n)
	for i := range rows {
		rows[i] = fakeSQLRow{values: []any{fmt.Sprintf("extra_%04d", i), int64(i)}}
	}
	return rows
}

func BenchmarkWave3CharacterStats400(b *testing.B) {
	fixture := wave3StatsFixture(400)
	ctx := context.Background()
	b.ReportAllocs()
	b.ReportMetric(400, "rows/op")
	b.ReportMetric(1, "queries/op")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		db := &fakeSQLDB{rowsets: []fakeSQLRows{{rows: fixture}}}
		router := mysqlRouter{db: db}
		var record repository.CharacterRecord
		if err := loadCharacterExtraStats(ctx, router, "stats", "19", &record); err != nil {
			b.Fatal(err)
		}
	}
}

func TestWave3ScannerAllocationGrowth(t *testing.T) {
	fixture := wave3StatsFixture(400)
	allocs := testing.AllocsPerRun(5, func() {
		db := &fakeSQLDB{rowsets: []fakeSQLRows{{rows: fixture}}}
		var record repository.CharacterRecord
		if err := loadCharacterExtraStats(context.Background(), mysqlRouter{db: db}, "stats", "19", &record); err != nil {
			panic(err)
		}
	})
	// A fresh destination per row adds at least 800 heap objects for 400 rows.
	if allocs >= 400 {
		t.Fatalf("row destination allocation amplification: %.0f allocs for 400 rows", allocs)
	}
}

func BenchmarkWave3ItemStacks200(b *testing.B) {
	rows := make([]fakeSQLRow, 200)
	extras := make([]fakeSQLRow, 200)
	for i := range rows {
		key := fmt.Sprint(i)
		rows[i] = fakeSQLRow{values: []any{key, int64(100 + i), int64(1), false, time.Time{}, []byte{1, 2, 3}}}
		extras[i] = fakeSQLRow{values: []any{key, "kind", "value"}}
	}
	b.ReportAllocs()
	b.ReportMetric(400, "rows/op")
	b.ReportMetric(2, "queries/op")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		db := &fakeSQLDB{rowsets: []fakeSQLRows{{rows: rows}, {rows: extras}}}
		if _, err := loadItemStackCollection(context.Background(), db, "items", "extras", "character_id", "19", "slots", true); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWave3Appearance(b *testing.B) {
	rows, sets := ownershipCharacterResult("19")
	sets[0].rows = wave3StatsFixture(400)
	ctx := context.Background()
	b.ReportAllocs()
	calls := 0
	for i := 0; i < b.N; i++ {
		db := &fakeSQLDB{rows: rows, rowsets: sets}
		store := &mysqlCharStore{mysqlStoreBase: mysqlStoreBase{router: mysqlRouter{db: db, readDBs: []string{"dnf"}, writeDBs: []string{"dnf"}, tablePrefix: "dnf", now: time.Now, env: captureMySQLStoreEnvironment()}}}
		if reader, ok := any(store).(wave3AppearanceReader); ok {
			db.rows = []fakeSQLRow{{values: []any{int64(0), int64(0), nil}}}
			if _, _, err := reader.LoadCharacterAppearanceStats(ctx, "19"); err != nil {
				b.Fatal(err)
			}
		} else {
			if _, _, err := store.Load(ctx, "19"); err != nil {
				b.Fatal(err)
			}
		}
		calls += len(db.execs)
	}
	b.ReportMetric(float64(calls)/float64(b.N), "queries/op")
}

func TestWave3ScannerRowsRemainIndependent(t *testing.T) {
	ctx := context.Background()
	db := &fakeSQLDB{rowsets: []fakeSQLRows{
		{rows: []fakeSQLRow{
			{values: []any{"a", int64(1), int64(2), true, time.Unix(1, 0), []byte{1, 2}}},
			{values: []any{"b", int64(3), int64(4), false, nil, nil}},
		}},
		{rows: []fakeSQLRow{{values: []any{"a", "x", "first"}}, {values: []any{"b", "x", "second"}}}},
	}}
	items, err := loadItemStackCollection(ctx, db, "items", "extras", "character_id", "19", "slots", true)
	if err != nil {
		t.Fatal(err)
	}
	a, b := items["a"], items["b"]
	if a.ItemID != 1 || b.ItemID != 3 || !a.Bind || b.Bind || len(a.RawEntry) != 2 || len(b.RawEntry) != 0 || !b.ExpireAt.IsZero() || a.Extra["x"] != "first" || b.Extra["x"] != "second" {
		t.Fatalf("row state leaked: a=%+v b=%+v", a, b)
	}
	b.Extra["x"] = "changed"
	if a.Extra["x"] != "first" {
		t.Fatal("extra map aliased")
	}
}
