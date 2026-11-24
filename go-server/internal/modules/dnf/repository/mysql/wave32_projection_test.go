package mysql

import (
	"context"
	"database/sql"
	"fmt"
	r "longheng.io/server/internal/modules/dnf/repository"
	"strings"
	"testing"
)

func TestWave32AccountKeysFreshExactAndEmpty(t *testing.T) {
	db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{1}}, {values: []any{1}}, {err: sql.ErrNoRows}}, rowsets: []fakeSQLRows{{rows: []fakeSQLRow{{values: []any{"k", "v"}}, {values: []any{"K", "wrong"}}, {values: []any{"k ", "wrong"}}}}}}
	store := newTestMySQLGroup(t, db).Account
	meta, found, err := r.LoadAccountMetadataKeys(context.Background(), store, "a", "k", "k", "absent")
	if err != nil || !found || len(meta) != 1 || meta["k"] != "v" {
		t.Fatalf("%v %v %v", meta, found, err)
	}
	if len(db.execs) != 2 || !strings.Contains(db.execs[1].Query, " IN (?,?)") {
		t.Fatalf("queries=%v", db.execs)
	}
	meta, found, err = r.LoadAccountMetadataKeys(context.Background(), store, "a")
	if err != nil || !found || meta != nil || len(db.execs) != 3 {
		t.Fatal("empty keys must verify parent only")
	}
	_, found, err = r.LoadAccountMetadataKeys(context.Background(), store, "missing", "k")
	if err != nil || found {
		t.Fatalf("missing=%v %v", found, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = r.LoadAccountMetadataKeys(ctx, store, "a", "k")
	if err != context.Canceled || len(db.execs) != 4 {
		t.Fatal("cancel not respected")
	}
}
func TestWave32AccountLockedTrackedFallback(t *testing.T) {
	for _, tracked := range []bool{false, true} {
		db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"a", "active", int64(0), nil, nil, nil}}}, rowsets: []fakeSQLRows{{rows: []fakeSQLRow{{values: []any{"k", "v"}}, {values: []any{"other", "retain"}}}}}}
		store := newTestMySQLGroup(t, db).Account.(*mysqlAccountStore)
		store.trackMetadataChanges = tracked
		store.router.lockReads = !tracked
		meta, found, err := store.LoadAccountMetadataKeys(nil, "a", "k")
		if err != nil || !found || len(meta) != 1 || !strings.Contains(db.execs[0].Query, "honor_exp") {
			t.Fatalf("fallback %v %v %v", meta, found, err)
		}
		if tracked && (store.loadedSnapshot == nil || store.loadedSnapshot.Metadata["other"] != "retain") {
			t.Fatal("tracked snapshot narrowed")
		}
	}
}
func BenchmarkWave32StringMap400(b *testing.B) {
	fixture := make([]fakeSQLRow, 400)
	for i := range fixture {
		fixture[i] = fakeSQLRow{values: []any{fmt.Sprint(i), "value"}}
	}
	for _, old := range []bool{true, false} {
		name := "candidate"
		if old {
			name = "baseline"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				db := &fakeSQLDB{rowsets: []fakeSQLRows{{rows: fixture}}}
				if !old {
					if _, err := loadStringMap(context.Background(), db, "SELECT metadata", "a"); err != nil {
						b.Fatal(err)
					}
				} else {
					if _, err := wave32LegacyStringMap(context.Background(), db, "SELECT metadata", "a"); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
func BenchmarkWave32MetadataProjection400(b *testing.B) {
	rows := make([]fakeSQLRow, 400)
	for i := range rows {
		rows[i] = fakeSQLRow{values: []any{fmt.Sprint(i), "v"}}
	}
	for _, narrow := range []bool{false, true} {
		name := "full"
		if narrow {
			name = "keys"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"a", "active", int64(0), nil, nil, nil}}}, rowsets: []fakeSQLRows{{rows: rows}}}
				store := &mysqlAccountStore{mysqlStoreBase: mysqlStoreBase{router: mysqlRouter{db: db, readDBs: []string{"dnf"}, tablePrefix: "dnf"}}}
				if narrow {
					db.rows = []fakeSQLRow{{values: []any{1}}}
					db.rowsets = []fakeSQLRows{{rows: rows[:1]}}
					_, _, err := store.LoadAccountMetadataKeys(nil, "a", "0")
					if err != nil {
						b.Fatal(err)
					}
				} else {
					if _, _, err := store.Load(context.Background(), "a"); err != nil {
						b.Fatal(err)
					}
				}
			}
			if narrow {
				b.ReportMetric(1, "metadata_rows/op")
			} else {
				b.ReportMetric(400, "metadata_rows/op")
			}
			b.ReportMetric(2, "queries/op")
		})
	}
}

//go:noinline
func wave32LegacyStringMap(ctx context.Context, database SQLDB, query, owner string) (map[string]string, error) {
	rows, err := database.QueryContext(ctx, query, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values map[string]string
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		if values == nil {
			values = make(map[string]string)
		}
		values[key] = value
	}
	return values, rows.Err()
}
