package mysql

import (
	"context"
	"database/sql"

	r "longheng.io/server/internal/modules/dnf/repository"
)

// Keep the two parts of the guild's lightweight actor in the same read view,
// as Load does for the full actor. Legacy/locking stores keep one full load.
func (s *mysqlCharStore) WithinGuildMode8Read(ctx context.Context, apply func(r.CharacterRepository, bool) error) error {
	if s.router.lockReads || s.trackStatChanges || !s.router.environment().mirrorStatsAuthoritative {
		return apply(s, false)
	}
	if characterReadHasTransaction(s.router.db) {
		return apply(s, true)
	}
	beginner, ok := s.router.db.(sqlTxBeginner)
	if !ok {
		return apply(s, false)
	}
	tx, err := beginObservedSQLTransaction(ctx, beginner, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	scoped := *s
	scoped.router.db = newSQLTransactionDB(tx.Tx, s.router.db)
	if err := apply(&scoped, true); err != nil {
		return err
	}
	return tx.Commit()
}
