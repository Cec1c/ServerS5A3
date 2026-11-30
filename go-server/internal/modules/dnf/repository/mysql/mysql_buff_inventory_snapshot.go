package mysql

import (
	"context"
	"database/sql"
	"longheng.io/server/internal/modules/dnf/repository"
)

// Only the new BUFF UOW constructs this override. Promoted Save/SaveFields
// remain the existing physical inventory implementation in the same SQL tx.
type mysqlBuffInventoryStore struct{ mysqlBagStore }

func (s *mysqlBuffInventoryStore) Load(ctx context.Context, characterID string) (repository.InventoryRecord, bool, error) {
	if !s.router.lockReads && !s.router.consistentRead {
		return repository.InventoryRecord{}, false, repository.ErrBuffOwnedSnapshotUnavailable
	}
	table, err := s.router.readTable(mysqlBagTable, characterID)
	if err != nil {
		return repository.InventoryRecord{}, false, err
	}
	itemsTable, err := s.router.readTable(mysqlInventoryItemsTable, characterID)
	if err != nil {
		return repository.InventoryRecord{}, false, err
	}
	extraTable, err := s.router.readTable(mysqlInventoryExtraTable, characterID)
	if err != nil {
		return repository.InventoryRecord{}, false, err
	}
	query := s.router.selectQuery("SELECT character_id, updated_at FROM " + table + " WHERE character_id = ?")
	var record repository.InventoryRecord
	var updatedAt sql.NullTime
	err = s.router.db.QueryRowContext(ctx, query, characterID).Scan(
		&record.CharacterID,
		&updatedAt,
	)
	if err != nil {
		ok, scanErr := scanErr(err)
		return repository.InventoryRecord{}, ok, scanErr
	}
	record.Slots, err = loadBuffLockedItemStackCollection(
		ctx, s.router.db, itemsTable, extraTable, "character_id", characterID, "slots", true, s.router.lockReads,
	)
	if err != nil {
		return repository.InventoryRecord{}, false, err
	}
	record.Warehouse, err = loadBuffLockedItemStackCollection(
		ctx, s.router.db, itemsTable, extraTable, "character_id", characterID, "warehouse", true, s.router.lockReads,
	)
	if err != nil {
		return repository.InventoryRecord{}, false, err
	}
	record.UpdatedAt = scanTime(updatedAt)
	if s.trackSlotChanges {
		snapshot := repository.CloneInventory(record)
		s.loadedSnapshot = &snapshot
	}
	return record, true, nil
}

// LoadInventorySlots reads only the character's slots collection inside the
// buff-owned snapshot transaction, skipping warehouse items and extras.
// Because Warehouse is not read, it intentionally never seeds loadedSnapshot.
func (s *mysqlBuffInventoryStore) LoadInventorySlots(ctx context.Context, characterID string) (repository.InventoryRecord, bool, error) {
	if !s.router.lockReads && !s.router.consistentRead {
		return repository.InventoryRecord{}, false, repository.ErrBuffOwnedSnapshotUnavailable
	}
	table, err := s.router.readTable(mysqlBagTable, characterID)
	if err != nil {
		return repository.InventoryRecord{}, false, err
	}
	itemsTable, err := s.router.readTable(mysqlInventoryItemsTable, characterID)
	if err != nil {
		return repository.InventoryRecord{}, false, err
	}
	extraTable, err := s.router.readTable(mysqlInventoryExtraTable, characterID)
	if err != nil {
		return repository.InventoryRecord{}, false, err
	}
	query := s.router.selectQuery("SELECT character_id, updated_at FROM " + table + " WHERE character_id = ?")
	var record repository.InventoryRecord
	var updatedAt sql.NullTime
	err = s.router.db.QueryRowContext(ctx, query, characterID).Scan(
		&record.CharacterID,
		&updatedAt,
	)
	if err != nil {
		ok, scanErr := scanErr(err)
		return repository.InventoryRecord{}, ok, scanErr
	}
	record.Slots, err = loadBuffLockedItemStackCollection(
		ctx, s.router.db, itemsTable, extraTable, "character_id", characterID, "slots", true, s.router.lockReads,
	)
	if err != nil {
		return repository.InventoryRecord{}, false, err
	}
	record.UpdatedAt = scanTime(updatedAt)
	return record, true, nil
}

func (r *rentalScopedInventoryRepository) LoadInventorySlots(ctx context.Context, characterID string) (repository.InventoryRecord, bool, error) {
	if err := repository.TransactionKeyError(ctx, r.characterID, characterID); err != nil {
		return repository.InventoryRecord{}, false, err
	}
	return repository.LoadInventorySlots(ctx, r.base, characterID)
}

func loadBuffLockedItemStackCollection(
	ctx context.Context,
	database SQLDB,
	itemTable, extraTable, ownerColumn, ownerID, collection string,
	withCollection bool, lockRead ...bool,
) (map[string]repository.ItemStack, error) {
	suffix := " FOR UPDATE"
	if len(lockRead) > 0 && !lockRead[0] {
		suffix = ""
	}
	where := quoteSQLIdentifier(ownerColumn) + " = ?"
	args := []any{ownerID}
	if withCollection {
		where += " AND collection_name = ?"
		args = append(args, collection)
	}
	query := "SELECT entry_key, item_id, item_count, bind_flag, expire_at, raw_entry FROM " + itemTable + " WHERE " + where + " ORDER BY entry_key" + suffix
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var values map[string]repository.ItemStack
	{
		var key string
		var stack repository.ItemStack
		var expireAt sql.NullTime
		var rawEntry []byte
		dest := []any{&key, &stack.ItemID, &stack.Count, &stack.Bind, &expireAt, &rawEntry}
		for rows.Next() {
			stack = repository.ItemStack{}
			expireAt = sql.NullTime{}
			rawEntry = nil
			if err := rows.Scan(dest...); err != nil {
				rows.Close()
				return nil, err
			}
			stack.ExpireAt = scanTime(expireAt)
			stack.RawEntry = append([]byte(nil), rawEntry...)
			if values == nil {
				values = make(map[string]repository.ItemStack)
			}
			values[key] = stack
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	extraWhere := quoteSQLIdentifier(ownerColumn) + " = ?"
	extraArgs := []any{ownerID}
	if withCollection {
		extraWhere += " AND collection_name = ?"
		extraArgs = append(extraArgs, collection)
	}
	extraQuery := "SELECT entry_key, extra_key, extra_value FROM " + extraTable + " WHERE " + extraWhere + " ORDER BY entry_key, extra_key" + suffix
	extras, err := database.QueryContext(ctx, extraQuery, extraArgs...)
	if err != nil {
		return nil, err
	}
	{
		var entryKey, extraKey, extraValue string
		dest := []any{&entryKey, &extraKey, &extraValue}
		for extras.Next() {
			if err := extras.Scan(dest...); err != nil {
				extras.Close()
				return nil, err
			}
			stack, ok := values[entryKey]
			if !ok {
				continue
			}
			if stack.Extra == nil {
				stack.Extra = make(map[string]string)
			}
			stack.Extra[extraKey] = extraValue
			values[entryKey] = stack
		}
	}
	if err := extras.Err(); err != nil {
		extras.Close()
		return nil, err
	}
	if err := extras.Close(); err != nil {
		return nil, err
	}
	return values, nil
}
