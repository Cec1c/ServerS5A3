package repository

import "context"

// InventoryItemOwner is a read-only projection for one requested item. A missing
// character has no map entry. An existing bag may have zero matching slots.
type InventoryItemOwner struct {
	AccountID string
	InventoryFound bool
	SlotCounts map[string]int64
}

// InventoryItemOwnerBatchReader is an optional capability of CharacterTrade,
// which owns both the character and inventory repositories. All returned owners
// and counts must come from one committed snapshot across the requested shards.
type InventoryItemOwnerBatchReader interface {
	LoadInventoryItemOwners(context.Context, []string, int64) (map[string]InventoryItemOwner,error)
}

// InventoryItemOwnerReadScope serializes legacy projected reads with aggregate
// commits on stores that provide a read boundary but lack a shard batch reader.
type InventoryItemOwnerReadScope interface {
	WithinInventoryItemOwnerRead(context.Context, func() error) error
}
