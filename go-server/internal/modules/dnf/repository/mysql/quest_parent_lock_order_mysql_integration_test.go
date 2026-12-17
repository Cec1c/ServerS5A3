//go:build mysql_integration

package mysql

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/repository"
)

// Run the real read/save paths concurrently on a disposable schema. Each reader
// keeps its locks until commit, as an owning gameplay write transaction does.
func TestQuestActivePlanningConcurrentSaveDisposableMySQL(t *testing.T) {
	db, _, plan := openWave2DisposableMySQL(t, "quest_lock_order")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var version string
	if err := db.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(version, "11.8.8-MariaDB") {
		t.Fatalf("expected MariaDB 11.8.8, got %s", version)
	}
	t.Logf("database=%s", version)
	adapter := SQLDBAdapter{DB: db}
	router, err := newMySQLRouter(adapter, MySQLGroupOptions{DatabasePlan: plan})
	if err != nil {
		t.Fatal(err)
	}
	writer := &mysqlQuestStore{mysqlStoreBase: mysqlStoreBase{router: router}}
	record := repository.QuestRecord{CharacterID: "lock-order", States: map[int64]repository.QuestState{1: {Status: "active", Extra: map[string]string{"counter": "1"}}}}
	if err := writer.Save(ctx, record); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	errors := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 40; i++ {
			if err := writer.Save(ctx, record); err != nil {
				errors <- err
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 40; i++ {
			tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
			if err != nil {
				errors <- err
				return
			}
			scoped := router
			scoped.db = newSQLTransactionDB(tx, adapter)
			scoped.lockReads = true
			reader := &mysqlQuestStore{mysqlStoreBase: mysqlStoreBase{router: scoped}}
			loaded, found, err := reader.LoadQuestActivePlanning(ctx, record.CharacterID)
			if err == nil && (!found || loaded.States[1].Extra["counter"] != "1") {
				err = repository.ErrQuestVersionConflict
			}
			if err != nil {
				tx.Rollback()
				errors <- err
				return
			}
			if err = tx.Commit(); err != nil {
				errors <- err
				return
			}
		}
	}()
	close(start)
	wg.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
}
