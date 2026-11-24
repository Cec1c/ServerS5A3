package mysql

import (
	"context"
	"database/sql"
	r "longheng.io/server/internal/modules/dnf/repository"
)

func (s *mysqlCharStore) LoadCharacterUserStateBits(ctx context.Context, id string) (r.CharacterUserStateBits, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return r.CharacterUserStateBits{}, false, err
	}
	if s.router.lockReads || s.trackStatChanges || !s.router.environment().mirrorStatsAuthoritative {
		record, found, err := s.Load(ctx, id)
		value, exists := record.Stats["user_state_bits"]
		return r.CharacterUserStateBits{AccountID: record.AccountID, Value: value, Exists: exists}, found, err
	}
	table, err := s.router.readTable(mysqlCharTable, id)
	if err != nil {
		return r.CharacterUserStateBits{}, false, err
	}
	var account string
	var bits sql.NullInt64
	err = s.router.db.QueryRowContext(ctx, "SELECT account_id, user_state_bits FROM "+table+" WHERE character_id = ?", id).Scan(&account, &bits)
	if err != nil {
		found, e := scanErr(err)
		return r.CharacterUserStateBits{}, found, e
	}
	// This stat is an authoritative mirror column with fallback 3, not an extra.
	value := int64(3)
	if bits.Valid {
		value = bits.Int64
	}
	return r.CharacterUserStateBits{AccountID: account, Value: value, Exists: true}, true, nil
}
