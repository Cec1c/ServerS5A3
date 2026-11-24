package mysql

import (
	"bytes"
	"longheng.io/server/internal/modules/dnf/repository"
	"maps"
	"reflect"
	"slices"
	"time"
)

// Preserve DeepEqual's nil/empty distinction for persisted instance fields.
func equalBytes(a, b []byte) bool { return (a == nil) == (b == nil) && bytes.Equal(a, b) }
func equalMap[K comparable, V comparable](a, b map[K]V) bool {
	return (a == nil) == (b == nil) && maps.Equal(a, b)
}
func equalSlice[T comparable](a, b []T) bool { return (a == nil) == (b == nil) && slices.Equal(a, b) }

// SQL timestamps normally share a Location. Distinct but structurally identical
// Locations also compared equal before this optimization; preserve that rare case.
func exactTimeEqual(a, b time.Time) bool {
	if a == b {
		return true
	}
	if a.Location() == b.Location() {
		return false
	}
	return reflect.DeepEqual(a, b)
}
func itemStackEqual(a, b repository.ItemStack) bool {
	return a.ItemID == b.ItemID && a.Count == b.Count && a.Bind == b.Bind && exactTimeEqual(a.ExpireAt, b.ExpireAt) && equalBytes(a.RawEntry, b.RawEntry) && equalMap(a.Extra, b.Extra)
}
func equipmentEntryEqual(a, b repository.EquipmentEntry) bool {
	return a.SlotIndex == b.SlotIndex && a.ItemID == b.ItemID && a.Bind == b.Bind && exactTimeEqual(a.ExpireAt, b.ExpireAt) && equalBytes(a.RawEntry, b.RawEntry) && equalMap(a.Extra, b.Extra)
}
func petEntryEqual(a, b repository.PetEntry) bool {
	return a.PetKey == b.PetKey && a.CreatureKey == b.CreatureKey && a.ItemID == b.ItemID && a.SourceListType == b.SourceListType && a.SourceSlotIndex == b.SourceSlotIndex && a.Name == b.Name && equalBytes(a.NameRaw, b.NameRaw) && a.Satiety == b.Satiety && a.SatietyMicros == b.SatietyMicros && a.ModeFlag == b.ModeFlag && a.Mode1Field0A == b.Mode1Field0A && a.Mode1Field0B == b.Mode1Field0B && a.Level == b.Level && a.Exp == b.Exp && a.TailFlag == b.TailFlag && equalMap(a.AppliedClearTokens, b.AppliedClearTokens) && equalSlice(a.AppliedClearTokenOrder, b.AppliedClearTokenOrder) && equalBytes(a.RawEntry, b.RawEntry) && equalMap(a.Extra, b.Extra)
}

// Pet artifacts use ItemStack, not a separate PetArtifact record.
func petArtifactEqual(a, b repository.ItemStack) bool { return itemStackEqual(a, b) }
func petArtifactsEqual(a, b map[string]repository.ItemStack) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for key, entry := range a {
		other, ok := b[key]
		if !ok || !petArtifactEqual(entry, other) {
			return false
		}
	}
	return true
}
