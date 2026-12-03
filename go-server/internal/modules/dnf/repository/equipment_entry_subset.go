package repository

import "context"

// EquipmentEntrySubset is a fresh read-only projection, never a writable before-image.
type EquipmentEntrySubset struct {
	CharacterID string
	Entries     map[string]EquipmentEntry
}
type EquipmentEntrySubsetReader interface {
	LoadEquipmentEntrySubset(context.Context, string, []string, []int) (EquipmentEntrySubset, bool, error)
}

// EquipmentSlotLockedReader reads the parent equipment row plus a single slot
// (and that slot's extra rows) under the caller's transaction lock semantics,
// without scanning unrelated worn slots. Callers that use this path must not
// perform full-container Save/SaveFields overwrites of EquipmentFieldEntries.
type EquipmentSlotLockedReader interface {
	LoadEquipmentSlot(context.Context, string, int) (EquipmentRecord, bool, error)
}

func SelectEquipmentEntrySubset(record EquipmentRecord, keys []string, slots []int) EquipmentEntrySubset {
	wantedKeys := make(map[string]bool, len(keys))
	for _, key := range keys {
		wantedKeys[key] = true
	}
	wantedSlots := make(map[int]bool, len(slots))
	for _, slot := range slots {
		wantedSlots[slot] = true
	}
	var entries map[string]EquipmentEntry
	for key, entry := range record.Entries {
		if wantedKeys[key] || wantedSlots[int(entry.SlotIndex)] {
			if entries == nil {
				entries = make(map[string]EquipmentEntry)
			}
			entries[key] = entry
		}
	}
	return EquipmentEntrySubset{record.CharacterID, CloneEquipment(EquipmentRecord{Entries: entries}).Entries}
}
func LoadEquipmentEntrySubset(ctx context.Context, store EquipmentRepository, id string, keys []string, slots []int) (EquipmentEntrySubset, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return EquipmentEntrySubset{}, false, err
	}
	if reader, ok := store.(EquipmentEntrySubsetReader); ok {
		return reader.LoadEquipmentEntrySubset(ctx, id, keys, slots)
	}
	record, found, err := store.Load(ctx, id)
	if err != nil {
		return EquipmentEntrySubset{}, false, err
	}
	return SelectEquipmentEntrySubset(record, keys, slots), found, nil
}
func LoadEquipmentEntryKeys(ctx context.Context, store EquipmentRepository, id string, keys ...string) (EquipmentEntrySubset, bool, error) {
	return LoadEquipmentEntrySubset(ctx, store, id, keys, nil)
}
func LoadEquipmentEntriesBySlots(ctx context.Context, store EquipmentRepository, id string, slots ...int) (EquipmentEntrySubset, bool, error) {
	return LoadEquipmentEntrySubset(ctx, store, id, nil, slots)
}

func LoadEquipmentSlot(ctx context.Context, store EquipmentRepository, id string, slot int) (EquipmentRecord, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return EquipmentRecord{}, false, err
	}
	if reader, ok := store.(EquipmentSlotLockedReader); ok {
		return reader.LoadEquipmentSlot(ctx, id, slot)
	}
	return store.Load(ctx, id)
}
