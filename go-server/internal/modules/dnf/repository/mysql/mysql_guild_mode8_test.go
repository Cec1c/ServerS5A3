package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"
	"testing"

	r "longheng.io/server/internal/modules/dnf/repository"
)

// Reuse the transaction-counting driver and supply rows for one guild actor.
type guildMode8Connector struct{ reviewBuffSQLConnector }

func (c guildMode8Connector) Connect(context.Context) (driver.Conn, error) {
	return guildMode8Conn{reviewBuffSQLConn{c.s}}, nil
}

type guildMode8Conn struct{ reviewBuffSQLConn }

func (c guildMode8Conn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.s.base.queries = append(c.s.base.queries, q)
	base := []driver.Value{"17", "account", int64(1), "guildmate", "14", int64(90)}
	var row []driver.Value
	switch {
	case strings.Contains(q, "s.stat_key IN ("):
		row = append(base, nil, nil, "skill_tree_expanded", int64(1))
	case strings.Contains(q, "dnf_character_location"):
		// A full actor with a roster header but no equipment/list children.
		row = append(base, make([]driver.Value, len(mysqlCharacterStatColumns)+2+4+1+mysqlCharacterRosterColumnCount)...)
		row[6+len(mysqlCharacterStatColumns)+2+4] = "17"
	case strings.HasPrefix(q, "SELECT character_id, account_id, slot, name, job, level"):
		row = append(base, int64(33), nil, nil)
	case strings.HasPrefix(q, "SELECT stat_key, stat_value"):
		row = []driver.Value{"skill_tree_expanded", int64(1)}
	case strings.HasPrefix(q, "SELECT slot, item_id_or_icon"), strings.HasPrefix(q, "SELECT list_name, int_value"):
		return &pairSQLRows{columns: []string{"unused"}}, nil
	default:
		return nil, fmt.Errorf("unexpected guild character query %s", q)
	}
	return &pairSQLRows{columns: make([]string, len(row)), rows: [][]driver.Value{row}}, nil
}

func TestGuildMode8MySQLReadSnapshot(t *testing.T) {
	for _, scenario := range []string{"narrow", "caller_transaction", "mirror_off", "original_full_load"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			state := &reviewBuffSQLState{}
			db := sql.OpenDB(guildMode8Connector{reviewBuffSQLConnector{state}})
			defer db.Close()
			store := &mysqlCharStore{mysqlStoreBase: mysqlStoreBase{router: mysqlRouter{
				db: SQLDBAdapter{DB: db}, tablePrefix: "dnf", readDBs: []string{"guild"}, writeDBs: []string{"guild"},
				env: mysqlStoreEnvironment{captured: true, mirrorStatsAuthoritative: scenario != "mirror_off"},
			}}}
			var caller *sql.Tx
			if scenario == "caller_transaction" {
				var err error
				caller, err = db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
				if err != nil {
					t.Fatal(err)
				}
				defer caller.Rollback()
				store.router.db = newSQLTransactionDB(caller, store.router.db)
			}
			full := func(chars r.CharacterRepository) error {
				c, ok, err := chars.Load(ctx, "17")
				if err == nil && (!ok || c.AccountID != "account" || c.Stats["skill_tree_expanded"] != 1) {
					t.Fatalf("unexpected full character: found=%t account=%q stats=%v", ok, c.AccountID, c.Stats)
				}
				return err
			}
			wantSelects := 2
			var err error
			if scenario == "original_full_load" {
				wantSelects = 4
				err = full(store)
			} else {
				err = store.WithinGuildMode8Read(ctx, func(chars r.CharacterRepository, narrow bool) error {
					if narrow != (scenario != "mirror_off") {
						t.Fatalf("unexpected narrow=%t", narrow)
					}
					if !narrow {
						wantSelects = 4
						return full(chars)
					}
					m, ok, err := r.LoadCharacterMirrorStats(ctx, chars, "17", "grow_type")
					if err != nil || !ok || m.Stats["grow_type"] != 33 {
						t.Fatalf("mirror projection: found=%t stats=%v err=%v", ok, m.Stats, err)
					}
					e, ok, err := r.LoadCharacterExtraStats(ctx, chars, "17", "skill_tree_expanded")
					if err != nil || !ok || e.Stats["skill_tree_expanded"] != 1 {
						t.Fatalf("extra projection: found=%t stats=%v err=%v", ok, e.Stats, err)
					}
					return nil
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			if caller != nil {
				if state.base.commits != 0 || state.base.rollbacks != 0 {
					t.Fatal("guild read ended the caller transaction")
				}
				if err := caller.Commit(); err != nil {
					t.Fatal(err)
				}
			}
			if state.base.begins != 1 || state.base.commits != 1 || state.base.rollbacks != 0 || state.base.writes != 0 ||
				len(state.base.queries) != wantSelects || !state.readOnly || state.isolation != driver.IsolationLevel(sql.LevelRepeatableRead) {
				t.Fatalf("begins=%d commits=%d rollbacks=%d writes=%d readOnly=%t isolation=%d queries=%v",
					state.base.begins, state.base.commits, state.base.rollbacks, state.base.writes, state.readOnly, state.isolation, state.base.queries)
			}
		})
	}
}
