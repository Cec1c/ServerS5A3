package mysql

import (
	"context"
	"maps"
	"sort"

	"longheng.io/server/internal/modules/dnf/repository"
)

// changedAccountItemKeys includes inserts, removals and every changed instance
// field (including raw bytes and extra). Comparing the authoritative before and
// after maps also covers redirected auto-stack destinations and split moves.
func changedAccountItemKeys(before, after map[string]repository.ItemStack) []string {
	keys := make([]string, 0)
	for key, previous := range before {
		current, found := after[key]
		if !found || !itemStackEqual(previous, current) {
			keys = append(keys, key)
		}
	}
	for key := range after {
		if _, found := before[key]; !found {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

func (s *mysqlBagStore) saveAccountTransactionCollection(ctx context.Context, database SQLDB, itemsTable, extraTable string, record repository.InventoryRecord, field repository.InventoryField) error {
	values := record.Slots
	if field == repository.InventoryFieldWarehouse {
		values = record.Warehouse
	}
	if s.trackSlotChanges {
		beforeSnapshot, ok := s.inventorySnapshot(record.CharacterID)
		if !ok {
			return replaceItemStackCollection(ctx, database, itemsTable, extraTable, "character_id", record.CharacterID, string(field), true, values)
		}
		before := beforeSnapshot.Slots
		if field == repository.InventoryFieldWarehouse {
			before = beforeSnapshot.Warehouse
		}
		keys := changedAccountItemKeys(before, values)
		if len(keys) == 0 {
			return nil
		}
		return replaceItemStackKeys(ctx, database, itemsTable, extraTable, "character_id", record.CharacterID, string(field), true, values, keys)
	}
	return replaceItemStackCollection(ctx, database, itemsTable, extraTable, "character_id", record.CharacterID, string(field), true, values)
}

// A partial save must not advance the baseline of an unsaved collection. A
// save without a prior successful Load cannot create a complete before-image.
func (s *mysqlBagStore) rememberAccountTransactionFields(record repository.InventoryRecord, fields []repository.InventoryField) {
	snapshot, ok := s.inventorySnapshot(record.CharacterID)
	if !ok {
		return
	}
	for _, field := range fields {
		switch field {
		case repository.InventoryFieldSlots:
			snapshot.Slots = repository.CloneInventory(repository.InventoryRecord{Slots: record.Slots}).Slots
		case repository.InventoryFieldWarehouse:
			snapshot.Warehouse = repository.CloneInventory(repository.InventoryRecord{Warehouse: record.Warehouse}).Warehouse
		}
	}
	snapshot.UpdatedAt = record.UpdatedAt
	s.storeInventorySnapshot(record.CharacterID, snapshot)
}

// Only advance keys actually persisted by a successful slot-delta write.
// Other in-memory edits and the other collection remain dirty against the last
// known database state, including inserts and removals.
func (s *mysqlBagStore) rememberAccountTransactionKeys(record repository.InventoryRecord, field repository.InventoryField, keys []string) {
	snapshot, ok := s.inventorySnapshot(record.CharacterID)
	if !ok {
		return
	}
	var before, after map[string]repository.ItemStack
	switch field {
	case repository.InventoryFieldSlots:
		if snapshot.Slots == nil {
			snapshot.Slots = make(map[string]repository.ItemStack)
		}
		before, after = snapshot.Slots, record.Slots
	case repository.InventoryFieldWarehouse:
		if snapshot.Warehouse == nil {
			snapshot.Warehouse = make(map[string]repository.ItemStack)
		}
		before, after = snapshot.Warehouse, record.Warehouse
	default:
		return
	}
	for _, key := range keys {
		if value, ok := after[key]; ok {
			// Copy only persisted items, retaining isolation from caller edits.
			value.RawEntry = append([]byte(nil), value.RawEntry...)
			if len(value.Extra) == 0 {
				value.Extra = nil
			} else {
				value.Extra = maps.Clone(value.Extra)
			}
			before[key] = value
		} else {
			delete(before, key)
		}
	}
	snapshot.UpdatedAt = record.UpdatedAt
	s.storeInventorySnapshot(record.CharacterID, snapshot)
}

func (s *mysqlBagStore) inventorySnapshot(characterID string) (repository.InventoryRecord, bool) {
	// Existing callers clear the legacy alias to explicitly discard the only
	// before-image. Preserve that signal for single-role transactions while the
	// map remains authoritative once multiple roles are loaded.
	if s.loadedSnapshot == nil && len(s.loadedSnapshots) == 1 {
		return repository.InventoryRecord{}, false
	}
	if s.loadedSnapshots != nil {
		if snapshot, ok := s.loadedSnapshots[characterID]; ok {
			return snapshot, true
		}
	}
	if s.loadedSnapshot != nil && s.loadedSnapshot.CharacterID == characterID {
		return *s.loadedSnapshot, true
	}
	return repository.InventoryRecord{}, false
}

func (s *mysqlBagStore) storeInventorySnapshot(characterID string, snapshot repository.InventoryRecord) {
	if s.loadedSnapshots == nil {
		s.loadedSnapshots = make(map[string]repository.InventoryRecord)
	}
	s.loadedSnapshots[characterID] = snapshot
	if s.loadedSnapshot != nil && s.loadedSnapshot.CharacterID == characterID {
		*s.loadedSnapshot = snapshot
	}
}
