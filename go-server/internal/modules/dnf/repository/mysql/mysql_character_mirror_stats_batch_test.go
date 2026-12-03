package mysql

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"longheng.io/server/internal/modules/dnf/repository"
)

func TestCharacterMirrorStatsBatchReadsOnlyRoutedShards(t *testing.T) {
	const grow = repository.CharacterGrowTypeStatKey
	database := &fakeSQLDB{}
	store := newCharacterSelectionIdentityStore(t, database)
	store.router.readDBs = []string{"read_a", "read_b", "read_c"}
	ids := []string{"31", "19", "20", "21", "22", "23"}
	groups := map[string][]string{}
	want := map[string]repository.CharacterMirrorStats{}
	for _, id := range ids {
		table, err := store.router.readTable(mysqlCharTable, id)
		if err != nil { t.Fatal(err) }
		groups[table] = append(groups[table], id)
	}
	for _, table := range sortedStringKeys(groups) {
		var set fakeSQLRows
		for _, id := range groups[table] {
			if id == "20" { continue } // missing row
			row := wave34MirrorRow([]string{grow}, true)
			row.values[0] = id
			if id == "31" { row.values[6] = int64(33) }
			set.rows = append([]fakeSQLRow{row}, set.rows...)
			database.rows = append(database.rows, row)
			record, found, err := store.LoadCharacterMirrorStats(context.Background(), id, grow)
			if !found || err != nil { t.Fatal(id, found, err) }
			want[id] = record
		}
		database.rowsets = append(database.rowsets, set)
	}
	database.execs = nil
	got, err := repository.LoadCharacterMirrorStatsBatch(context.Background(), store, ids, grow, grow)
	if err != nil || !reflect.DeepEqual(got, want) || len(database.execs) != len(groups) || len(groups) < 2 {
		t.Fatalf("rows=%v want=%v queries=%v err=%v", got, want, database.execs, err)
	}
	for i, table := range sortedStringKeys(groups) {
		call := database.execs[i]
		if !strings.Contains(call.Query, " FROM "+table+" WHERE character_id IN (") ||
			strings.Count(call.Query, "`grow_type`") != 1 || strings.Contains(call.Query, "JOIN") ||
			!reflect.DeepEqual(call.Args, stringsToAny(groups[table])) {
			t.Fatal(call)
		}
	}
}

func TestCharacterMirrorStatsBatchPreservesFullFallbackAndErrors(t *testing.T) {
	for _, mode := range []string{"legacy", "locked", "tracked", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			keys := []string{repository.CharacterGrowTypeStatKey}
			rows, sets := ownershipCharacterResult("19")
			if mode == "legacy" {
				t.Setenv(mysqlCharacterMirrorStatsAuthoritativeEnv, "off")
				sets[0].rows = append(sets[0].rows, fakeSQLRow{values: []any{keys[0], int64(33)}})
			}
			if mode == "unknown" { keys = []string{"honor_expert_level"} }
			database := &fakeSQLDB{rows: rows, rowsets: sets}
			store := newCharacterSelectionIdentityStore(t, database)
			store.router.lockReads, store.trackStatChanges = mode == "locked", mode == "tracked"
			got, err := repository.LoadCharacterMirrorStatsBatch(context.Background(), store, []string{"19"}, keys...)
			if err != nil || len(got) != 1 || len(database.execs) != 6 { t.Fatal(got, err, database.execs) }
			if mode == "legacy" && got["19"].Stats[keys[0]] != 33 { t.Fatal("lost shadow value", got) }
			if mode == "unknown" && got["19"].Stats[keys[0]] != 7 { t.Fatal("lost unmirrored value", got) }
			if mode == "tracked" && store.loadedSnapshot == nil { t.Fatal("lost tracked snapshot") }
			if mode == "locked" && !strings.HasSuffix(database.execs[0].Query, "FOR UPDATE") { t.Fatal(database.execs) }
		})
	}
	failure := errors.New("interrupted result set")
	db := &fakeSQLDB{rowsets: []fakeSQLRows{{rows: []fakeSQLRow{wave34MirrorRow(nil, false)}, err: failure}}}
	got, err := repository.LoadCharacterMirrorStatsBatch(context.Background(), newCharacterSelectionIdentityStore(t, db), []string{"19"}, "")
	if got != nil || !errors.Is(err, failure) || len(db.execs) != 1 { t.Fatal(got, err, db.execs) }
}
