package mysql

import (
	"context"
	"longheng.io/server/internal/modules/dnf/repository"
)

func (s *mysqlPetStore) petProjectionParent(ctx context.Context, id string) (string, bool, error) {
	table, err := s.router.readTable(mysqlPetTable, id)
	if err != nil {
		return "", false, err
	}
	var owner string
	if err = s.router.db.QueryRowContext(ctx, "SELECT character_id FROM "+table+" WHERE character_id = ?", id).Scan(&owner); err != nil {
		found, e := scanErr(err)
		return "", found, e
	}
	return owner, true, nil
}
func (s *mysqlPetStore) LoadPetArtifacts(ctx context.Context, id string) (repository.PetArtifacts, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return repository.PetArtifacts{}, false, err
	}
	if s.router.lockReads || s.trackGrowthChanges {
		record, found, err := s.Load(ctx, id)
		return repository.SelectPetArtifacts(record), found, err
	}
	owner, found, err := s.petProjectionParent(ctx, id)
	if err != nil || !found {
		return repository.PetArtifacts{}, found, err
	}
	table, err := s.router.readTable(mysqlPetArtifactsTable, id)
	if err != nil {
		return repository.PetArtifacts{}, false, err
	}
	extra, err := s.router.readTable(mysqlPetArtifactExtraTable, id)
	if err != nil {
		return repository.PetArtifacts{}, false, err
	}
	artifacts, err := loadItemStackCollection(ctx, s.router.db, table, extra, "character_id", id, "", false)
	if err != nil {
		return repository.PetArtifacts{}, false, err
	}
	return repository.PetArtifacts{CharacterID: owner, Artifacts: artifacts}, true, nil
}
func (s *mysqlPetStore) LoadPetEntry(ctx context.Context, id, key string) (repository.PetEntryProjection, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return repository.PetEntryProjection{}, false, err
	}
	if s.router.lockReads || s.trackGrowthChanges {
		record, found, err := s.Load(ctx, id)
		return repository.SelectPetEntry(record, key), found, err
	}
	owner, found, err := s.petProjectionParent(ctx, id)
	if err != nil || !found {
		return repository.PetEntryProjection{}, found, err
	}
	table, err := s.router.readTable(mysqlPetEntriesTable, id)
	if err != nil {
		return repository.PetEntryProjection{}, false, err
	}
	extra, err := s.router.readTable(mysqlPetExtraTable, id)
	if err != nil {
		return repository.PetEntryProjection{}, false, err
	}
	tokens, err := s.router.readTable(mysqlPetTokensTable, id)
	if err != nil {
		return repository.PetEntryProjection{}, false, err
	}
	entries, err := loadPetEntriesFiltered(ctx, s.router, table, extra, tokens, id, &key)
	if err != nil {
		return repository.PetEntryProjection{}, false, err
	}
	entry, exists := entries[key]
	return repository.PetEntryProjection{CharacterID: owner, Entry: entry, Exists: exists}, true, nil
}
