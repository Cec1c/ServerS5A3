package mysql

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"longheng.io/server/internal/modules/dnf/repository"
)

var mysqlCharacterMirrorStatByKey = func() map[string]mysqlCharacterStatColumn {
	out := make(map[string]mysqlCharacterStatColumn, len(mysqlCharacterStatColumns))
	for _, column := range mysqlCharacterStatColumns {
		out[column.key] = column
	}
	return out
}()

var _ repository.CharacterMirrorStatsReader = (*mysqlCharStore)(nil)
var _ repository.CharacterMirrorStatsBatchReader = (*mysqlCharStore)(nil)

func (s *mysqlCharStore) canReadMirrorStats(keys []string) bool {
	if s.router.lockReads || s.trackStatChanges || (len(keys) > 0 && !s.router.environment().mirrorStatsAuthoritative) {
		return false
	}
	for _, key := range keys {
		if _, ok := mysqlCharacterMirrorStatByKey[key]; !ok { return false }
	}
	return true
}

func (s *mysqlCharStore) LoadCharacterMirrorStats(ctx context.Context, id string, statKeys ...string) (repository.CharacterMirrorStats, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctxErr(ctx); err != nil {
		return repository.CharacterMirrorStats{}, false, err
	}
	keys := repository.CharacterMirrorStatKeys(statKeys)
	if !s.canReadMirrorStats(keys) {
		record, found, err := s.Load(ctx, id)
		return repository.SelectCharacterMirrorStats(record, keys...), found, err
	}
	table, err := s.router.readTable(mysqlCharTable, id)
	if err != nil {
		return repository.CharacterMirrorStats{}, false, err
	}
	query := s.router.characterMirrorQuery(table, keys)
	record, err := scanCharacterMirrorStats(s.router.db.QueryRowContext(ctx, query, id), keys)
	if err != nil {
		found, e := scanErr(err)
		return repository.CharacterMirrorStats{}, found, e
	}
	return record, true, nil
}

func scanCharacterMirrorStats(row SQLRow, keys []string) (repository.CharacterMirrorStats, error) {
	var record repository.CharacterMirrorStats
	var created, updated sql.NullTime
	values := make([]sql.NullInt64, len(keys))
	dest := make([]any, 0, 8+len(keys))
	dest = append(dest, &record.CharacterID, &record.AccountID, &record.Slot, &record.Name, &record.Job, &record.Level)
	for i := range values {
		dest = append(dest, &values[i])
	}
	dest = append(dest, &created, &updated)
	if err := row.Scan(dest...); err != nil {
		return repository.CharacterMirrorStats{}, err
	}
	record.CreatedAt = scanTime(created)
	record.UpdatedAt = scanTime(updated)
	if len(keys) > 0 {
		record.Stats = make(map[string]int64, len(keys))
		for i, key := range keys {
			value := mysqlCharacterMirrorStatByKey[key].fallback
			if values[i].Valid {
				value = values[i].Int64
			}
			record.Stats[key] = value
		}
	}
	return record, nil
}

func (s *mysqlCharStore) LoadCharacterMirrorStatsBatch(ctx context.Context, ids []string, statKeys ...string) (map[string]repository.CharacterMirrorStats, error) {
	if ctx == nil { ctx = context.Background() }
	if err := ctx.Err(); err != nil { return nil, err }
	keys := repository.CharacterMirrorStatKeys(statKeys)
	if !s.canReadMirrorStats(keys) {
		return repository.LoadCharacterMirrorStatsIndividually(ctx, s, ids, keys...)
	}
	groups := make(map[string][]string)
	for _, id := range ids {
		table, err := s.router.readTable(mysqlCharTable, id)
		if err != nil { return nil, err }
		groups[table] = append(groups[table], id)
	}
	result := make(map[string]repository.CharacterMirrorStats, len(ids))
	for _, table := range sortedStringKeys(groups) {
		prefix := characterMirrorSelect(table, keys) + " WHERE character_id IN ("
		for chunk := range slices.Chunk(groups[table], 128) {
			query := prefix + placeholders(len(chunk)) + ")"
			rows, err := s.router.db.QueryContext(ctx, query, stringsToAny(chunk)...)
			if err != nil { return nil, err }
			if err := collectCharacterMirrorStats(rows, keys, result); err != nil { return nil, err }
		}
	}
	return result, nil
}

func collectCharacterMirrorStats(rows SQLRows, keys []string, result map[string]repository.CharacterMirrorStats) error {
	defer rows.Close()
	for rows.Next() {
		record, err := scanCharacterMirrorStats(rows, keys)
		if err != nil { return err }
		result[record.CharacterID] = record
	}
	return rows.Err()
}

func characterMirrorSelect(table string, keys []string) string {
	var b strings.Builder
	b.WriteString("SELECT character_id, account_id, slot, name, job, level")
	for _, key := range keys {
		b.WriteString(", ")
		b.WriteString(quoteSQLIdentifier(mysqlCharacterMirrorStatByKey[key].column))
	}
	b.WriteString(", created_at, updated_at FROM ")
	b.WriteString(table)
	return b.String()
}

func (r mysqlRouter) characterMirrorQuery(table string, keys []string) string {
	cacheKey := table
	if len(keys) > 0 {
		cacheKey += "\x00" + strings.Join(keys, "\x00")
	}
	if r.sqlTemplates != nil {
		if q, ok := r.sqlTemplates.characterMirrorBase.Load(cacheKey); ok {
			return q.(string)
		}
	}
	q := characterMirrorSelect(table, keys) + " WHERE character_id = ?"
	if r.sqlTemplates == nil {
		return q
	}
	actual, _ := r.sqlTemplates.characterMirrorBase.LoadOrStore(cacheKey, q)
	return actual.(string)
}
