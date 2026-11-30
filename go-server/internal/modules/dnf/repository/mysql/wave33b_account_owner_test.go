package mysql

import (
	"context"
	r "longheng.io/server/internal/modules/dnf/repository"
	"strings"
	"testing"
)

func TestWave33BAccountMetadataActualOwner(t *testing.T) {
	db := &fakeSQLDB{rowsets: []fakeSQLRows{{rows: []fakeSQLRow{{values: []any{"ACTUAL", "k", "v"}}, {values: []any{"ACTUAL", "K", "bad"}}}}}}
	store := newTestMySQLGroup(t, db).Account
	got, found, err := r.LoadAccountMetadataOwner(nil, store, "requested", "k")
	if err != nil || !found || got.AccountID != "ACTUAL" || len(got.Metadata) != 1 || got.Metadata["k"] != "v" || len(db.execs) != 1 || !strings.Contains(db.execs[0].Query, "LEFT JOIN") {
		t.Fatal(got, err, db.execs)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = r.LoadAccountMetadataOwner(ctx, store, "requested", "k")
	if err != context.Canceled || len(db.execs) != 1 {
		t.Fatal(err)
	}
}
func TestWave33BOwnerLockedTrackedFallback(t *testing.T) {
	for _, tracked := range []bool{false, true} {
		db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"actual", "active", int64(0), nil, nil, nil}}}, rowsets: []fakeSQLRows{{rows: []fakeSQLRow{{values: []any{"k", "v"}}, {values: []any{"other", "keep"}}}}}}
		store := newTestMySQLGroup(t, db).Account.(*mysqlAccountStore)
		store.router.lockReads = !tracked
		store.trackMetadataChanges = tracked
		got, found, err := store.LoadAccountMetadataOwner(nil, "requested", "k")
		if err != nil || !found || got.AccountID != "actual" || len(got.Metadata) != 1 {
			t.Fatal(got, err)
		}
		if tracked && store.loadedSnapshot.Metadata["other"] != "keep" {
			t.Fatal("before image narrowed")
		}
	}
}
