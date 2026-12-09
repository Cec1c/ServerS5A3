package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/repository"
)

func TestWave2QuestActivePlanningDropsRedundantOrderByOnlyWhenUnlocked(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	for _, lockReads := range []bool{false, true} {
		name := "unlocked_read"
		if lockReads {
			name = "locked_for_update"
		}
		t.Run(name, func(t *testing.T) {
			db := &fakeSQLDB{
				rows: []fakeSQLRow{{values: []any{"char-1", now}}},
				rowsets: []fakeSQLRows{
					{rows: []fakeSQLRow{
						{values: []any{int64(300), "active"}},
						{values: []any{int64(100), "in_progress"}},
						{values: []any{int64(200), "completed"}},
					}},
					// states group selected rows
					{rows: []fakeSQLRow{
						{values: []any{int64(100), "in_progress", byte(1), int64(2), int64(0), int64(1), now}},
						{values: []any{int64(300), "active", byte(0), int64(0), int64(0), int64(1), now}},
					}},
					// states extras
					{},
					// progress group selected rows
					{},
					// progress extras
					{},
				},
			}
			if lockReads {
				db.rows = append(db.rows, fakeSQLRow{values: []any{"char-1", now}})
			}
			store := &mysqlQuestStore{
				mysqlStoreBase: mysqlStoreBase{
					router: mysqlRouter{
						db:          db,
						readDBs:     []string{"dnf_local"},
						writeDBs:    []string{"dnf_local"},
						tablePrefix: "dnf",
						lockReads:   lockReads,
						now:         time.Now,
					},
				},
			}
			rec, found, err := store.LoadQuestActivePlanning(context.Background(), "char-1")
			if err != nil || !found {
				t.Fatalf("LoadQuestActivePlanning(lockReads=%v): found=%v err=%v", lockReads, found, err)
			}
			if len(db.execs) == 0 {
				t.Fatal("expected SQL queries")
			}
			first := db.execs[0].Query
			if lockReads {
				if !strings.Contains(first, "`dnf_quests`") || !strings.Contains(first, "FOR UPDATE") {
					t.Fatalf("parent must be locked before candidate states: %s", first)
				}
				first = db.execs[1].Query
			}
			hasOrderBy := strings.Contains(first, "ORDER BY quest_id")
			hasForUpdate := strings.Contains(first, "FOR UPDATE")
			if lockReads {
				if !hasOrderBy || !hasForUpdate {
					t.Fatalf("locked query must keep ORDER BY quest_id FOR UPDATE, got: %s", first)
				}
			} else {
				if hasOrderBy || hasForUpdate {
					t.Fatalf("unlocked query must omit redundant ORDER BY quest_id and FOR UPDATE, got: %s", first)
				}
			}
			if len(rec.States) != 2 || rec.States[100].Status != "in_progress" || rec.States[300].Status != "active" {
				t.Fatalf("unexpected quest states loaded: %+v", rec.States)
			}
		})
	}
}

type wave2PresenceDriverState struct {
	mu         sync.Mutex
	queries    []string
	accountID  string
	deleteFlag int64
	found      bool
}

type wave2PresenceDriver struct {
	state *wave2PresenceDriverState
}

func (d *wave2PresenceDriver) Open(string) (driver.Conn, error) {
	return &wave2PresenceConn{state: d.state}, nil
}

type wave2PresenceConn struct {
	state *wave2PresenceDriverState
}

func (c *wave2PresenceConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unused")
}
func (c *wave2PresenceConn) Close() error { return nil }
func (c *wave2PresenceConn) Begin() (driver.Tx, error) {
	return &wave2PresenceTx{}, nil
}
func (c *wave2PresenceConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return &wave2PresenceTx{}, nil
}
func (c *wave2PresenceConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.state.mu.Lock()
	c.state.queries = append(c.state.queries, query)
	c.state.mu.Unlock()
	return driver.RowsAffected(1), nil
}
func (c *wave2PresenceConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.state.mu.Lock()
	c.state.queries = append(c.state.queries, query)
	found := c.state.found
	accountID := c.state.accountID
	deleteFlag := c.state.deleteFlag
	c.state.mu.Unlock()
	switch {
	case strings.Contains(query, "FROM `dnf_local`.`dnf_settings`"):
		return &wave2PresenceRows{cols: []string{"scope", "updated_at"}}, nil
	case strings.Contains(query, "SELECT character_id, account_id, delete_flag FROM `dnf_local`.`dnf_characters`"):
		if !found {
			return &wave2PresenceRows{cols: []string{"character_id", "account_id", "delete_flag"}}, nil
		}
		return &wave2PresenceRows{
			cols: []string{"character_id", "account_id", "delete_flag"},
			rows: [][]driver.Value{{"42", accountID, deleteFlag}},
		}, nil
	case strings.Contains(query, "SELECT character_id, account_id FROM `dnf_local`.`dnf_characters`"):
		if !found {
			return &wave2PresenceRows{cols: []string{"character_id", "account_id"}}, nil
		}
		return &wave2PresenceRows{
			cols: []string{"character_id", "account_id"},
			rows: [][]driver.Value{{"42", accountID}},
		}, nil
	default:
		return &wave2PresenceRows{cols: []string{"v"}}, nil
	}
}

type wave2PresenceTx struct{}

func (*wave2PresenceTx) Commit() error   { return nil }
func (*wave2PresenceTx) Rollback() error { return nil }

type wave2PresenceRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *wave2PresenceRows) Columns() []string { return r.cols }
func (r *wave2PresenceRows) Close() error      { return nil }
func (r *wave2PresenceRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

var (
	wave2PresenceDriverSeqMu sync.Mutex
	wave2PresenceDriverSeq   int
)

func openWave2PresenceTestDB(t *testing.T, state *wave2PresenceDriverState) *sql.DB {
	t.Helper()
	wave2PresenceDriverSeqMu.Lock()
	wave2PresenceDriverSeq++
	name := fmt.Sprintf("wave2_guild_presence_%d", wave2PresenceDriverSeq)
	wave2PresenceDriverSeqMu.Unlock()
	sql.Register(name, &wave2PresenceDriver{state: state})
	db, err := sql.Open(name, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestWave2GuildPresenceNarrowCheckSkipsSupplementTablesAndRejectsDeleted(t *testing.T) {
	for _, tc := range []struct {
		name       string
		accountID  string
		deleteFlag int64
		found      bool
		wantErr    bool
	}{
		{name: "valid_owner", accountID: "acc-1", deleteFlag: 0, found: true, wantErr: false},
		{name: "wrong_account", accountID: "acc-other", deleteFlag: 0, found: true, wantErr: true},
		{name: "deleted_character", accountID: "acc-1", deleteFlag: 1, found: true, wantErr: true},
		{name: "missing_character", found: false, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &wave2PresenceDriverState{
				accountID:  tc.accountID,
				deleteFlag: tc.deleteFlag,
				found:      tc.found,
			}
			rawDB := openWave2PresenceTestDB(t, state)
			uow := &mysqlGuildUnitOfWork{
				router: mysqlRouter{
					db:          SQLDBAdapter{DB: rawDB},
					readDBs:     []string{"dnf_local"},
					writeDBs:    []string{"dnf_local"},
					tablePrefix: "dnf",
					now:         time.Now,
				},
			}
			called := false
			err := uow.WithinGuildPresence(context.Background(), repository.GuildOwner{
				CharacterID: "42",
				AccountID:   "acc-1",
			}, func(tx repository.Group) error {
				called = true
				id, found, idErr := repository.LoadCharacterIdentity(context.Background(), tx.Character, "42")
				if idErr != nil || !found || id.CharacterID != "42" || id.AccountID != "acc-1" {
					t.Fatalf("narrow identity inside WithinGuildPresence failed: id=%+v found=%v err=%v", id, found, idErr)
				}
				return nil
			})
			if tc.wantErr {
				if !errors.Is(err, repository.ErrGuildTransaction) {
					t.Fatalf("expected ErrGuildTransaction, got %v", err)
				}
				if called {
					t.Fatal("apply callback ran despite failed owner/delete check")
				}
			} else {
				if err != nil || !called {
					t.Fatalf("WithinGuildPresence failed: called=%v err=%v", called, err)
				}
			}
			sawLockedNarrow := false
			for _, q := range state.queries {
				if strings.Contains(q, "SELECT character_id, account_id, delete_flag FROM `dnf_local`.`dnf_characters`") && strings.Contains(q, "FOR UPDATE") {
					sawLockedNarrow = true
				}
				for _, forbidden := range []string{"dnf_character_stats", "dnf_character_locations", "dnf_character_roster"} {
					if strings.Contains(q, forbidden) {
						t.Fatalf("WithinGuildPresence unexpectedly queried %s: %s", forbidden, q)
					}
				}
			}
			if !sawLockedNarrow {
				t.Fatalf("expected locked narrow character check query, got: %v", state.queries)
			}
		})
	}
}
