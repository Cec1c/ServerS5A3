package mysql

import (
	"context"
	"strings"

	"longheng.io/server/internal/modules/dnf/repository"
)

func (s *mysqlCharStore) ListActiveFameCharacters(ctx context.Context, limit int) ([]repository.FameCharacterSummary, error) {
	if len(s.router.writeDBs) == 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 50000 {
		limit = 5000
	}
	parts := make([]string, 0, len(s.router.writeDBs))
	for _, database := range s.router.writeDBs {
		characters := mysqlTable(database, s.router.tablePrefix, mysqlCharTable)
		parts = append(parts, "SELECT character_id, account_id, name, job, level, grow_type FROM "+characters+" WHERE delete_flag = 0")
	}
	query := "SELECT character_id, account_id, name, job, level, grow_type FROM (" +
		strings.Join(parts, " UNION ALL ") +
		") AS all_chars ORDER BY level DESC, character_id ASC LIMIT ?"
	rows, err := s.router.db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]repository.FameCharacterSummary, 0, 128)
	for rows.Next() {
		var item repository.FameCharacterSummary
		if err := rows.Scan(&item.CharacterID, &item.AccountID, &item.Name, &item.Job, &item.Level, &item.GrowType); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
