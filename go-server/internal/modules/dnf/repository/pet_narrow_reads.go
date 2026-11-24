package repository

import "context"

type PetArtifacts struct {
	CharacterID string
	Artifacts   map[string]ItemStack
}

// PetEntryProjection preserves parent existence separately from entry existence.
// Neither projection can be passed to PetRepository.Save.
type PetEntryProjection struct {
	CharacterID string
	Entry       PetEntry
	Exists      bool
}
type PetArtifactsReader interface {
	LoadPetArtifacts(context.Context, string) (PetArtifacts, bool, error)
}
type PetEntryReader interface {
	LoadPetEntry(context.Context, string, string) (PetEntryProjection, bool, error)
}

func SelectPetArtifacts(record PetRecord) PetArtifacts {
	return PetArtifacts{record.CharacterID, cloneItemMap(record.Artifacts)}
}
func SelectPetEntry(record PetRecord, key string) PetEntryProjection {
	entry, exists := record.Entries[key]
	if exists {
		entry = ClonePet(PetRecord{Entries: map[string]PetEntry{key: entry}}).Entries[key]
	}
	return PetEntryProjection{record.CharacterID, entry, exists}
}
func LoadPetArtifacts(ctx context.Context, store PetRepository, id string) (PetArtifacts, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return PetArtifacts{}, false, err
	}
	if reader, ok := store.(PetArtifactsReader); ok {
		return reader.LoadPetArtifacts(ctx, id)
	}
	record, found, err := store.Load(ctx, id)
	if err != nil {
		return PetArtifacts{}, false, err
	}
	return SelectPetArtifacts(record), found, nil
}
func LoadPetEntry(ctx context.Context, store PetRepository, id, key string) (PetEntryProjection, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return PetEntryProjection{}, false, err
	}
	if reader, ok := store.(PetEntryReader); ok {
		return reader.LoadPetEntry(ctx, id, key)
	}
	record, found, err := store.Load(ctx, id)
	if err != nil {
		return PetEntryProjection{}, false, err
	}
	return SelectPetEntry(record, key), found, nil
}
