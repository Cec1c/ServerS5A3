//go:build mysql_integration

package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	r "longheng.io/server/internal/modules/dnf/repository"
)

// This connector delegates every SQL operation to the real MariaDB driver.
// Its only scheduling seam is after the selected result set has been consumed,
// before the next Load statement. The writer uses a separate real connection.
type characterSnapshotProbe struct {
	mu                 sync.Mutex
	queries            []string
	opts               []driver.TxOptions
	commits, rollbacks int
	after              string
	hook               func()
	fail               string
}

func (p *characterSnapshotProbe) query(q string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queries = append(p.queries, q)
	if p.fail != "" && strings.Contains(q, p.fail) {
		return errors.New("snapshot injected query failure")
	}
	return nil
}
func (p *characterSnapshotProbe) consumed(q string) {
	p.mu.Lock()
	var f func()
	if p.hook != nil && strings.Contains(q, p.after) {
		f, p.hook = p.hook, nil
	}
	p.mu.Unlock()
	if f != nil {
		f()
	}
}

type characterSnapshotConnector struct {
	driver.Connector
	probe *characterSnapshotProbe
}

func (c characterSnapshotConnector) Connect(ctx context.Context) (driver.Conn, error) {
	x, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &characterSnapshotConn{Conn: x, p: c.probe}, nil
}

type characterSnapshotConn struct {
	driver.Conn
	p *characterSnapshotProbe
}

func (c *characterSnapshotConn) BeginTx(ctx context.Context, o driver.TxOptions) (driver.Tx, error) {
	c.p.mu.Lock()
	c.p.opts = append(c.p.opts, o)
	fail := c.p.fail == "BEGIN"
	c.p.mu.Unlock()
	if fail {
		return nil, errors.New("snapshot injected begin failure")
	}
	x, e := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, o)
	if e != nil {
		return nil, e
	}
	return characterSnapshotTx{Tx: x, p: c.p}, nil
}
func (c *characterSnapshotConn) QueryContext(ctx context.Context, q string, a []driver.NamedValue) (driver.Rows, error) {
	if e := c.p.query(q); e != nil {
		return nil, e
	}
	x, e := c.Conn.(driver.QueryerContext).QueryContext(ctx, q, a)
	if e != nil {
		return nil, e
	}
	return &characterSnapshotRows{Rows: x, p: c.p, q: q}, nil
}
func (c *characterSnapshotConn) ExecContext(ctx context.Context, q string, a []driver.NamedValue) (driver.Result, error) {
	if e := c.p.query(q); e != nil {
		return nil, e
	}
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, a)
}
func (c *characterSnapshotConn) Ping(ctx context.Context) error {
	return c.Conn.(driver.Pinger).Ping(ctx)
}
func (c *characterSnapshotConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	x, e := c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, q)
	if e != nil {
		return nil, e
	}
	return &characterSnapshotStmt{Stmt: x, p: c.p, q: q}, nil
}

type characterSnapshotStmt struct {
	driver.Stmt
	p *characterSnapshotProbe
	q string
}

func (s *characterSnapshotStmt) QueryContext(ctx context.Context, a []driver.NamedValue) (driver.Rows, error) {
	if e := s.p.query(s.q); e != nil {
		return nil, e
	}
	x, e := s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, a)
	if e != nil {
		return nil, e
	}
	return &characterSnapshotRows{Rows: x, p: s.p, q: s.q}, nil
}
func (s *characterSnapshotStmt) ExecContext(ctx context.Context, a []driver.NamedValue) (driver.Result, error) {
	if e := s.p.query(s.q); e != nil {
		return nil, e
	}
	return s.Stmt.(driver.StmtExecContext).ExecContext(ctx, a)
}

type characterSnapshotRows struct {
	driver.Rows
	p    *characterSnapshotProbe
	q    string
	once sync.Once
}

func (r *characterSnapshotRows) Close() error {
	e := r.Rows.Close()
	r.once.Do(func() { r.p.consumed(r.q) })
	return e
}

type characterSnapshotTx struct {
	driver.Tx
	p *characterSnapshotProbe
}

func (x characterSnapshotTx) Commit() error {
	x.p.mu.Lock()
	x.p.commits++
	fail := x.p.fail == "COMMIT"
	x.p.mu.Unlock()
	if fail {
		_ = x.Tx.Rollback()
		return errors.New("snapshot injected commit failure")
	}
	return x.Tx.Commit()
}
func (x characterSnapshotTx) Rollback() error {
	x.p.mu.Lock()
	x.p.rollbacks++
	x.p.mu.Unlock()
	return x.Tx.Rollback()
}

func characterSnapshotPool(t *testing.T, p *characterSnapshotProbe) *sql.DB {
	t.Helper()
	cfg, e := mysqlDriver.ParseDSN(os.Getenv("DNFBRIDGE_PLAYER_TEST_DSN"))
	if e != nil {
		t.Fatal(e)
	}
	cfg.ParseTime = true
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	// Prove the new boundary does not inherit a weaker session default.
	cfg.Params["tx_isolation"] = "'READ-COMMITTED'"
	c, e := mysqlDriver.NewConnector(cfg)
	if e != nil {
		t.Fatal(e)
	}
	db := sql.OpenDB(characterSnapshotConnector{Connector: c, probe: p})
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}
func characterSnapshotRecord(v int64) r.CharacterRecord {
	return r.CharacterRecord{CharacterID: "snapshot-1", AccountID: "snapshot-test", Slot: 1, Name: fmt.Sprint("version-", v), Job: "1", Level: 90,
		Stats: map[string]int64{"gold": v, "snapshot_version": v}, Location: r.CharacterLocation{TownID: v},
		Roster: r.CharacterRoster{Entry: r.CharacterRosterEntry{ByteA: v, EquipSummary: []r.CharacterRosterEquipSummary{{Slot: 1, ItemIDOrIcon: v}}, Flags: []int64{v}}}}
}
func writeCharacterSnapshot(t *testing.T, ctx context.Context, db *sql.DB, plan r.DatabasePlan, v int64) {
	t.Helper()
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	g, e := NewMySQLGroup(newSQLTransactionDB(tx, SQLDBAdapter{DB: db}), MySQLGroupOptions{DatabasePlan: plan})
	if e != nil {
		t.Fatal(e)
	}
	if e = g.Character.Save(ctx, characterSnapshotRecord(v)); e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
}
func characterSnapshotVersion(g r.CharacterRecord) []int64 {
	v := []int64{g.Stats["gold"], g.Location.TownID, g.Roster.Entry.ByteA, g.Stats["snapshot_version"]}
	for _, e := range g.Roster.Entry.EquipSummary {
		v = append(v, e.ItemIDOrIcon)
	}
	return append(v, g.Roster.Entry.Flags...)
}
func TestCharacterSnapshotConcurrentWriter(t *testing.T) {
	db, _, plan := openWave2DisposableMySQL(t, "snapshot_consistency")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var version string
	if e := db.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); e != nil {
		t.Fatal(e)
	}
	t.Log("MariaDB", version)
	for _, mode := range []string{"raw", "pointer", "observed", "prepared", "observed_prepared", "transaction", "observed_transaction"} {
		for _, barrier := range []string{"LEFT JOIN", "ORDER BY stat_key", mysqlCharacterRosterEquipTable} {
			t.Run(mode+"/"+strings.ReplaceAll(barrier, " ", "_"), func(t *testing.T) {
				writeCharacterSnapshot(t, ctx, db, plan, 1)
				p := &characterSnapshotProbe{after: barrier}
				pool := characterSnapshotPool(t, p)
				var adapter SQLDB = SQLDBAdapter{DB: pool}
				if mode == "pointer" {
					adapter = &SQLDBAdapter{DB: pool}
				}
				if strings.Contains(mode, "prepared") {
					a := NewPreparedSQLDB(pool, 8)
					defer a.Close()
					adapter = a
				}
				var caller *sql.Tx
				if strings.Contains(mode, "transaction") {
					var e error
					caller, e = pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
					if e != nil {
						t.Fatal(e)
					}
					defer caller.Rollback()
					adapter = newSQLTransactionDB(caller, adapter)
				}
				o := &SQLObservation{}
				if strings.Contains(mode, "observed") {
					adapter = &ObservedSQLDB{SQLDB: adapter, Observation: o}
				}
				g, e := NewMySQLGroup(adapter, MySQLGroupOptions{DatabasePlan: plan})
				if e != nil {
					t.Fatal(e)
				}
				writes := 0
				p.hook = func() { writeCharacterSnapshot(t, ctx, db, plan, 2); writes++ }
				got, found, e := g.Character.Load(ctx, "snapshot-1")
				if e != nil || !found {
					t.Fatalf("load found=%v err=%v", found, e)
				}
				v := characterSnapshotVersion(got)
				t.Logf("barrier=%s writer_commits=%d versions=%v begin=%v commit=%d rollback=%d", barrier, writes, v, p.opts, p.commits, p.rollbacks)
				if writes != 1 || !reflect.DeepEqual(v, []int64{1, 1, 1, 1, 1, 1}) {
					t.Fatalf("mixed snapshot: want all version 1, got %v; writer commits=%d", v, writes)
				}
				if caller != nil {
					if len(p.opts) != 1 || p.commits != 0 || p.rollbacks != 0 {
						t.Fatal("caller transaction ownership changed")
					}
					var n int
					if e = caller.QueryRowContext(ctx, "SELECT 1").Scan(&n); e != nil || n != 1 {
						t.Fatalf("caller tx unusable: %v", e)
					}
					if e = caller.Commit(); e != nil {
						t.Fatal(e)
					}
				} else {
					if len(p.opts) != 1 || p.opts[0].Isolation != driver.IsolationLevel(sql.LevelRepeatableRead) || !p.opts[0].ReadOnly || p.commits != 1 || p.rollbacks != 0 {
						t.Fatalf("wrong owned boundary: %+v commit=%d rollback=%d", p.opts, p.commits, p.rollbacks)
					}
					if strings.Contains(mode, "observed") {
						count := func(k int) int64 {
							var n int64
							for i := range o.series[1][k].buckets {
								n += o.series[1][k].buckets[i].Load()
							}
							return n
						}
						if count(sqlObserveRow) != 1 || count(sqlObserveQuery) != 3 || count(sqlObserveTransaction) != 1 {
							t.Fatalf("observation lost: row=%d query=%d tx=%d", count(sqlObserveRow), count(sqlObserveQuery), count(sqlObserveTransaction))
						}
					}
				}
				latest, found, e := g.Character.Load(ctx, "snapshot-1")
				if caller == nil && (e != nil || !found || !reflect.DeepEqual(characterSnapshotVersion(latest), []int64{2, 2, 2, 2, 2, 2})) {
					t.Fatalf("next load missed committed version: %+v %v", characterSnapshotVersion(latest), e)
				}
			})
		}
	}
}

func TestCharacterSnapshotFailureBoundaries(t *testing.T) {
	db, _, plan := openWave2DisposableMySQL(t, "snapshot_failure")
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	writeCharacterSnapshot(t, ctx, db, plan, 1)
	for _, fault := range []string{"BEGIN", "LEFT JOIN", "dnf_character_stats", mysqlCharacterRosterEquipTable, "dnf_character_roster_lists", "COMMIT", "cancel_after_join", "missing"} {
		t.Run(fault, func(t *testing.T) {
			p := &characterSnapshotProbe{}
			pool := characterSnapshotPool(t, p)
			g, e := NewMySQLGroup(&ObservedSQLDB{SQLDB: SQLDBAdapter{DB: pool}, Observation: &SQLObservation{}}, MySQLGroupOptions{DatabasePlan: plan})
			if e != nil {
				t.Fatal(e)
			}
			readCtx, stop := context.WithCancel(ctx)
			defer stop()
			id := "snapshot-1"
			if fault == "cancel_after_join" {
				p.after = "LEFT JOIN"
				p.hook = stop
			} else if fault == "missing" {
				id = "not-found"
			} else {
				p.fail = fault
			}
			got, found, e := g.Character.Load(readCtx, id)
			if found || !reflect.DeepEqual(got, r.CharacterRecord{}) {
				t.Fatalf("partial record escaped: found=%v", found)
			}
			if fault == "missing" {
				if e != nil {
					t.Fatal(e)
				}
			} else if e == nil {
				t.Fatal("expected failure")
			}
			// database/sql's cancellation rollback can finish asynchronously.
			for i := 0; i < 100 && pool.Stats().InUse != 0; i++ {
				time.Sleep(time.Millisecond)
			}
			p.mu.Lock()
			begins, commits, rollbacks := len(p.opts), p.commits, p.rollbacks
			p.mu.Unlock()
			t.Logf("fault=%s begin=%d commit=%d rollback=%d in_use=%d err=%v", fault, begins, commits, rollbacks, pool.Stats().InUse, e)
			if begins != 1 || pool.Stats().InUse != 0 {
				t.Fatal("missing boundary or leaked connection")
			}
			if fault == "BEGIN" {
				if commits+rollbacks != 0 {
					t.Fatal("finalized uncreated tx")
				}
			} else if fault == "COMMIT" {
				if commits != 1 {
					t.Fatal("commit failure not returned")
				}
			} else if fault == "missing" {
				if commits+rollbacks != 1 {
					t.Fatal("missing row boundary not finalized")
				}
			} else if commits != 0 || rollbacks != 1 {
				t.Fatal("error must roll back exactly once")
			}
		})
	}
}
