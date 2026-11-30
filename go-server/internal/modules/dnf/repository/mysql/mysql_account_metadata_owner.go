package mysql

import (
	"context"
	"database/sql"
	"longheng.io/server/internal/modules/dnf/repository"
	"strings"
)

func (s *mysqlAccountStore) LoadAccountMetadataOwner(ctx context.Context, id string, keys ...string) (repository.AccountMetadataOwner, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return repository.AccountMetadataOwner{}, false, err
	}
	if s.router.lockReads || s.trackMetadataChanges {
		record, found, err := s.Load(ctx, id)
		return repository.AccountMetadataOwner{AccountID: record.AccountID, Metadata: repository.SelectAccountMetadataKeys(record.Metadata, keys...)}, found, err
	}
	table, err := s.router.readTable(mysqlAccountTable, id)
	if err != nil {
		return repository.AccountMetadataOwner{}, false, err
	}
	var result repository.AccountMetadataOwner
	if len(keys) == 0 {
		err = s.router.db.QueryRowContext(ctx, "SELECT account_id FROM "+table+" WHERE account_id = ?", id).Scan(&result.AccountID)
		if err != nil {
			found, e := scanErr(err)
			return result, found, e
		}
		return result, true, nil
	}
	metadata, err := s.router.readTable(mysqlAccountMetadataTable, id)
	if err != nil {
		return result, false, err
	}
	wanted := make(map[string]bool, len(keys))
	var marks []string
	var args []any
	for _, key := range keys {
		if !wanted[key] {
			wanted[key] = true
			marks = append(marks, "?")
			args = append(args, key)
		}
	}
	args = append(args, id)
	rows, err := s.router.db.QueryContext(ctx, "SELECT a.account_id, m.entry_key, m.entry_value FROM "+table+" a LEFT JOIN "+metadata+" m ON m.account_id = a.account_id AND m.entry_key IN ("+strings.Join(marks, ",")+") WHERE a.account_id = ?", args...)
	if err != nil {
		return result, false, err
	}
	defer rows.Close()
	var key, value sql.NullString
	dest := []any{&result.AccountID, &key, &value}
	found := false
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return repository.AccountMetadataOwner{}, false, err
		}
		found = true
		if key.Valid && wanted[key.String] {
			if result.Metadata == nil {
				result.Metadata = make(map[string]string)
			}
			result.Metadata[key.String] = value.String
		}
	}
	if err := rows.Err(); err != nil {
		return repository.AccountMetadataOwner{}, false, err
	}
	return result, found, nil
}
