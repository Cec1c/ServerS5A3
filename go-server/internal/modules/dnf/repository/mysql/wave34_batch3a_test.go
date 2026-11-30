package mysql

import (
	"context"
	"database/sql"
	"errors"
	"longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	"reflect"
	"strings"
	"testing"
	"time"
)

func wave34MirrorRow(keys []string, nulls bool) fakeSQLRow {
	values := []any{"19", "account-19", 1, "name", "1", 90}
	for _, key := range keys {
		if nulls {
			values = append(values, nil)
		} else {
			values = append(values, mysqlCharacterMirrorStatByKey[key].fallback)
		}
	}
	values = append(values, nil, nil)
	return fakeSQLRow{values: values}
}
func TestWave34Batch3MirrorNarrow(t *testing.T) {
	for _, keys := range [][]string{nil, {"gold"}, {"town_id", "gold", "town_id", ""}} {
		t.Run(strings.Join(keys, "-"), func(t *testing.T) {
			dedup := repository.CharacterMirrorStatKeys(keys)
			row := wave34MirrorRow(dedup, true)
			stamp := time.Date(2026, 11, 24, 1, 2, 3, 0, time.UTC)
			row.values[len(row.values)-2] = stamp
			database := &fakeSQLDB{rows: []fakeSQLRow{row, row}}
			store := newCharacterSelectionIdentityStore(t, database)
			got, found, err := repository.LoadCharacterMirrorStats(context.Background(), store, "19", keys...)
			if err != nil || !found || got.AccountID != "account-19" || got.Name != "name" || got.Level != 90 || !got.CreatedAt.Equal(stamp) || !got.UpdatedAt.IsZero() {
				t.Fatal(got, found, err)
			}
			if len(got.Stats) != len(dedup) {
				t.Fatal(got.Stats)
			}
			// Full Load populates every mirror key even when its SQL column is NULL.
			var full repository.CharacterRecord
			mergeCharacterMirrorStats(&full, make([]sql.NullInt64, len(mysqlCharacterStatColumns)))
			if !reflect.DeepEqual(got.Stats, repository.SelectCharacterMirrorStats(full, dedup...).Stats) {
				t.Fatal("NULL fallback mismatch", got.Stats)
			}
			for k := range got.Stats {
				got.Stats[k] = 999
			}
			next, _, err := store.LoadCharacterMirrorStats(context.Background(), "19", keys...)
			if err != nil || !reflect.DeepEqual(next.Stats, repository.SelectCharacterMirrorStats(full, dedup...).Stats) {
				t.Fatal("not fresh", next, err)
			}
			if len(database.execs) != 2 {
				t.Fatal(database.execs)
			}
			for _, call := range database.execs {
				if strings.Contains(call.Query, "JOIN") || strings.Contains(call.Query, "dnf_character_stats") || strings.Contains(call.Query, "FOR UPDATE") || len(call.Args) != 1 || call.Args[0] != "19" {
					t.Fatal(call)
				}
				if strings.Count(call.Query, "`gold`") > 1 {
					t.Fatal("duplicate column", call.Query)
				}
			}
		})
	}
}
func TestWave34Batch3MirrorFallbacks(t *testing.T) {
	for _, mode := range []string{"locked", "tracked", "unknown", "legacy", "legacy-base"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv(mysqlCharacterMirrorStatsAuthoritativeEnv, "on")
			keys := []string{"town_id"}
			rows, sets := ownershipCharacterResult("19")
			if mode == "unknown" {
				keys = []string{"honor_expert_level"}
			}
			if mode == "legacy" {
				t.Setenv(mysqlCharacterMirrorStatsAuthoritativeEnv, "off")
				sets[0].rows = append(sets[0].rows, fakeSQLRow{values: []any{"town_id", int64(123)}})
			}
			if mode == "legacy-base" {
				t.Setenv(mysqlCharacterMirrorStatsAuthoritativeEnv, "off")
				keys = nil
				rows = []fakeSQLRow{wave34MirrorRow(nil, false)}
				sets = nil
			}
			database := &fakeSQLDB{rows: rows, rowsets: sets}
			store := newCharacterSelectionIdentityStore(t, database)
			store.router.lockReads = mode == "locked"
			store.trackStatChanges = mode == "tracked"
			got, found, err := store.LoadCharacterMirrorStats(context.Background(), "19", keys...)
			if err != nil || !found {
				t.Fatal(found, err)
			}
			if mode == "legacy-base" {
				if len(database.execs) != 1 {
					t.Fatal(database.execs)
				}
				return
			}
			if len(database.execs) != 6 {
				t.Fatalf("full queries=%d", len(database.execs))
			}
			if mode == "legacy" && got.Stats["town_id"] != 123 {
				t.Fatal("shadow override lost", got)
			}
			if mode == "unknown" && got.Stats["honor_expert_level"] != 7 {
				t.Fatal(got)
			}
			if mode == "locked" {
				for _, call := range database.execs {
					if !strings.HasSuffix(call.Query, "FOR UPDATE") {
						t.Fatal(call)
					}
				}
			}
			if mode == "tracked" {
				if store.loadedSnapshot == nil {
					t.Fatal("snapshot missing")
				}
				got.Stats["town_id"] = 999
				if store.loadedSnapshot.Stats["town_id"] == 999 {
					t.Fatal("snapshot aliased")
				}
			}
		})
	}
}
func TestWave34Batch3MirrorFailure(t *testing.T) {
	sentinel := errors.New("database error")
	for _, want := range []error{sql.ErrNoRows, sentinel} {
		database := &fakeSQLDB{rows: []fakeSQLRow{{err: want}}}
		store := newCharacterSelectionIdentityStore(t, database)
		_, found, err := store.LoadCharacterMirrorStats(context.Background(), "19", "gold")
		if found || (want == sql.ErrNoRows && err != nil) || (want == sentinel && err != sentinel) {
			t.Fatal(found, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, _, err = store.LoadCharacterMirrorStats(ctx, "19", "gold")
		if err != context.Canceled || len(database.execs) != 1 {
			t.Fatal(err, database.execs)
		}
	}
	// Arbitrary keys cannot become SQL identifiers; they take the full fallback.
	database := &fakeSQLDB{}
	store := newCharacterSelectionIdentityStore(t, database)
	_, _, _ = store.LoadCharacterMirrorStats(context.Background(), "19", "gold` FROM secrets --")
	if strings.Contains(database.execs[0].Query, "secrets") {
		t.Fatal(database.execs)
	}
}

type wave34FullCharacterAdapter struct {
	repository.CharacterRepository
	row   repository.CharacterRecord
	calls int
	err   error
}

func (s *wave34FullCharacterAdapter) Load(context.Context, string) (repository.CharacterRecord, bool, error) {
	s.calls++
	return s.row, s.err == nil, s.err
}
func TestWave34Batch3MirrorMemoryAndFallbackIsolation(t *testing.T) {
	ctx := context.Background()
	record := repository.CharacterRecord{CharacterID: "19", AccountID: "a", Name: "n", Level: 55, Stats: map[string]int64{"gold": 42, "unknown": 7}}
	memoryStore := memory.NewMemoryGroup().Character
	if err := memoryStore.Save(ctx, record); err != nil {
		t.Fatal(err)
	}
	full := &wave34FullCharacterAdapter{row: record}
	for _, store := range []repository.CharacterRepository{memoryStore, full} {
		got, found, err := repository.LoadCharacterMirrorStats(ctx, store, "19", "gold", "gold", "", "missing")
		if err != nil || !found || len(got.Stats) != 1 || got.Stats["gold"] != 42 {
			t.Fatal(got, found, err)
		}
		got.Stats["gold"] = 999
		again, _, _ := repository.LoadCharacterMirrorStats(ctx, store, "19", "gold")
		if again.Stats["gold"] != 42 {
			t.Fatal("alias", again)
		}
		empty, _, _ := repository.LoadCharacterMirrorStats(ctx, store, "19")
		if empty.Stats != nil || empty.Name != "n" {
			t.Fatal(empty)
		}
	}
	if full.calls != 3 {
		t.Fatal(full.calls)
	}
	if _, found, err := repository.LoadCharacterMirrorStats(ctx, memoryStore, "missing", "gold"); found || err != nil {
		t.Fatal(found, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := repository.LoadCharacterMirrorStats(cancelled, memoryStore, "19"); err != context.Canceled {
		t.Fatal(err)
	}
	for _, keys := range [][]string{nil, {""}, {"gold"}} {
		if n := testing.AllocsPerRun(100, func() { _ = repository.CharacterMirrorStatKeys(keys) }); n != 0 {
			t.Fatal("small dedup allocated", n)
		}
	}
	keys := []string{"gold", "", "town_id", "gold"}
	if got := repository.CharacterMirrorStatKeys(keys); !reflect.DeepEqual(got, []string{"gold", "town_id"}) || keys[1] != "" {
		t.Fatal(got, keys)
	}
	full.err = errors.New("adapter error")
	if _, _, err := repository.LoadCharacterMirrorStats(ctx, full, "19"); err != full.err {
		t.Fatal(err)
	}
}

var wave34MirrorSink repository.CharacterMirrorStats

func BenchmarkWave34Batch3CharacterMirrorStats(b *testing.B) {
	ctx := context.Background()
	keys := []string{"town_id", "gold"}
	fullRows, fullSets := ownershipCharacterResult("19")
	fullSets[0].rows = wave3StatsFixture(400)
	narrowRows := []fakeSQLRow{wave34MirrorRow(keys, false)}
	for _, narrow := range []bool{false, true} {
		name := "full-400-extra"
		if narrow {
			name = "narrow-2-mirror"
		}
		b.Run(name, func(b *testing.B) {
			database := &fakeSQLDB{}
			store := &mysqlCharStore{mysqlStoreBase: mysqlStoreBase{router: mysqlRouter{db: database, readDBs: []string{"dnf_s1_r1"}, tablePrefix: "dnf", env: mysqlStoreEnvironment{captured: true, mirrorStatsAuthoritative: true}, sqlTemplates: &mysqlSQLTemplates{}}}}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				database.execs = database.execs[:0]
				if narrow {
					database.rows = narrowRows
					database.rowsets = nil
					var err error
					wave34MirrorSink, _, err = store.LoadCharacterMirrorStats(ctx, "19", keys...)
					if err != nil {
						b.Fatal(err)
					}
				} else {
					database.rows = fullRows
					database.rowsets = fullSets
					record, found, err := store.Load(ctx, "19")
					if err != nil || !found {
						b.Fatal(err, found)
					}
					wave34MirrorSink = repository.SelectCharacterMirrorStats(record, keys...)
				}
			}
			b.StopTimer()
			b.ReportMetric(float64(len(database.execs)), "queries/op")
			if narrow {
				b.ReportMetric(1, "rows/op")
			} else {
				b.ReportMetric(405, "rows/op")
			}
		})
	}
}
