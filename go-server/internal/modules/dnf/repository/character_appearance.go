package repository

import "context"

// CharacterAppearanceStatsReader is an optional fresh, read-only projection.
// Results contain only name-tag and clone-title stats, never a writable partial
// CharacterRecord. Adapters without it retain their full Load semantics.
type CharacterAppearanceStatsReader interface {
	LoadCharacterAppearanceStats(context.Context, string) (map[string]int64, bool, error)
}

func LoadCharacterAppearanceStats(ctx context.Context, store CharacterRepository, id string) (map[string]int64, bool, error) {
	if reader, ok := store.(CharacterAppearanceStatsReader); ok {
		return reader.LoadCharacterAppearanceStats(ctx, id)
	}
	record, found, err := store.Load(ctx, id)
	return record.Stats, found, err
}
