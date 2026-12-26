package repository

import "context"

// CharacterIdentity cannot be saved as a partial CharacterRecord. It is only
// for existence and ownership checks; callers needing gameplay fields use Load.
type CharacterIdentity struct {
	CharacterID string
	AccountID   string
}

type CharacterIdentityReader interface {
	LoadCharacterIdentity(context.Context, string) (CharacterIdentity, bool, error)
}

func LoadCharacterIdentity(ctx context.Context, characters CharacterRepository, id string) (CharacterIdentity, bool, error) {
	if narrow, ok := characters.(CharacterIdentityReader); ok {
		return narrow.LoadCharacterIdentity(ctx, id)
	}
	record, found, err := characters.Load(ctx, id)
	return CharacterIdentity{CharacterID: record.CharacterID, AccountID: record.AccountID}, found, err
}

// CharacterSelectionIdentityReader returns only nondeleted account/slot rows.
// These rows must be reloaded before projecting or saving character state.
type CharacterSelectionIdentityReader interface {
	ListCharacterIdentities(context.Context, string, int) ([]CharacterRecord, error)
}

// AccountCharacterMirrorStatsReader is an explicit opt-in projection for
// account roster reads that need the visible identity plus a small, named set
// of mirror columns. It must never replace ListByAccount, whose full record
// contract remains the default for callers that may depend on extra stats,
// location, or roster state.
type AccountCharacterMirrorStatsReader interface {
	ListAccountCharacterMirrorStats(context.Context, string, int, ...string) ([]CharacterRecord, error)
}

func ListAccountCharacterMirrorStats(ctx context.Context, characters CharacterRepository, account string, limit int, statKeys ...string) ([]CharacterRecord, error) {
	if reader, ok := characters.(AccountCharacterMirrorStatsReader); ok {
		return reader.ListAccountCharacterMirrorStats(ctx, account, limit, statKeys...)
	}
	return characters.ListByAccount(ctx, account, limit)
}
