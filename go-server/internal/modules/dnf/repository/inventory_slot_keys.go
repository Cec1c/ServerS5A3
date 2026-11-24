package repository

import "context"

// InventorySlotKeys is a read-only projection, not a writable inventory record.
type InventorySlotKeys struct {
	CharacterID      string
	Slots, Warehouse map[string]ItemStack
}
type InventorySlotKeysReader interface {
	LoadInventorySlotKeys(context.Context, string, []string, []string) (InventorySlotKeys, bool, error)
}

func SelectInventorySlotKeys(record InventoryRecord, slots, warehouse []string) InventorySlotKeys {
	selectKeys := func(src map[string]ItemStack, keys []string) map[string]ItemStack {
		var result map[string]ItemStack
		for _, key := range keys {
			if value, ok := src[key]; ok {
				if result == nil {
					result = make(map[string]ItemStack)
				}
				result[key] = value
			}
		}
		return cloneItemMap(result)
	}
	return InventorySlotKeys{record.CharacterID, selectKeys(record.Slots, slots), selectKeys(record.Warehouse, warehouse)}
}
func LoadInventorySlotKeys(ctx context.Context, store InventoryRepository, id string, slots, warehouse []string) (InventorySlotKeys, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return InventorySlotKeys{}, false, err
	}
	if reader, ok := store.(InventorySlotKeysReader); ok {
		return reader.LoadInventorySlotKeys(ctx, id, slots, warehouse)
	}
	record, found, err := store.Load(ctx, id)
	if err != nil {
		return InventorySlotKeys{}, false, err
	}
	return SelectInventorySlotKeys(record, slots, warehouse), found, nil
}
