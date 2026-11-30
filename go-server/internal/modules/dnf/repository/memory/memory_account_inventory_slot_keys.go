package memory

import (
	"context"
	"longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/platform/db"
)

type memoryAccountInventoryStore struct {
	*db.MemoryStore[repository.AccountInventoryRecord]
}

func (s *memoryAccountInventoryStore) LoadAccountInventorySlotKeys(ctx context.Context, id string, keys []string) (repository.AccountInventorySlotKeys, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return repository.AccountInventorySlotKeys{}, false, err
	}
	record, found, err := s.Load(ctx, id)
	if err != nil {
		return repository.AccountInventorySlotKeys{}, false, err
	}
	return repository.SelectAccountInventorySlotKeys(record, keys), found, nil
}
