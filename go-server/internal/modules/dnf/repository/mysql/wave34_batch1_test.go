package mysql

import (
	"context"
	"errors"
	"fmt"
	"longheng.io/server/internal/modules/dnf/repository"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWave34SQLFamilyParity(t *testing.T) {
	queries := []string{"", "BEGIN", "UPDATE `db`.`dnf_characters` SET x = ?", "INSERT INTO `db`.`dnf_inventory_items` (entry_key) VALUES (?)", "DELETE FROM `db`.`dnf_equipment_entries` WHERE character_id = ?", "SELECT * FROM `db`.`dnf_quests`", "SELECT * FROM dnf_pets", "SELECT * FROM dnf_auction_items", "SELECT * FROM dnf_accounts", "SELECT * FROM dnf_settings", "SELECT SHA2(v.entry_value, 256) FROM dnf_settings s", "SELECT x, SHA2(v.entry_value, 256) FROM dnf_setting_values v", "SELECT SHA2(v.entry_value, 256)", "SELECT 1 INTO output FROM dnf_characters", "INSERT IGNORE INTO dnf_characters (x) VALUES (?)", "UPDATE dnf_characters SET x=(SELECT x FROM dnf_settings)", "DELETE FROM dnf_inventory_items WHERE x IN (SELECT x FROM dnf_settings)", "select * from dnf_characters", "SELECT x FROM\tdnf_characters", "SELECT x FROM \n dnf_characters"}
	for _, q := range queries {
		if got, want := sqlFamily(q), wave34LegacySqlFamily(q); got != want {
			t.Errorf("%q: %+v != %+v", q, got, want)
		}
		if got, want := sqlFamilyPrimaryTable(q), wave34LegacySqlFamilyPrimaryTable(q); got != want {
			t.Errorf("table %q: %q != %q", q, got, want)
		}
	}
	q := buildCharacterUpsertQuery("dnf_characters", true, true)
	if n := testing.AllocsPerRun(100, func() { _ = sqlFamily(q) }); n != 0 {
		t.Fatalf("family allocations=%v", n)
	}
}

type wave34NoopRow struct{}

func (wave34NoopRow) Scan(...any) error { return nil }

type wave34NoopRows struct{}

func (wave34NoopRows) Next() bool        { return false }
func (wave34NoopRows) Scan(...any) error { return nil }
func (wave34NoopRows) Close() error      { return nil }
func (wave34NoopRows) Err() error        { return nil }

func TestWave34ObservationCompletion(t *testing.T) {
	o := &SQLObservation{}
	family := sqlFamily("SELECT * FROM dnf_characters")
	row := &observedSQLRow{SQLRow: wave34NoopRow{}, observer: o, start: time.Now(), family: family, hasFamily: true}
	if n := testing.AllocsPerRun(100, func() { row.done.Store(false); _ = row.Scan() }); n != 0 {
		t.Fatalf("row completion allocations=%v", n)
	}
	rows := &observedSQLRows{SQLRows: wave34NoopRows{}, observer: o, start: time.Now(), family: family, hasFamily: true}
	if n := testing.AllocsPerRun(100, func() { rows.done.Store(false); rows.finish(nil) }); n != 0 {
		t.Fatalf("rows completion allocations=%v", n)
	}
	before := o.families[2][sqlObserveQuery].count.Load()
	rows.finish(nil)
	_ = rows.Close()
	if got := o.families[2][sqlObserveQuery].count.Load(); got != before {
		t.Fatal("duplicate completion", got, before)
	}
	if o.series[0][sqlObserveQuery].nanos.Load() != o.families[2][sqlObserveQuery].nanos.Load() {
		t.Fatal("duration not shared")
	}
	a, b := errors.New("scan"), errors.New("close")
	if joinNonNilErrors(a, nil) != a || joinNonNilErrors(nil, b) != b || joinNonNilErrors(nil, nil) != nil {
		t.Fatal("nil join identity")
	}
	if err := joinNonNilErrors(a, b); !errors.Is(err, a) || !errors.Is(err, b) {
		t.Fatal("lost joined error")
	}
	// The escaping interface wrapper still needs one allocation; family adds none.
	if n := testing.AllocsPerRun(100, func() { wave34RowSink = observedRow(o, 0, time.Now(), wave34NoopRow{}, family) }); n != 1 {
		t.Fatalf("row wrapper allocations=%v, want 1", n)
	}
	if n := testing.AllocsPerRun(100, func() { wave34RowsSink, _ = observedRows(o, 0, time.Now(), wave34NoopRows{}, nil, family) }); n != 1 {
		t.Fatalf("rows wrapper allocations=%v, want 1", n)
	}
}

var wave34RowSink SQLRow
var wave34RowsSink SQLRows

// Mutate every declared field so adding an un-compared record field breaks this test.
func wave34ComparatorParity[T any](t *testing.T, equal func(T, T) bool) {
	t.Helper()
	var zero T
	typ := reflect.TypeOf(zero)
	check := func(a, b T) {
		t.Helper()
		if got, want := equal(a, b), reflect.DeepEqual(a, b); got != want {
			t.Fatalf("%s comparator mismatch: %#v / %#v", typ, a, b)
		}
	}
	check(zero, zero)
	for i := 0; i < typ.NumField(); i++ {
		t.Run(typ.Field(i).Name, func(t *testing.T) {
			v := reflect.New(typ).Elem()
			f := v.Field(i)
			switch f.Kind() {
			case reflect.String:
				f.SetString("value")
			case reflect.Bool:
				f.SetBool(true)
			case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
				f.SetInt(17)
			case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
				f.SetUint(17)
			case reflect.Struct:
				if f.Type() != reflect.TypeOf(time.Time{}) {
					t.Fatalf("unhandled struct %v", f.Type())
				}
				f.Set(reflect.ValueOf(time.Unix(17, 3).UTC()))
			case reflect.Slice:
				f.Set(reflect.MakeSlice(f.Type(), 0, 0))
				check(zero, v.Interface().(T))
				f.Set(reflect.MakeSlice(f.Type(), 1, 1))
				if f.Type().Elem().Kind() == reflect.String {
					f.Index(0).SetString("x")
				} else {
					f.Index(0).SetUint(7)
				}
			case reflect.Map:
				f.Set(reflect.MakeMap(f.Type()))
				check(zero, v.Interface().(T))
				key := reflect.ValueOf("key")
				value := reflect.New(f.Type().Elem()).Elem()
				if value.Kind() == reflect.String {
					value.SetString("v")
				} else {
					value.SetBool(true)
				}
				f.SetMapIndex(key, value)
			default:
				t.Fatalf("unhandled field %v", f.Type())
			}
			changed := v.Interface().(T)
			check(zero, changed)
			check(changed, changed)
		})
	}
}
func TestWave34ComparatorParity(t *testing.T) {
	t.Run("item", func(t *testing.T) { wave34ComparatorParity(t, itemStackEqual) })
	t.Run("equipment", func(t *testing.T) { wave34ComparatorParity(t, equipmentEntryEqual) })
	t.Run("pet", func(t *testing.T) { wave34ComparatorParity(t, petEntryEqual) })
	locA, locB := time.FixedZone("custom", 123), time.FixedZone("custom", 123)
	a, b := time.Unix(1, 2).In(locA), time.Unix(1, 2).In(locB)
	if exactTimeEqual(a, b) != reflect.DeepEqual(a, b) {
		t.Fatal("distinct equivalent locations")
	}
	for _, times := range [][2]time.Time{{time.Now(), time.Now()}, {a, a.UTC()}, {a, a.Add(time.Second)}, {a, a.Round(0)}} {
		if exactTimeEqual(times[0], times[1]) != reflect.DeepEqual(times[0], times[1]) {
			t.Fatal("timestamp parity")
		}
	}
	for _, pair := range [][2]map[string]repository.ItemStack{{nil, {}}, {{"x": {}}, {"y": {}}}, {{"x": {Extra: map[string]string{}}}, {"x": {}}}, {{"x": {Count: 3}}, {"x": {Count: 3}}}} {
		if petArtifactsEqual(pair[0], pair[1]) != reflect.DeepEqual(pair[0], pair[1]) {
			t.Fatal("artifact parity")
		}
	}
	item := repository.ItemStack{Count: 1, RawEntry: []byte{1}, Extra: map[string]string{"a": "b"}}
	if n := testing.AllocsPerRun(100, func() { _ = itemStackEqual(item, item) }); n != 0 {
		t.Fatal("item allocations", n)
	}
}
func TestWave34CharacterUpsertParity(t *testing.T) {
	r := mysqlRouter{sqlTemplates: &mysqlSQLTemplates{}}
	for _, table := range []string{"`db`.`dnf_characters`", "`other`.`custom_characters`"} {
		for _, base := range []bool{false, true} {
			for _, stats := range []bool{false, true} {
				want := wave34LegacyUpsert(table, base, stats)
				for i := 0; i < 2; i++ {
					if got := r.characterUpsertQuery(table, base, stats); got != want {
						t.Fatal("cached upsert SQL drift", base, stats)
					}
				}
				if got := (mysqlRouter{}).characterUpsertQuery(table, base, stats); got != want {
					t.Fatal("uncached upsert SQL drift")
				}
			}
		}
	}
	if n := testing.AllocsPerRun(100, func() { _ = r.characterUpsertQuery("`db`.`dnf_characters`", true, true) }); n != 0 {
		t.Fatal("cached SQL allocations", n)
	}
}

type wave34VersionedDB struct {
	*fakeSQLDB
	version uint64
}

func (d wave34VersionedDB) transactionWriteVersion() (uint64, bool) { return d.version, true }
func TestWave34CharacterSnapshotIsolation(t *testing.T) {
	values := []any{"c", "a", 0, "name", "slayer", 10}
	for range mysqlCharacterStatColumns {
		values = append(values, int64(0))
	}
	values = append(values, nil, nil)
	db := &fakeSQLDB{rows: []fakeSQLRow{{values: values}}}
	store := newTestMySQLGroup(t, db).Character.(*mysqlCharStore)
	store.router.lockReads = true
	store.router.env.experimentalPeak = true
	store.router.db = wave34VersionedDB{db, 0}
	store.trackStatChanges = true
	first, found, err := store.Load(context.Background(), "c")
	if err != nil || !found {
		t.Fatal(found, err)
	}
	if store.loadedSnapshot == nil || len(store.lockedReadCache) != 1 {
		t.Fatal("fresh snapshot/cache missing")
	}
	first.Stats["gold"] = 999
	if store.loadedSnapshot.Stats["gold"] != 0 || store.lockedReadCache["c"].Stats["gold"] != 0 {
		t.Fatal("fresh return aliases snapshot")
	}
	calls := len(db.execs)
	second, found, err := store.Load(context.Background(), "c")
	if err != nil || !found || len(db.execs) != calls {
		t.Fatal("cache miss", found, err)
	}
	second.Stats["gold"] = 1000
	if store.loadedSnapshot.Stats["gold"] != 0 || store.lockedReadCache["c"].Stats["gold"] != 0 {
		t.Fatal("cache return aliases snapshot")
	}
	// SaveFields clears both before any write; unsupported identity cannot retain them.
	if err := store.SaveFields(context.Background(), repository.CharacterRecord{}, repository.CharacterFieldStats); err == nil {
		t.Fatal("invalid save accepted")
	}
	if store.loadedSnapshot != nil || store.lockedReadCache != nil {
		t.Fatal("write retained snapshot")
	}
}
func TestWave34MailEmptyAndOrphans(t *testing.T) {
	for _, shapeCheck := range []bool{false, true} {
		db := &fakeSQLDB{rowsets: []fakeSQLRows{{}, {rows: []fakeSQLRow{{values: []any{"orphan", "k", "v"}}}}, {}, {}}}
		var shape *mailStorageShape
		if shapeCheck {
			shape = &mailStorageShape{}
		}
		mails, err := loadMailsWithShape(context.Background(), mysqlRouter{db: db}, "m", "md", "a", "ae", "c", shape)
		want := 1
		if shapeCheck {
			want = 4
		}
		if err != nil || len(mails) != 0 || len(db.execs) != want {
			t.Fatal("empty mailbox", len(db.execs), want, err)
		}
		if shapeCheck && !shape.nonCanonical {
			t.Fatal("orphan lost")
		}
	}
	db := &fakeSQLDB{rowsets: []fakeSQLRows{{rows: []fakeSQLRow{wave34MailRow("one"), wave34MailRow("two")}}, {}, {}, {}}}
	mails, err := loadMailsWithShape(context.Background(), mysqlRouter{db: db}, "m", "md", "a", "ae", "c", nil)
	if err != nil || len(mails) != 2 || len(db.execs) != 3 {
		t.Fatal("no attachments", len(db.execs), err)
	}
	if mails["one"].MailID != "one" || mails["two"].MailID != "two" {
		t.Fatal("scan record reused without copy")
	}
}
func wave34MailRow(id string) fakeSQLRow {
	return fakeSQLRow{values: []any{id, "s", "sender", "c", "recipient", "title", "body", int64(1), false, false, false, nil, nil}}
}

var wave34FamilySink sqlFamilyObservation
var wave34StringSink string
var wave34KeysSink []string

func BenchmarkWave34SQLObservationFamily(b *testing.B) {
	queries := map[string]string{"upsert": wave34LegacyUpsert("dnf_characters", true, true), "select": "SELECT " + strings.Repeat("stat,", 650) + "level FROM dnf_characters WHERE character_id = ?", "settings": "SELECT SHA2(v.entry_value, 256) FROM dnf_settings s"}
	for name, q := range queries {
		b.Run(name, func(b *testing.B) {
			for _, v := range []struct {
				name string
				f    func(string) sqlFamilyObservation
			}{{"before", wave34LegacySqlFamily}, {"after", sqlFamily}} {
				b.Run(v.name, func(b *testing.B) {
					b.ReportAllocs()
					for i := 0; i < b.N; i++ {
						wave34FamilySink = v.f(q)
					}
				})
			}
		})
	}
	b.Run("row_completion", func(b *testing.B) {
		o := &SQLObservation{}
		r := &observedSQLRow{SQLRow: wave34NoopRow{}, observer: o, start: time.Now(), family: sqlFamily("SELECT * FROM dnf_characters"), hasFamily: true}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			r.done.Store(false)
			_ = r.Scan()
		}
	})
}
func BenchmarkWave34CharacterUpsertQuery(b *testing.B) {
	r := mysqlRouter{sqlTemplates: &mysqlSQLTemplates{}}
	_ = r.characterUpsertQuery("dnf_characters", true, true)
	for _, before := range []bool{true, false} {
		b.Run(fmt.Sprint("before=", before), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if before {
					wave34StringSink = wave34LegacyUpsert("dnf_characters", true, true)
				} else {
					wave34StringSink = r.characterUpsertQuery("dnf_characters", true, true)
				}
			}
		})
	}
}
func BenchmarkWave34ChangedItemKeys(b *testing.B) {
	a := map[string]repository.ItemStack{}
	z := map[string]repository.ItemStack{}
	for i := 0; i < 400; i++ {
		key := fmt.Sprint(i)
		a[key] = repository.ItemStack{ItemID: int64(i), Count: 3, RawEntry: []byte{1, 2}, Extra: map[string]string{"x": "v"}}
		z[key] = repository.ItemStack{ItemID: int64(i), Count: 3, RawEntry: []byte{1, 2}, Extra: map[string]string{"x": "v"}}
	}
	for _, v := range []struct {
		name string
		f    func(map[string]repository.ItemStack, map[string]repository.ItemStack) []string
	}{{"before", wave34LegacyChangedAccountItemKeys}, {"after", changedAccountItemKeys}} {
		b.Run(v.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				wave34KeysSink = v.f(a, z)
			}
		})
	}
}
func BenchmarkWave34ChangedEquipmentEntryKeys(b *testing.B) {
	a := map[string]repository.EquipmentEntry{}
	z := map[string]repository.EquipmentEntry{}
	for i := 0; i < 30; i++ {
		k := fmt.Sprint(i)
		a[k] = repository.EquipmentEntry{ItemID: int64(i), Extra: map[string]string{"k": "v"}}
		z[k] = repository.EquipmentEntry{ItemID: int64(i), Extra: map[string]string{"k": "v"}}
	}
	for _, v := range []struct {
		name string
		f    func(map[string]repository.EquipmentEntry, map[string]repository.EquipmentEntry) []string
	}{{"before", wave34LegacyChangedEquipmentEntryKeys}, {"after", changedEquipmentEntryKeys}} {
		b.Run(v.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				wave34KeysSink = v.f(a, z)
			}
		})
	}
}
func BenchmarkWave34MailLoadEmpty(b *testing.B) {
	for _, before := range []bool{true, false} {
		b.Run(fmt.Sprint("before=", before), func(b *testing.B) {
			db := &fakeSQLDB{}
			r := mysqlRouter{db: db}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				db.execs = db.execs[:0]
				var err error
				if before {
					_, err = wave34LegacyLoadMailsWithShape(context.Background(), r, "m", "md", "a", "ae", "c", nil)
				} else {
					_, err = loadMailsWithShape(context.Background(), r, "m", "md", "a", "ae", "c", nil)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(db.execs)), "queries/op")
		})
	}
}
func BenchmarkWave34SkillLoad(b *testing.B) {
	fixture := fakeSQLRows{}
	for i := 0; i < 100; i++ {
		fixture.rows = append(fixture.rows, fakeSQLRow{values: []any{int64(i), 1, true}})
	}
	for _, before := range []bool{true, false} {
		b.Run(fmt.Sprint("before=", before), func(b *testing.B) {
			db := &fakeSQLDB{}
			store := &mysqlSkillStore{mysqlStoreBase{router: mysqlRouter{db: db, readDBs: []string{"test"}, tablePrefix: "dnf_"}}}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				db.execs = db.execs[:0]
				db.rows = []fakeSQLRow{{values: []any{"c", 100, 10, 10, 2, 10, nil}}}
				db.rowsets = []fakeSQLRows{fixture, {}, {}}
				var record repository.SkillRecord
				var found bool
				var err error
				if before {
					record, found, err = store.wave34LegacyLoad(context.Background(), "c")
				} else {
					record, found, err = store.Load(context.Background(), "c")
				}
				if err != nil || !found || len(record.Skills) != 100 {
					b.Fatal(found, err, len(record.Skills))
				}
			}
			b.ReportMetric(float64(len(db.execs)), "queries/op")
			b.ReportMetric(100, "skill_rows/op")
		})
	}
}

// Same escaping row lifecycle as 22d929e8: a wrapper plus a family slice.
type wave34LegacyObservedRow struct {
	SQLRow
	observer *SQLObservation
	start    time.Time
	once     sync.Once
	family   []sqlFamilyObservation
}

func (r *wave34LegacyObservedRow) Scan(dest ...any) error {
	err := r.SQLRow.Scan(dest...)
	r.once.Do(func() {
		var count int64
		if err == nil {
			count = 1
		}
		r.observer.finish(0, sqlObserveRow, r.start, count, err)
		r.observer.finishFamily(sqlObserveRow, time.Since(r.start), count, r.family[0])
	})
	return err
}
func BenchmarkWave34SQLObservationRow(b *testing.B) {
	o := &SQLObservation{}
	family := sqlFamily("SELECT * FROM dnf_characters")
	for _, before := range []bool{true, false} {
		b.Run(fmt.Sprint("before=", before), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if before {
					wave34RowSink = &wave34LegacyObservedRow{SQLRow: wave34NoopRow{}, observer: o, start: time.Now(), family: []sqlFamilyObservation{family}}
				} else {
					wave34RowSink = observedRow(o, 0, time.Now(), wave34NoopRow{}, family)
				}
				if err := wave34RowSink.Scan(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
func TestWave34MailScanParity(t *testing.T) {
	for _, shapeCheck := range []bool{false, true} {
		fixture := []fakeSQLRows{
			{rows: []fakeSQLRow{wave34MailRow("a"), wave34MailRow("b")}},
			{rows: []fakeSQLRow{{values: []any{"a", "k", "a"}}, {values: []any{"b", "k", "b"}}}},
			{rows: []fakeSQLRow{{values: []any{"a", 0, int64(10), int64(1), false, time.Unix(3, 0), []byte{1}}}, {values: []any{"b", 0, int64(20), int64(2), true, nil, []byte{2}}}}},
			{rows: []fakeSQLRow{{values: []any{"a", 0, "extra", "a"}}, {values: []any{"b", 0, "extra", "b"}}}},
		}
		oldDB, newDB := &fakeSQLDB{rowsets: append([]fakeSQLRows(nil), fixture...)}, &fakeSQLDB{rowsets: append([]fakeSQLRows(nil), fixture...)}
		var oldShape, newShape *mailStorageShape
		if shapeCheck {
			oldShape = &mailStorageShape{}
			newShape = &mailStorageShape{}
		}
		want, e1 := wave34LegacyLoadMailsWithShape(context.Background(), mysqlRouter{db: oldDB}, "m", "md", "a", "ae", "c", oldShape)
		got, e2 := loadMailsWithShape(context.Background(), mysqlRouter{db: newDB}, "m", "md", "a", "ae", "c", newShape)
		if e1 != nil || e2 != nil || !reflect.DeepEqual(want, got) || !reflect.DeepEqual(oldShape, newShape) {
			t.Fatal("mail scan parity", e1, e2, want, got)
		}
	}
	for index := 1; index <= 3; index++ {
		fixture := make([]fakeSQLRows, 4)
		values := []any{"orphan", "k", "v"}
		if index == 2 {
			values = []any{"orphan", 0, int64(10), int64(1), false, nil, []byte{1}}
		}
		if index == 3 {
			values = []any{"orphan", 0, "k", "v"}
		}
		fixture[index].rows = []fakeSQLRow{{values: values}}
		db := &fakeSQLDB{rowsets: fixture}
		shape := &mailStorageShape{}
		if _, err := loadMailsWithShape(context.Background(), mysqlRouter{db: db}, "m", "md", "a", "ae", "c", shape); err != nil || !shape.nonCanonical || len(db.execs) != 4 {
			t.Fatal("orphan detection", index, err)
		}
	}
}
