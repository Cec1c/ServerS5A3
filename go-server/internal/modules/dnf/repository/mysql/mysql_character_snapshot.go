package mysql

import (
	"context"
	"database/sql"
	"errors"

	"longheng.io/server/internal/modules/dnf/repository"
)

// A caller-owned transaction keeps its connection, isolation and lifetime.
// ObservedSQLDB also implements BeginTx when wrapping a transaction, so inspect
// its underlying adapter before deciding to create an owned read transaction.
func characterReadHasTransaction(database SQLDB) bool {
	switch db := database.(type) {
	case sqlTransactionDB, *sqlTransactionDB:
		return true
	case *ObservedSQLDB:
		return db != nil && characterReadHasTransaction(db.SQLDB)
	default:
		return false
	}
}

// The JOIN and its stats/equipment/list reads must share one InnoDB read view.
// Set isolation explicitly: a pool's session default may be READ COMMITTED.
// Copy the store/router rather than replacing a shared repository's adapter.
func (s *mysqlCharStore) loadUnlockedSnapshot(ctx context.Context, characterID string, record *repository.CharacterRecord, shadowStats *bool) (bool, error) {
	if characterReadHasTransaction(s.router.db) {
		return s.loadUnlockedJoined(ctx, characterID, record, shadowStats)
	}
	beginner, ok := s.router.db.(sqlTxBeginner)
	if !ok {
		return false, errors.New("character snapshot requires a SQL transaction")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := beginObservedSQLTransaction(ctx, beginner, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	scoped := *s
	scoped.router.db = newSQLTransactionDB(tx.Tx, s.router.db)
	found, err := scoped.loadUnlockedJoined(ctx, characterID, record, shadowStats)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return found, nil
}
