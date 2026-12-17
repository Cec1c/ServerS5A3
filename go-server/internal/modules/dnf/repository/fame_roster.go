package repository

import "context"

// FameCharacterSummary holds the minimal active-character metadata needed to build
// the all-server Adventurer Fame leaderboard without hydrating full stats maps.
type FameCharacterSummary struct {
	CharacterID string
	AccountID   string
	Name        string
	Job         string
	Level       int
	GrowType    int
}

// FameCharacterRosterReader lists all non-deleted characters across shards for
// all-server Adventurer Fame ranking.
type FameCharacterRosterReader interface {
	ListActiveFameCharacters(ctx context.Context, limit int) ([]FameCharacterSummary, error)
}

func (s *RedisCachedCharStore) ListActiveFameCharacters(ctx context.Context, limit int) ([]FameCharacterSummary, error) {
	if s == nil || s.backing == nil {
		return nil, ErrRepoMissing
	}
	if reader, ok := s.backing.(FameCharacterRosterReader); ok {
		return reader.ListActiveFameCharacters(ctx, limit)
	}
	return nil, nil
}

// FameCharacterInputs is a read-only projection, not a record to persist.
// Only equipped pet attributes, artifact IDs/expiry and registered beads are loaded.
type FameCharacterInputs struct {
	Equipment       EquipmentRecord
	EquippedPet     *PetEntry
	PetArtifacts    map[string]ItemStack
	CollectBoxSlots map[string]ItemStack
}

type FameInputsBatchReader interface {
	LoadFameInputsBatch(context.Context, []string) (map[string]FameCharacterInputs, error)
}

func (s *RedisCachedCharStore) LoadFameInputsBatch(ctx context.Context, ids []string) (map[string]FameCharacterInputs, error) {
	if s == nil || s.backing == nil {
		return nil, ErrRepoMissing
	}
	if batch, ok := s.backing.(FameInputsBatchReader); ok {
		return batch.LoadFameInputsBatch(ctx, ids)
	}
	// A nil map without an error signals a non-batch backing store.
	return nil, nil
}
