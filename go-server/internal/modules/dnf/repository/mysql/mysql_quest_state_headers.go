package mysql

import (
	"context"
	"longheng.io/server/internal/modules/dnf/repository"
)

func (s *mysqlQuestStore) LoadQuestStatesByIDs(ctx context.Context, id string, ids ...int64) (repository.QuestStateHeaders, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return repository.QuestStateHeaders{}, false, err
	}
	if s.router.lockReads {
		record, found, err := s.Load(ctx, id)
		return repository.SelectQuestStateHeaders(record, ids...), found, err
	}
	var result repository.QuestStateHeaders
	table, err := s.router.readTable(mysqlQuestTable, id)
	if err != nil {
		return result, false, err
	}
	if err = s.router.db.QueryRowContext(ctx, "SELECT character_id FROM "+table+" WHERE character_id = ?", id).Scan(&result.CharacterID); err != nil {
		found, e := scanErr(err)
		return result, found, e
	}
	if len(ids) == 0 {
		return result, true, nil
	}
	states, err := s.router.readTable(mysqlQuestStatesTable, id)
	if err != nil {
		return result, false, err
	}
	// Bound the IN list and parameter count even for generic callers.
	for start := 0; start < len(ids); start += questIDReadBatch {
		end := min(start+questIDReadBatch, len(ids))
		args := make([]any, end-start)
		for i, id := range ids[start:end] {
			args[i] = id
		}
		for _, group := range []string{"states", "progress"} {
			values, e := loadQuestStateProjection(ctx, s.router, states, "", id, group, questIDsSuffix(len(args)), args, false, true)
			if e != nil {
				return repository.QuestStateHeaders{}, false, e
			}
			if group == "states" {
				if result.States == nil {
					result.States = values
				} else {
					for k, v := range values {
						result.States[k] = v
					}
				}
			} else {
				if result.Progress == nil {
					result.Progress = values
				} else {
					for k, v := range values {
						result.Progress[k] = v
					}
				}
			}
		}
	}
	return result, true, nil
}
