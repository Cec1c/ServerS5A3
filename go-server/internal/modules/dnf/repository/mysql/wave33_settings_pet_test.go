package mysql

import (
	"context"
	"database/sql"
	"fmt"
	r "longheng.io/server/internal/modules/dnf/repository"
	"strings"
	"testing"
)

type joinedSettingsFakeDB struct{ *fakeSQLDB }

func (*joinedSettingsFakeDB) SupportsSettingsJoinedRead() bool { return true }

func TestWave33SettingsSingleJoin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		rows   []fakeSQLRow
		found  bool
		values int
	}{
		{"values", []fakeSQLRow{{values: []any{"s", nil, "k", "v"}}, {values: []any{"s", nil, "K", "V"}}}, true, 2},
		{"empty", []fakeSQLRow{{values: []any{"s", nil, nil, nil}}}, true, 0},
		{"missing", nil, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &fakeSQLDB{rowsets: []fakeSQLRows{{rows: tc.rows}}}
			s := newTestMySQLGroup(t, db).Settings.(*mysqlSettingsStore)
			s.router.db = &joinedSettingsFakeDB{db}
			got, found, err := s.Load(context.Background(), "s")
			if err != nil || found != tc.found || len(got.Values) != tc.values || len(db.execs) != 1 {
				t.Fatalf("got=%+v found=%v err=%v calls=%v", got, found, err, db.execs)
			}
		})
	}
}
func TestWave33EmptyPetSkipsChildren(t *testing.T) {
	db := &fakeSQLDB{rowsets: []fakeSQLRows{{}}}
	router := mysqlRouter{db: db}
	entries, err := loadPetEntries(context.Background(), router, "pets", "extras", "tokens", "c")
	if err != nil || entries != nil || len(db.execs) != 1 {
		t.Fatalf("%v %v %v", entries, err, db.execs)
	}
}

func wave33PetRows(n int) []fakeSQLRow {
	rows := make([]fakeSQLRow, n)
	for i := range rows {
		rows[i] = fakeSQLRow{values: []any{fmt.Sprint(i), uint32(i + 1), int64(100), byte(7), int16(i), "pet", []byte{1, 2}, byte(50), int64(0), byte(0), byte(0), byte(0), int64(1), int64(0), byte(0), []byte{3, 4}}}
	}
	return rows
}
func wave33PetFixture(n int) *fakeSQLDB {
	return &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c", "0", true, nil}}}, rowsets: []fakeSQLRows{{rows: wave33PetRows(n)}, {rows: []fakeSQLRow{{values: []any{"0", "x", "v"}}}}, {rows: []fakeSQLRow{{values: []any{"0", "token", true}}}}, {rows: wave32bItems(1)}, {}}}
}
func TestWave33PetNarrowAndIsolation(t *testing.T) {
	t.Run("artifacts", func(t *testing.T) {
		db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c"}}}, rowsets: []fakeSQLRows{{rows: wave32bItems(1)}, {}}}
		store := newTestMySQLGroup(t, db).Pet
		got, found, err := r.LoadPetArtifacts(nil, store, "c")
		if err != nil || !found || len(got.Artifacts) != 1 || len(db.execs) != 3 {
			t.Fatal(got, err, db.execs)
		}
		for _, q := range db.execs {
			if strings.Contains(q.Query, "pet_entries") || strings.Contains(q.Query, "pet_tokens") {
				t.Fatal(q)
			}
		}
	})
	t.Run("entry-exact", func(t *testing.T) {
		rows := wave33PetRows(1)
		bad := wave33PetRows(1)[0]
		bad.values[0] = "0 "
		rows = append(rows, bad)
		db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c"}}}, rowsets: []fakeSQLRows{{rows: rows}, {rows: []fakeSQLRow{{values: []any{"0", "x", "v"}}, {values: []any{"0 ", "x", "bad"}}}}, {rows: []fakeSQLRow{{values: []any{"0", "t", true}}}}}}
		got, found, err := r.LoadPetEntry(nil, newTestMySQLGroup(t, db).Pet, "c", "0")
		if err != nil || !found || !got.Exists || got.Entry.Extra["x"] != "v" || !got.Entry.AppliedClearTokens["t"] || len(db.execs) != 4 {
			t.Fatal(got, err, db.execs)
		}
		for _, q := range db.execs[1:] {
			if len(q.Args) != 2 || q.Args[1] != "0" || strings.Contains(q.Query, "artifacts") {
				t.Fatal(q)
			}
		}
	})
	t.Run("missing-entry", func(t *testing.T) {
		db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"c"}}}, rowsets: []fakeSQLRows{{}}}
		got, found, err := r.LoadPetEntry(nil, newTestMySQLGroup(t, db).Pet, "c", "x")
		if err != nil || !found || got.Exists || len(db.execs) != 2 {
			t.Fatal(got, err)
		}
	})
	t.Run("missing-parent", func(t *testing.T) {
		db := &fakeSQLDB{}
		_, found, err := r.LoadPetEntry(nil, newTestMySQLGroup(t, db).Pet, "c", "x")
		if err != nil || found || len(db.execs) != 1 {
			t.Fatal(found, err)
		}
	})
	for _, tracked := range []bool{false, true} {
		t.Run(fmt.Sprint("locked-tracked-", tracked), func(t *testing.T) {
			db := wave33PetFixture(2)
			store := newTestMySQLGroup(t, db).Pet.(*mysqlPetStore)
			store.trackGrowthChanges = tracked
			store.router.lockReads = !tracked
			got, found, err := store.LoadPetEntry(nil, "c", "0")
			if err != nil || !found || !got.Exists || len(db.execs) != 6 {
				t.Fatal(got, err, db.execs)
			}
			if tracked {
				got.Entry.Extra["x"] = "bad"
				got.Entry.RawEntry[0] = 99
				got.Entry.AppliedClearTokens["token"] = false
				if store.loadedSnapshot.Entries["0"].Extra["x"] != "v" || store.loadedSnapshot.Entries["0"].RawEntry[0] != 3 || !store.loadedSnapshot.Entries["0"].AppliedClearTokens["token"] {
					t.Fatal("snapshot aliased")
				}
			}
		})
	}
}
func TestWave33SettingsLockedAndFresh(t *testing.T) {
	db := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{"s", nil}}}, rowsets: []fakeSQLRows{{rows: []fakeSQLRow{{values: []any{"k", "v"}}}}}}
	store := newTestMySQLGroup(t, db).Settings.(*mysqlSettingsStore)
	store.router.lockReads = true
	store.cacheLockedReads = true
	first, found, err := store.Load(context.Background(), "s")
	if err != nil || !found || first.Values["k"] != "v" || len(db.execs) != 2 || !strings.Contains(db.execs[0].Query, "FOR UPDATE") {
		t.Fatal(first, err, db.execs)
	}
	first.Values["k"] = "changed"
	again, _, _ := store.Load(context.Background(), "s")
	if again.Values["k"] != "v" || len(db.execs) != 2 {
		t.Fatal("cache changed")
	}
}
func TestWave33EmptyCollections(t *testing.T) {
	db := &fakeSQLDB{}
	if _, err := loadItemStackCollection(context.Background(), db, "items", "extras", "character_id", "c", "slots", true); err != nil || len(db.execs) != 1 {
		t.Fatal(err, db.execs)
	}
	for _, locked := range []bool{false, true} {
		db = &fakeSQLDB{}
		_, err := loadEquipmentEntries(context.Background(), mysqlRouter{db: db, lockReads: locked}, "entries", "extras", "c")
		want := 1
		if locked {
			want = 2
		}
		if err != nil || len(db.execs) != want {
			t.Fatal(err, db.execs)
		}
	}
}
func BenchmarkWave33SettingsSingleJoin(b *testing.B) {
	for _, joined := range []bool{false, true} {
		b.Run(fmt.Sprint(joined), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				db := &fakeSQLDB{}
				store := &mysqlSettingsStore{mysqlStoreBase: mysqlStoreBase{router: mysqlRouter{db: db, readDBs: []string{"dnf"}, tablePrefix: "dnf"}}}
				if joined {
					db.rowsets = []fakeSQLRows{{rows: []fakeSQLRow{{values: []any{"s", nil, "k", "v"}}}}}
					store.router.db = &joinedSettingsFakeDB{db}
					if _, _, err := store.Load(context.Background(), "s"); err != nil {
						b.Fatal(err)
					}
				} else {
					db.rows = []fakeSQLRow{{values: []any{"s", nil}}}
					db.rowsets = []fakeSQLRows{{rows: []fakeSQLRow{{values: []any{"k", "v"}}}}}
					if _, _, err := store.wave33LegacySettingsLoad(context.Background(), "s"); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
func BenchmarkWave33PetLoad(b *testing.B) {
	fixture := wave33PetFixture(30)
	for _, legacy := range []bool{true, false} {
		b.Run(fmt.Sprint(legacy), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				db := &fakeSQLDB{rows: fixture.rows, rowsets: fixture.rowsets}
				store := &mysqlPetStore{mysqlStoreBase: mysqlStoreBase{router: mysqlRouter{db: db, readDBs: []string{"dnf"}, tablePrefix: "dnf"}}}
				var err error
				if legacy {
					_, _, err = store.wave33LegacyPetLoad(context.Background(), "c")
				} else {
					_, _, err = store.Load(context.Background(), "c")
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
func BenchmarkWave33PetArtifactsOnly(b *testing.B) {
	fixture := wave33PetFixture(30)
	for _, narrow := range []bool{false, true} {
		b.Run(fmt.Sprint(narrow), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				db := &fakeSQLDB{rows: fixture.rows, rowsets: fixture.rowsets}
				store := &mysqlPetStore{mysqlStoreBase: mysqlStoreBase{router: mysqlRouter{db: db, readDBs: []string{"dnf"}, tablePrefix: "dnf"}}}
				var err error
				if narrow {
					db.rows = []fakeSQLRow{{values: []any{"c"}}}
					db.rowsets = db.rowsets[3:]
					_, _, err = store.LoadPetArtifacts(nil, "c")
				} else {
					_, _, err = store.wave33LegacyPetLoad(context.Background(), "c")
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func (s *mysqlSettingsStore) wave33LegacySettingsLoad(ctx context.Context, scope string) (r.SettingsRecord, bool, error) {
	var loadGen uint64
	var allowCacheFill bool
	if s.cacheLockedReads && s.router.lockReads {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return r.SettingsRecord{}, false, err
			}
		}
		s.lockedCacheMu.Lock()
		if s.lockedWritesInFlight == 0 {
			if entry, ok := s.lockedCache[scope]; ok {
				s.lockedCacheMu.Unlock()
				return r.CloneSettings(entry.record), entry.found, nil
			}
			loadGen = s.lockedCacheGen
			allowCacheFill = true
		}
		s.lockedCacheMu.Unlock()
	}
	table, err := s.router.readTable(mysqlSettingsTable, scope)
	if err != nil {
		return r.SettingsRecord{}, false, err
	}
	valuesTable, err := s.router.readTable(mysqlSettingValuesTable, scope)
	if err != nil {
		return r.SettingsRecord{}, false, err
	}
	query := s.router.selectQuery("SELECT scope, updated_at FROM " + table + " WHERE scope = ?")
	var record r.SettingsRecord
	var updatedAt sql.NullTime
	err = s.router.db.QueryRowContext(ctx, query, scope).Scan(
		&record.Scope,
		&updatedAt,
	)
	if err != nil {
		ok, scanErr := scanErr(err)
		if scanErr == nil && !ok && allowCacheFill {
			s.lockedCacheMu.Lock()
			if s.lockedWritesInFlight == 0 && s.lockedCacheGen == loadGen {
				if s.lockedCache == nil {
					s.lockedCache = make(map[string]cachedSettingsRecord, 2)
				}
				s.lockedCache[scope] = cachedSettingsRecord{found: false}
			}
			s.lockedCacheMu.Unlock()
		}
		return r.SettingsRecord{}, ok, scanErr
	}
	record.Values, err = loadStringMap(
		ctx,
		s.router.db,
		s.router.selectQuery("SELECT entry_key, entry_value FROM "+valuesTable+" WHERE scope = ? ORDER BY entry_key"),
		scope,
	)
	if err != nil {
		return r.SettingsRecord{}, false, err
	}
	record.UpdatedAt = scanTime(updatedAt)
	if allowCacheFill {
		s.lockedCacheMu.Lock()
		if s.lockedWritesInFlight == 0 && s.lockedCacheGen == loadGen {
			if s.lockedCache == nil {
				s.lockedCache = make(map[string]cachedSettingsRecord, 2)
			}
			s.lockedCache[scope] = cachedSettingsRecord{
				record: r.CloneSettings(record),
				found:  true,
			}
		}
		s.lockedCacheMu.Unlock()
	}
	// The cache owns a clone; this Load owns the returned maps.
	return record, true, nil
}

// Save 保存完整 DNF 设置记录到 MySQL。
func (s *mysqlPetStore) wave33LegacyPetLoad(ctx context.Context, characterID string) (r.PetRecord, bool, error) {
	if s.trackGrowthChanges {
		s.loadedSnapshot = nil
	}
	table, err := s.router.readTable(mysqlPetTable, characterID)
	if err != nil {
		return r.PetRecord{}, false, err
	}
	entriesTable, err := s.router.readTable(mysqlPetEntriesTable, characterID)
	if err != nil {
		return r.PetRecord{}, false, err
	}
	extraTable, err := s.router.readTable(mysqlPetExtraTable, characterID)
	if err != nil {
		return r.PetRecord{}, false, err
	}
	tokensTable, err := s.router.readTable(mysqlPetTokensTable, characterID)
	if err != nil {
		return r.PetRecord{}, false, err
	}
	artifactsTable, err := s.router.readTable(mysqlPetArtifactsTable, characterID)
	if err != nil {
		return r.PetRecord{}, false, err
	}
	artifactExtraTable, err := s.router.readTable(mysqlPetArtifactExtraTable, characterID)
	if err != nil {
		return r.PetRecord{}, false, err
	}
	query := s.router.selectQuery("SELECT character_id, equipped_key, town_display, updated_at FROM " + table + " WHERE character_id = ?")
	var record r.PetRecord
	var updatedAt sql.NullTime
	err = s.router.db.QueryRowContext(ctx, query, characterID).Scan(
		&record.CharacterID,
		&record.EquippedKey,
		&record.TownDisplay,
		&updatedAt,
	)
	if err != nil {
		ok, scanErr := scanErr(err)
		return r.PetRecord{}, ok, scanErr
	}
	record.Entries, err = wave33LegacyPetEntries(ctx, s.router, entriesTable, extraTable, tokensTable, characterID)
	if err != nil {
		return r.PetRecord{}, false, err
	}
	record.Artifacts, err = loadItemStackCollection(
		ctx, s.router.db, artifactsTable, artifactExtraTable, "character_id", characterID, "", false,
	)
	if err != nil {
		return r.PetRecord{}, false, err
	}
	record.UpdatedAt = scanTime(updatedAt)
	if s.trackGrowthChanges {
		snapshot := r.ClonePet(record)
		s.loadedSnapshot = &snapshot
	}
	return r.ClonePet(record), true, nil
}

// Save writes the complete creature record.
func wave33LegacyPetEntries(
	ctx context.Context,
	router mysqlRouter,
	entriesTable, extraTable, tokensTable, characterID string,
) (map[string]r.PetEntry, error) {
	query := router.selectQuery("SELECT pet_key, creature_key, item_id, source_list_type, source_slot_index, pet_name, name_raw, satiety, satiety_micros, mode_flag, mode1_field_0a, mode1_field_0b, pet_level, pet_exp, tail_flag, raw_entry FROM " + entriesTable + " WHERE character_id = ? ORDER BY pet_key")
	rows, err := router.db.QueryContext(ctx, query, characterID)
	if err != nil {
		return nil, err
	}
	var entries map[string]r.PetEntry
	for rows.Next() {
		var key string
		var entry r.PetEntry
		var nameRaw, rawEntry []byte
		if err := rows.Scan(
			&key,
			&entry.CreatureKey,
			&entry.ItemID,
			&entry.SourceListType,
			&entry.SourceSlotIndex,
			&entry.Name,
			&nameRaw,
			&entry.Satiety,
			&entry.SatietyMicros,
			&entry.ModeFlag,
			&entry.Mode1Field0A,
			&entry.Mode1Field0B,
			&entry.Level,
			&entry.Exp,
			&entry.TailFlag,
			&rawEntry,
		); err != nil {
			rows.Close()
			return nil, err
		}
		entry.PetKey = key
		entry.NameRaw = append([]byte(nil), nameRaw...)
		entry.RawEntry = append([]byte(nil), rawEntry...)
		if entries == nil {
			entries = make(map[string]r.PetEntry)
		}
		entries[key] = entry
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	extras, err := router.db.QueryContext(
		ctx,
		router.selectQuery("SELECT entry_key, extra_key, extra_value FROM "+extraTable+" WHERE character_id = ? ORDER BY entry_key, extra_key"),
		characterID,
	)
	if err != nil {
		return nil, err
	}
	for extras.Next() {
		var petKey, key, value string
		if err := extras.Scan(&petKey, &key, &value); err != nil {
			extras.Close()
			return nil, err
		}
		entry, ok := entries[petKey]
		if !ok {
			continue
		}
		if entry.Extra == nil {
			entry.Extra = make(map[string]string)
		}
		entry.Extra[key] = value
		entries[petKey] = entry
	}
	if err := extras.Err(); err != nil {
		extras.Close()
		return nil, err
	}
	if err := extras.Close(); err != nil {
		return nil, err
	}

	tokens, err := router.db.QueryContext(
		ctx,
		router.selectQuery("SELECT pet_key, token, applied FROM "+tokensTable+" WHERE character_id = ? ORDER BY pet_key, token_order"),
		characterID,
	)
	if err != nil {
		return nil, err
	}
	defer tokens.Close()
	for tokens.Next() {
		var petKey, token string
		var applied bool
		if err := tokens.Scan(&petKey, &token, &applied); err != nil {
			return nil, err
		}
		entry, ok := entries[petKey]
		if !ok {
			continue
		}
		if entry.AppliedClearTokens == nil {
			entry.AppliedClearTokens = make(map[string]bool)
		}
		entry.AppliedClearTokens[token] = applied
		entry.AppliedClearTokenOrder = append(entry.AppliedClearTokenOrder, token)
		entries[petKey] = entry
	}
	if err := tokens.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}
