package mysql

import (
	"context"
	"database/sql"

	"longheng.io/server/internal/modules/dnf/repository"
)

var _ repository.CharacterAppearanceStatsReader = (*mysqlCharStore)(nil)

func (s *mysqlCharStore) LoadCharacterAppearanceStats(ctx context.Context, id string) (map[string]int64, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	// Preserve write preimages/lock acquisition and legacy shadow-stat overrides.
	// Scoped wrappers without this capability also take the full-load fallback.
	if s.router.lockReads || s.trackStatChanges || !s.router.environment().mirrorStatsAuthoritative {
		record, found, err := s.Load(ctx, id)
		return record.Stats, found, err
	}
	table, err := s.router.readTable(mysqlCharTable, id)
	if err != nil {
		return nil, false, err
	}
	stats, err := s.router.readTable(mysqlCharacterStatsTable, id)
	if err != nil {
		return nil, false, err
	}
	// One statement / one read view. The parent controls existence; the keyed
	// LEFT JOIN preserves characters without a clone-title extra. No TTL/cache.
	// Bind each owner separately for legacy mixed-collation tables; the binary
	// key check preserves the exact Go map lookup (case and trailing spaces).
	query := "SELECT c.name_tag_item_id, c.name_tag_expire_time, x.stat_value FROM " + table + " c LEFT JOIN " + stats + " x ON x.character_id = ? AND x.stat_key='clone_title_item_id' AND BINARY x.stat_key=BINARY 'clone_title_item_id' WHERE c.character_id = ?"
	var name, expiry, clone sql.NullInt64
	if err := s.router.db.QueryRowContext(ctx, query, id, id).Scan(&name, &expiry, &clone); err != nil {
		found, scanErr := scanErr(err)
		return nil, found, scanErr
	}
	return map[string]int64{"name_tag_item_id": name.Int64, "name_tag_expire_time": expiry.Int64, "clone_title_item_id": clone.Int64}, true, nil
}
