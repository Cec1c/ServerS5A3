package mysql

import (
	"context"
	"longheng.io/server/internal/modules/dnf/repository"
)

func (s *mysqlBagStore) LoadInventorySlotKeys(ctx context.Context, id string, slots, warehouse []string) (repository.InventorySlotKeys, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return repository.InventorySlotKeys{}, false, err
	}
	if s.router.lockReads || s.trackSlotChanges {
		record, found, err := s.Load(ctx, id)
		return repository.SelectInventorySlotKeys(record, slots, warehouse), found, err
	}
	var result repository.InventorySlotKeys
	table, err := s.router.readTable(mysqlBagTable, id)
	if err != nil {
		return result, false, err
	}
	if err = s.router.db.QueryRowContext(ctx, "SELECT character_id FROM "+table+" WHERE character_id = ?", id).Scan(&result.CharacterID); err != nil {
		found, e := scanErr(err)
		return result, found, e
	}
	if len(slots) == 0 && len(warehouse) == 0 {
		return result, true, nil
	}
	items, err := s.router.readTable(mysqlInventoryItemsTable, id)
	if err != nil {
		return result, false, err
	}
	extra, err := s.router.readTable(mysqlInventoryExtraTable, id)
	if err != nil {
		return result, false, err
	}
	if len(slots) > 0 {
		result.Slots, err = loadItemStackCollectionFilter(ctx, s.router.db, items, extra, "character_id", id, "slots", true, "", slots)
		if err != nil {
			return repository.InventorySlotKeys{}, false, err
		}
	}
	if len(warehouse) > 0 {
		result.Warehouse, err = loadItemStackCollectionFilter(ctx, s.router.db, items, extra, "character_id", id, "warehouse", true, "", warehouse)
		if err != nil {
			return repository.InventorySlotKeys{}, false, err
		}
	}
	return result, true, nil
}
