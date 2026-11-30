package mysql

import (
	"context"
	"longheng.io/server/internal/modules/dnf/repository"
	"strings"
)

func (s *mysqlAccountStore) LoadAccountMetadataKeys(ctx context.Context, id string, keys ...string) (map[string]string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if s.router.lockReads || s.trackMetadataChanges {
		record, found, err := s.Load(ctx, id)
		if err != nil || !found {
			return nil, found, err
		}
		return repository.SelectAccountMetadataKeys(record.Metadata, keys...), true, nil
	}
	table, err := s.router.readTable(mysqlAccountTable, id)
	if err != nil {
		return nil, false, err
	}
	var exists int
	if err = s.router.db.QueryRowContext(ctx, "SELECT 1 FROM "+table+" WHERE account_id = ?", id).Scan(&exists); err != nil {
		found, e := scanErr(err)
		return nil, found, e
	}
	if len(keys) == 0 {
		return nil, true, nil
	}
	metadata, err := s.router.readTable(mysqlAccountMetadataTable, id)
	if err != nil {
		return nil, false, err
	}
	wanted := make(map[string]bool, len(keys))
	args := []any{id}
	for _, key := range keys {
		if !wanted[key] {
			wanted[key] = true
			args = append(args, key)
		}
	}
	rows, err := s.router.db.QueryContext(ctx, "SELECT entry_key, entry_value FROM "+metadata+" WHERE account_id = ? AND entry_key IN ("+strings.TrimSuffix(strings.Repeat("?,", len(args)-1), ",")+")", args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var values map[string]string
	var key, value string
	dest := []any{&key, &value}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, false, err
		}
		if !wanted[key] {
			continue
		}
		if values == nil {
			values = make(map[string]string)
		}
		values[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return values, true, nil
}
