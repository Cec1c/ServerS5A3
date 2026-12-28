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
		stats := mysqlTable(database, s.router.tablePrefix, mysqlCharacterStatsTable)
		parts = append(parts, "SELECT c.character_id, c.account_id, c.name, c.job, c.level, c.grow_type FROM "+characters+" AS c WHERE c.delete_flag = 0 AND NOT EXISTS (SELECT 1 FROM "+stats+" AS ps WHERE ps.character_id = c.character_id AND ps.stat_key = ? AND ps.stat_value = 1)")
	}
	query := "SELECT character_id, account_id, name, job, level, grow_type FROM (" +
		strings.Join(parts, " UNION ALL ") +
		") AS all_chars ORDER BY level DESC, character_id ASC LIMIT ?"
	args := make([]any, 0, len(parts)+1)
	for range parts {
		args = append(args, repository.PVPPrivateCharacterKey)
	}
	args = append(args, limit)
	rows, err := s.router.db.QueryContext(ctx, query, args...)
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
