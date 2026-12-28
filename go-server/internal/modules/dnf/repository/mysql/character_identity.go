package mysql

import (
	"context"
	"strings"

	"longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/platform/db"
)

var _ repository.AccountCharacterMirrorStatsReader = (*mysqlCharStore)(nil)

func (s *mysqlCharStore) ListCharacterIdentities(ctx context.Context, account string, limit int) ([]repository.CharacterRecord, error) {
	account = strings.TrimSpace(account)
	if account == "" {
		return nil, db.ErrRecordKeyRequired
	}
	if limit <= 0 {
		limit = repository.DefaultCharacterSlotLimit
	}
	var out []repository.CharacterRecord
	for _, database := range s.router.readDBs {
		if len(out) >= limit {
			break
		}
		table := mysqlTable(database, s.router.tablePrefix, mysqlCharTable)
		query := s.router.selectQuery("SELECT character_id, account_id, slot FROM " + table + " WHERE account_id = ? AND delete_flag = 0 ORDER BY slot ASC, character_id ASC LIMIT ?")
		rows, err := s.router.db.QueryContext(ctx, query, account, limit-len(out))
		if err != nil {
			return nil, err
		}
		{
			var row repository.CharacterRecord
			dest := []any{&row.CharacterID, &row.AccountID, &row.Slot}
			for rows.Next() {
				row = repository.CharacterRecord{}
				if err := rows.Scan(dest...); err != nil {
					rows.Close()
					return nil, err
				}
				out = append(out, row)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ListAccountCharacterMirrorStats is an explicit narrow projection. The
// ordinary ListByAccount path remains full-fidelity because callers use its
// extra stats, location and roster fields for gameplay decisions.
func (s *mysqlCharStore) ListAccountCharacterMirrorStats(ctx context.Context, account string, limit int, statKeys ...string) ([]repository.CharacterRecord, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	account = strings.TrimSpace(account)
	if account == "" {
		return nil, db.ErrRecordKeyRequired
	}
	if limit <= 0 {
		limit = repository.DefaultCharacterSlotLimit
	}
	keys := repository.CharacterMirrorStatKeys(statKeys)
	if !s.canReadMirrorStats(keys) {
		return s.ListByAccount(ctx, account, limit)
	}
	out := make([]repository.CharacterRecord, 0, limit)
	for _, database := range s.router.readDBs {
		if len(out) >= limit {
			break
		}
		table := mysqlTable(database, s.router.tablePrefix, mysqlCharTable)
		query := characterMirrorSelect(table, keys) + " WHERE account_id = ? AND delete_flag = 0 ORDER BY slot ASC, character_id ASC LIMIT ?"
		rows, err := s.router.db.QueryContext(ctx, s.router.selectQuery(query), account, limit-len(out))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			mirror, scanErr := scanCharacterMirrorStats(rows, keys)
			if scanErr != nil {
				rows.Close()
				return nil, scanErr
			}
			out = append(out, repository.CharacterRecord{
				CharacterID: mirror.CharacterID,
				AccountID:   mirror.AccountID,
				Slot:        mirror.Slot,
				Name:        mirror.Name,
				Job:         mirror.Job,
				Level:       mirror.Level,
				Stats:       mirror.Stats,
				CreatedAt:   mirror.CreatedAt,
				UpdatedAt:   mirror.UpdatedAt,
			})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}
