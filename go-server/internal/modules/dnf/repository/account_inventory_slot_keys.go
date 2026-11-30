package repository

import "context"

// AccountInventorySlotKeys is read-only and cannot be passed to Save.
// Empty keys retain the full-load contract; nonempty keys select exact Go keys.
type AccountInventorySlotKeys struct {
	AccountID string
	Slots     map[string]ItemStack
}
type AccountInventorySlotKeysReader interface {
	LoadAccountInventorySlotKeys(context.Context, string, []string) (AccountInventorySlotKeys, bool, error)
}

func SelectAccountInventorySlotKeys(record AccountInventoryRecord, keys []string) AccountInventorySlotKeys {
	if len(keys) == 0 {
		return AccountInventorySlotKeys{record.AccountID, cloneItemMap(record.Slots)}
	}
	var selected map[string]ItemStack
	for _, key := range keys {
		if stack, ok := record.Slots[key]; ok {
			if selected == nil {
				selected = make(map[string]ItemStack)
			}
			selected[key] = stack
		}
	}
	return AccountInventorySlotKeys{record.AccountID, cloneItemMap(selected)}
}
func LoadAccountInventorySlotKeys(ctx context.Context, store AccountInventoryRepository, id string, keys []string) (AccountInventorySlotKeys, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return AccountInventorySlotKeys{}, false, err
	}
	if reader, ok := store.(AccountInventorySlotKeysReader); ok {
		return reader.LoadAccountInventorySlotKeys(ctx, id, keys)
	}
	record, found, err := store.Load(ctx, id)
	if err != nil {
		return AccountInventorySlotKeys{}, false, err
	}
	return SelectAccountInventorySlotKeys(record, keys), found, nil
}
