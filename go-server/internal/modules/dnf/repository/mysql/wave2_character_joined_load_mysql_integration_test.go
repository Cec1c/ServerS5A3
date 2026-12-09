//go:build mysql_integration

package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	driver "github.com/go-sql-driver/mysql"
	r "longheng.io/server/internal/modules/dnf/repository"
)

func openWave2DisposableMySQL(t *testing.T, prefix string) (*sql.DB, string, r.DatabasePlan) {
	t.Helper()
	if os.Getenv("DNF_RUNTIME_DISPOSABLE_DB") != "1" {
		t.Fatal("requires disposable database (DNF_RUNTIME_DISPOSABLE_DB=1)")
	}
	cfg, err := driver.ParseDSN(os.Getenv("DNFBRIDGE_PLAYER_TEST_DSN"))
	if err != nil || cfg.Net != "tcp" || cfg.DBName != "" {
		t.Fatal("requires isolated DSN")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || host != "127.0.0.1" {
		t.Fatal("requires loopback")
	}
	cfg.ParseTime = true
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dbName := fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	t.Cleanup(func() { _, _ = db.Exec("DROP DATABASE IF EXISTS `" + dbName + "`") })
	plan := r.DatabasePlan{ReadDatabases: []string{dbName}, WriteDatabases: []string{dbName}}
	if err := EnsureMySQLSchema(ctx, db, SchemaOptions{AutoCreate: true, CreateDatabases: true, DatabasePlan: plan}); err != nil {
		t.Fatal(err)
	}
	return db, dbName, plan
}

func TestWave2CharacterJoinedLoadQuestNoSortAndPresenceOnDisposableMariaDB(t *testing.T) {
	db, dbName, plan := openWave2DisposableMySQL(t, "wave2_opt")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// Seed 3 characters:
	// - "1001": full character with location, non-zero roster, equips, lists, extra stats + shadow stat row
	// - "1002": minimal character with NO location row and NO roster row
	// - "1003": character with ALL-ZERO roster row + non-empty equips & lists (tests r.character_id IS NOT NULL)
	seedGroup, err := NewMySQLGroup(SQLDBAdapter{DB: db}, MySQLGroupOptions{DatabasePlan: plan})
	if err != nil {
		t.Fatal(err)
	}

	fullChar := r.CharacterRecord{
		CharacterID: "1001",
		AccountID:   "acc-w2",
		Slot:        1,
		Name:        "Wave2Full",
		Job:         "1",
		Level:       90,
		Stats: map[string]int64{
			"gold":        123456,
			"grow_type":   2,
			"custom_flag": 77,
		},
		Location: r.CharacterLocation{
			ChannelID: 12,
			TownID:    38,
			DungeonID: 700,
			RoomID:    "room-alpha",
		},
		Roster: r.CharacterRoster{
			Header: r.CharacterRosterHeader{UnkA: 3, TotalOrSlotLimit: 16, RosterState: 2},
			Entry: r.CharacterRosterEntry{
				ByteA:         5,
				PackedJobGrow: 17,
				ObjectID:      9001,
				EquipSummary: []r.CharacterRosterEquipSummary{
					{Slot: 1, ItemIDOrIcon: 10001, RawEntry: []byte{1, 2, 3, 4}, PackedFlags: 9},
				},
				LinkedIDBlock: []int64{11, 22},
				Flags:         []int64{1, 0, 1},
			},
		},
	}
	if err := seedGroup.Character.Save(ctx, fullChar); err != nil {
		t.Fatal(err)
	}
	// Inject a legacy shadow mirror row for grow_type in dnf_character_stats to verify shadowStats & mirrorAuthoritative!
	if _, err := db.ExecContext(ctx, "INSERT INTO `"+dbName+"`.`dnf_character_stats` (character_id, stat_key, stat_value) VALUES (?, 'grow_type', 0)", "1001"); err != nil {
		t.Fatal(err)
	}

	minimalChar := r.CharacterRecord{
		CharacterID: "1002",
		AccountID:   "acc-w2",
		Slot:        2,
		Name:        "Wave2Minimal",
		Job:         "2",
		Level:       15,
		Stats:       map[string]int64{"gold": 50},
	}
	if err := seedGroup.Character.Save(ctx, minimalChar); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM `"+dbName+"`.`dnf_character_locations` WHERE character_id = ?", "1002"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM `"+dbName+"`.`dnf_character_rosters` WHERE character_id = ?", "1002"); err != nil {
		t.Fatal(err)
	}

	zeroRosterChar := r.CharacterRecord{
		CharacterID: "1003",
		AccountID:   "acc-w2",
		Slot:        3,
		Name:        "Wave2ZeroRoster",
		Job:         "3",
		Level:       50,
		Stats:       map[string]int64{"gold": 99},
	}
	if err := seedGroup.Character.Save(ctx, zeroRosterChar); err != nil {
		t.Fatal(err)
	}
	// Insert an all-zero row into dnf_character_rosters plus equips & lists!
	if _, err := db.ExecContext(ctx, "INSERT INTO `"+dbName+"`.`dnf_character_rosters` (character_id) VALUES (?)", "1003"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO `"+dbName+"`.`dnf_character_roster_equipment` (character_id, ordinal, slot, item_id_or_icon, raw_entry, packed_flags, optional_id_or_expire, aux_value, aux_flag) VALUES (?, 0, 2, 20002, ?, 1, 0, 0, 0)", "1003", []byte{9, 8}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO `"+dbName+"`.`dnf_character_roster_lists` (character_id, list_name, ordinal, int_value) VALUES (?, 'flags', 0, 42)", "1003"); err != nil {
		t.Fatal(err)
	}

	// --- W2-3 Equivalence + Query Count Verification ---
	t.Run("W2-3_joined_read_matches_legacy_locked_and_reduces_queries", func(t *testing.T) {
		for _, charID := range []string{"1001", "1002", "1003"} {
			for _, authMode := range []string{"on", "off"} {
				t.Setenv(mysqlCharacterMirrorStatsAuthoritativeEnv, authMode)

				unlockedStore := &mysqlCharStore{
					mysqlStoreBase: mysqlStoreBase{
						router: mysqlRouter{
							db:          SQLDBAdapter{DB: db},
							readDBs:     []string{dbName},
							writeDBs:    []string{dbName},
							tablePrefix: "dnf",
							now:         time.Now,
						},
					},
					trackStatChanges: true,
				}
				gotJoined, foundJoined, err := unlockedStore.Load(ctx, charID)
				if err != nil || !foundJoined {
					t.Fatalf("joined Load(%s, auth=%s): found=%v err=%v", charID, authMode, foundJoined, err)
				}

				// Compare with locked legacy path in a real tx!
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				lockedStore := &mysqlCharStore{
					mysqlStoreBase: mysqlStoreBase{
						router: mysqlRouter{
							db:          newSQLTransactionDB(tx, SQLDBAdapter{DB: db}),
							readDBs:     []string{dbName},
							writeDBs:    []string{dbName},
							tablePrefix: "dnf",
							lockReads:   true,
							now:         time.Now,
						},
					},
					trackStatChanges: true,
				}
				gotLocked, foundLocked, err := lockedStore.Load(ctx, charID)
				_ = tx.Rollback()
				if err != nil || !foundLocked {
					t.Fatalf("locked Load(%s, auth=%s): found=%v err=%v", charID, authMode, foundLocked, err)
				}

				if !reflect.DeepEqual(gotJoined, gotLocked) {
					t.Fatalf("joined vs locked mismatch for %s (auth=%s):\njoined=%+v\nlocked=%+v", charID, authMode, gotJoined, gotLocked)
				}
				// Verify shadowStats tracking matches identically for char 1001!
				if (unlockedStore.loadedSnapshot == nil) != (lockedStore.loadedSnapshot == nil) {
					t.Fatalf("shadowStats loadedSnapshot mismatch for %s (auth=%s): joinedNil=%v lockedNil=%v",
						charID, authMode, unlockedStore.loadedSnapshot == nil, lockedStore.loadedSnapshot == nil)
				}
			}
		}

		// Verify SQL count & round-trip A/B on real MariaDB 11.8.8!
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		readQuestions := func() int64 {
			var name string
			var val int64
			if err := conn.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Questions'").Scan(&name, &val); err != nil {
				t.Fatal(err)
			}
			return val
		}
		singlePool, err := sql.Open("mysql", func() string {
			c, _ := driver.ParseDSN(os.Getenv("DNFBRIDGE_PLAYER_TEST_DSN"))
			c.ParseTime = true
			return c.FormatDSN()
		}())
		if err != nil {
			t.Fatal(err)
		}
		defer singlePool.Close()
		singlePool.SetMaxOpenConns(1)
		singlePool.SetMaxIdleConns(1)

		// SELECT count remains the original 4/2/6 acceptance criterion. Count
		// transaction controls separately instead of calling Questions SELECTs.
		readPoolCounters := func() map[string]int64 {
			rows, err := singlePool.QueryContext(ctx, "SHOW SESSION STATUS WHERE Variable_name IN ('Questions','Com_select','Com_begin','Com_commit','Com_rollback','Com_set_option','Com_stmt_prepare','Com_stmt_execute','Com_stmt_close')")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			result := map[string]int64{}
			for rows.Next() {
				var k string
				var v int64
				if err := rows.Scan(&k, &v); err != nil {
					t.Fatal(err)
				}
				result[k] = v
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			return result
		}
		measure := func(label string, before, after map[string]int64, iters int64, wantControls int64) int64 {
			delta := map[string]int64{}
			for k, v := range after {
				n := v - before[k]
				if k == "Questions" {
					n--
				}
				if n%iters != 0 {
					t.Fatalf("%s counter %s not divisible: %d", label, k, n)
				}
				delta[k] = n / iters
			}
			selects := delta["Com_select"]
			controls := delta["Questions"] - selects
			t.Logf("W2-3 %s per Load: SELECT=%d transaction_controls=%d total_SQL=%d begin=%d commit=%d rollback=%d set_option=%d stmt_prepare=%d stmt_execute=%d stmt_close=%d response_commands=%d", label, selects, controls, delta["Questions"], delta["Com_begin"], delta["Com_commit"], delta["Com_rollback"], delta["Com_set_option"], delta["Com_stmt_prepare"], delta["Com_stmt_execute"], delta["Com_stmt_close"], delta["Questions"]+delta["Com_stmt_prepare"])
			if controls != wantControls {
				t.Fatalf("%s controls=%d want=%d", label, controls, wantControls)
			}
			wantBoundary := int64(0)
			if wantControls != 0 {
				wantBoundary = 1
			}
			if delta["Com_begin"] != wantBoundary || delta["Com_commit"] != wantBoundary || delta["Com_set_option"] != wantBoundary || delta["Com_rollback"] != 0 {
				t.Fatalf("%s unexpected controls: %v", label, delta)
			}
			return selects
		}
		_ = readQuestions()

		joinedStore := &mysqlCharStore{mysqlStoreBase: mysqlStoreBase{router: mysqlRouter{
			db: SQLDBAdapter{DB: singlePool}, readDBs: []string{dbName}, writeDBs: []string{dbName}, tablePrefix: "dnf", now: time.Now,
		}}}
		// Warmup
		if _, _, err := joinedStore.Load(ctx, "1001"); err != nil {
			t.Fatal(err)
		}

		qBeforeFull := readPoolCounters()
		t0 := time.Now()
		const iters = 100
		for i := 0; i < iters; i++ {
			if _, _, err := joinedStore.Load(ctx, "1001"); err != nil {
				t.Fatal(err)
			}
		}
		joinedFullDur := time.Since(t0)
		// The SHOW probe is excluded by measure.
		joinedFullSQLs := measure("joined_full", qBeforeFull, readPoolCounters(), iters, 3)

		qBeforeMin := readPoolCounters()
		for i := 0; i < iters; i++ {
			if _, _, err := joinedStore.Load(ctx, "1002"); err != nil {
				t.Fatal(err)
			}
		}
		joinedMinSQLs := measure("joined_minimal", qBeforeMin, readPoolCounters(), iters, 3)

		// Compare against legacy 6-SQL sequence on the exact same connection
		legacyLoad := func(charID string) error {
			table, _ := joinedStore.router.readTable(mysqlCharTable, charID)
			var rec r.CharacterRecord
			var createdAt, updatedAt sql.NullTime
			ms := make([]sql.NullInt64, len(mysqlCharacterStatColumns))
			dest := []any{&rec.CharacterID, &rec.AccountID, &rec.Slot, &rec.Name, &rec.Job, &rec.Level}
			for i := range ms {
				dest = append(dest, &ms[i])
			}
			dest = append(dest, &createdAt, &updatedAt)
			if err := singlePool.QueryRowContext(ctx, "SELECT character_id, account_id, slot, name, job, level, "+mysqlCharacterStatSelectList()+", created_at, updated_at FROM "+table+" WHERE character_id = ?", charID).Scan(dest...); err != nil {
				return err
			}
			return loadCharacterSupplement(ctx, joinedStore.router, charID, &rec)
		}
		qBeforeLeg := readPoolCounters()
		t1 := time.Now()
		for i := 0; i < iters; i++ {
			if err := legacyLoad("1001"); err != nil {
				t.Fatal(err)
			}
		}
		legacyFullDur := time.Since(t1)
		legacyFullSQLs := measure("legacy_full", qBeforeLeg, readPoolCounters(), iters, 0)

		t.Logf("W2-3 MariaDB A/B (%d iters): joined_full=%d SELECTs (%s) vs legacy_full=%d SELECTs (%s); joined_minimal=%d SELECTs",
			iters, joinedFullSQLs, joinedFullDur, legacyFullSQLs, legacyFullDur, joinedMinSQLs)
		if joinedFullSQLs != 4 {
			t.Fatalf("expected 4 SELECTs per joined full Character.Load, got %d", joinedFullSQLs)
		}
		if joinedMinSQLs != 2 {
			t.Fatalf("expected 2 SELECTs per joined minimal Character.Load, got %d", joinedMinSQLs)
		}
		if legacyFullSQLs != 6 {
			t.Fatalf("expected 6 SELECTs per legacy full Character.Load, got %d", legacyFullSQLs)
		}
	})

	// --- W2-5 EXPLAIN + Fixed-Conn Sort_% = 0 Verification ---
	t.Run("W2-5_quest_active_planning_eliminates_filesort_and_sort_rows", func(t *testing.T) {
		qrec := r.QuestRecord{
			CharacterID: "1001",
			UpdatedAt:   time.Now().UTC(),
			States:      map[int64]r.QuestState{},
			Progress:    map[int64]r.QuestState{},
		}
		for i := int64(1); i <= 100; i++ {
			st := "completed"
			if i%10 == 0 {
				st = "active"
			} else if i%15 == 0 {
				st = "in_progress"
			}
			qrec.States[i] = r.QuestState{Status: st, ProgressValue: i, UpdatedAt: qrec.UpdatedAt}
		}
		if err := seedGroup.Quest.Save(ctx, qrec); err != nil {
			t.Fatal(err)
		}

		table := "`" + dbName + "`.`dnf_quest_states`"
		unlockedSQL := "SELECT quest_id, status FROM " + table + " WHERE character_id = ? AND state_group IN ('states', 'progress') AND " + activeQuestStatusSQL
		rows, err := db.QueryContext(ctx, "EXPLAIN "+unlockedSQL, "1001")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		cols, _ := rows.Columns()
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		var extras []string
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			extras = append(extras, vals[len(vals)-1].String)
		}
		joinedExtra := strings.Join(extras, "; ")
		t.Logf("W2-5 EXPLAIN unlocked Extra=%q", joinedExtra)
		if strings.Contains(strings.ToLower(joinedExtra), "filesort") {
			t.Fatalf("unlocked LoadQuestActivePlanning still triggers filesort: %s", joinedExtra)
		}

		singlePool, err := sql.Open("mysql", func() string {
			c, _ := driver.ParseDSN(os.Getenv("DNFBRIDGE_PLAYER_TEST_DSN"))
			c.ParseTime = true
			return c.FormatDSN()
		}())
		if err != nil {
			t.Fatal(err)
		}
		defer singlePool.Close()
		singlePool.SetMaxOpenConns(1)
		singlePool.SetMaxIdleConns(1)

		readSortStats := func() (int64, int64, int64) {
			srows, err := singlePool.QueryContext(ctx, "SHOW SESSION STATUS LIKE 'Sort_%'")
			if err != nil {
				t.Fatal(err)
			}
			defer srows.Close()
			var sortRows, sortScan, sortRange int64
			for srows.Next() {
				var k string
				var v int64
				if err := srows.Scan(&k, &v); err != nil {
					t.Fatal(err)
				}
				switch k {
				case "Sort_rows":
					sortRows = v
				case "Sort_scan":
					sortScan = v
				case "Sort_range":
					sortRange = v
				}
			}
			return sortRows, sortScan, sortRange
		}

		qStore := &mysqlQuestStore{mysqlStoreBase: mysqlStoreBase{router: mysqlRouter{
			db: SQLDBAdapter{DB: singlePool}, readDBs: []string{dbName}, writeDBs: []string{dbName}, tablePrefix: "dnf", now: time.Now,
		}}}
		r0, s0, g0 := readSortStats()
		for i := 0; i < 20; i++ {
			got, found, err := qStore.LoadQuestActivePlanning(ctx, "1001")
			if err != nil || !found || len(got.States) == 0 {
				t.Fatalf("LoadQuestActivePlanning: found=%v states=%d err=%v", found, len(got.States), err)
			}
		}
		r1, s1, g1 := readSortStats()
		t.Logf("W2-5 fixed-conn Sort delta (20 calls): Sort_rows=%d Sort_scan=%d Sort_range=%d", r1-r0, s1-s0, g1-g0)
		if r1-r0 != 0 || s1-s0 != 0 || g1-g0 != 0 {
			t.Fatalf("expected zero Sort_* delta on unlocked LoadQuestActivePlanning, got rows=%d scan=%d range=%d", r1-r0, s1-s0, g1-g0)
		}
	})

	// --- W2-1 Real MariaDB WithinGuildPresence Verification ---
	t.Run("W2-1_WithinGuildPresence_narrow_check_and_delete_flag_rejection", func(t *testing.T) {
		uow := &mysqlGuildUnitOfWork{router: mysqlRouter{
			db: SQLDBAdapter{DB: db}, readDBs: []string{dbName}, writeDBs: []string{dbName}, tablePrefix: "dnf", now: time.Now,
		}}
		called := false
		if err := uow.WithinGuildPresence(ctx, r.GuildOwner{CharacterID: "1001", AccountID: "acc-w2"}, func(tx r.Group) error {
			called = true
			id, found, err := r.LoadCharacterIdentity(ctx, tx.Character, "1001")
			if err != nil || !found || id.AccountID != "acc-w2" {
				return fmt.Errorf("unexpected identity: %+v found=%v err=%v", id, found, err)
			}
			return nil
		}); err != nil || !called {
			t.Fatalf("WithinGuildPresence valid owner failed: called=%v err=%v", called, err)
		}
		if _, err := db.ExecContext(ctx, "UPDATE `"+dbName+"`.`dnf_characters` SET delete_flag = 1 WHERE character_id = ?", "1002"); err != nil {
			t.Fatal(err)
		}
		if err := uow.WithinGuildPresence(ctx, r.GuildOwner{CharacterID: "1002", AccountID: "acc-w2"}, func(tx r.Group) error {
			t.Fatal("deleted character must not enter callback")
			return nil
		}); !errors.Is(err, r.ErrGuildTransaction) {
			t.Fatalf("expected ErrGuildTransaction for deleted character, got %v", err)
		}
	})
}
