package mysql

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"

	r "longheng.io/server/internal/modules/dnf/repository"
)

func (u *mysqlGuildUnitOfWork) WithinGuildRead(ctx context.Context, apply func(r.GuildReadView) error) error {
	if u == nil || apply == nil {
		return r.ErrGuildTransaction
	}
	beginner, ok := u.router.db.(sqlTxBeginner)
	if !ok {
		return r.ErrGuildTransaction
	}
	tx, err := beginObservedSQLTransaction(ctx, beginner, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	router := u.router
	router.db = newSQLTransactionDB(tx.Tx, router.db)
	router.readDBs = append([]string(nil), router.writeDBs...)
	router.lockReads = false
	base := mysqlStoreBase{router: router}
	settings := newGuildReadSettings(&mysqlSettingsStore{mysqlStoreBase: base})
	defer settings.reset()
	if err := apply(r.GuildReadView{Settings: r.ReadOnlyGuildSettings(settings), Characters: &mysqlGuildCharacters{router: router}}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

// Only the final compare/save takes the registry lock. Historical receipt
// scanning has already ended, and a concurrent writer makes this a no-op.
func (u *mysqlGuildUnitOfWork) CompareGuildRegistry(ctx context.Context, before, after r.SettingsRecord) (bool, error) {
	if u == nil || before.Scope != r.GuildRegistryScope || after.Scope != before.Scope {
		return false, r.ErrGuildTransaction
	}
	beginner, ok := u.router.db.(sqlTxBeginner)
	if !ok {
		return false, r.ErrGuildTransaction
	}
	tx, err := beginObservedSQLTransaction(ctx, beginner, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	router := u.router
	router.db = newSQLTransactionDB(tx.Tx, router.db)
	router.readDBs = append([]string(nil), router.writeDBs...)
	router.lockReads = true
	settings := &mysqlSettingsStore{mysqlStoreBase: mysqlStoreBase{router: router}}
	actual, found, err := settings.Load(ctx, r.GuildRegistryScope)
	if err != nil || !found {
		return false, err
	}
	if !actual.UpdatedAt.Equal(before.UpdatedAt) || !reflect.DeepEqual(actual.Values, before.Values) {
		return false, nil
	}
	if err := settings.Save(ctx, after); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

type mysqlGuildCharacters struct{ router mysqlRouter }

const guildCharacterQueryBatchSize = 256

func (s *mysqlGuildCharacters) LoadGuildCharacters(ctx context.Context, ids []string) (map[string]r.GuildCharacter, error) {
	if len(ids) > r.MaxGuildCharacterBatchIDs || len(s.router.writeDBs) == 0 {
		return nil, r.ErrGuildTransaction
	}
	groups := make([][]string, len(s.router.writeDBs))
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || strings.TrimSpace(id) != id {
			return nil, r.ErrGuildTransaction
		}
		if !seen[id] {
			shard := pickDatabase(id, len(groups))
			groups[shard] = append(groups[shard], id)
			seen[id] = true
		}
	}
	result := make(map[string]r.GuildCharacter, len(seen))
	for shard, group := range groups {
		if len(group) == 0 {
			continue
		}
		database := s.router.writeDBs[shard]
		table := mysqlTable(database, s.router.tablePrefix, mysqlCharTable)
		fields, joins := "c.grow_type, c.delete_flag", ""
		if !s.router.environment().mirrorStatsAuthoritative {
			stats := mysqlTable(database, s.router.tablePrefix, mysqlCharacterStatsTable)
			fields = "COALESCE(g.stat_value, c.grow_type), COALESCE(d.stat_value, c.delete_flag)"
			joins = " LEFT JOIN " + stats + " g ON g.character_id=c.character_id AND g.stat_key='grow_type' LEFT JOIN " + stats + " d ON d.character_id=c.character_id AND d.stat_key='delete_flag'"
		}
		for start := 0; start < len(group); start += guildCharacterQueryBatchSize {
			end := min(start+guildCharacterQueryBatchSize, len(group))
			batchIDs := group[start:end]
			query := "SELECT c.character_id, c.account_id, c.name, c.job, c.level, " + fields + " FROM " + table + " c" + joins + " WHERE c.character_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(batchIDs)), ",") + ")"
			args := make([]any, len(batchIDs))
			for i, id := range batchIDs {
				args[i] = id
			}
			r.RecordGuildCharacterQuery(ctx)
			batch := make([]r.GuildCharacter, 0, len(batchIDs))
			err := func() (err error) {
				rows, err := s.router.db.QueryContext(ctx, query, args...)
				if err != nil {
					return err
				}
				defer func() { err = errors.Join(err, rows.Close()) }()
				{
					var c r.GuildCharacter
					dest := []any{&c.CharacterID, &c.AccountID, &c.Name, &c.Job, &c.Level, &c.GrowType, &c.DeleteFlag}
					for rows.Next() {
						c = r.GuildCharacter{}
						if err := rows.Scan(dest...); err != nil {
							return err
						}
						batch = append(batch, c)
					}
				}
				return rows.Err()
			}()
			if err != nil {
				return nil, err
			}
			r.RecordGuildCharacterRows(ctx, int64(len(batch)))
			for _, c := range batch {
				if !seen[c.CharacterID] || pickDatabase(c.CharacterID, len(groups)) != shard {
					return nil, r.ErrGuildTransaction
				}
				if _, duplicate := result[c.CharacterID]; duplicate {
					return nil, r.ErrGuildTransaction
				}
				result[c.CharacterID] = c
			}
		}
	}
	return result, nil
}
