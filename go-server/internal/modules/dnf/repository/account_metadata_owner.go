package repository

import "context"

// AccountMetadataOwner preserves the persisted owner; it is not a writable account.
type AccountMetadataOwner struct {
	AccountID string
	Metadata  map[string]string
}
type AccountMetadataOwnerReader interface {
	LoadAccountMetadataOwner(context.Context, string, ...string) (AccountMetadataOwner, bool, error)
}

func LoadAccountMetadataOwner(ctx context.Context, store AccountRepository, id string, keys ...string) (AccountMetadataOwner, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return AccountMetadataOwner{}, false, err
	}
	if reader, ok := store.(AccountMetadataOwnerReader); ok {
		return reader.LoadAccountMetadataOwner(ctx, id, keys...)
	}
	record, found, err := store.Load(ctx, id)
	if err != nil {
		return AccountMetadataOwner{}, false, err
	}
	return AccountMetadataOwner{record.AccountID, SelectAccountMetadataKeys(record.Metadata, keys...)}, found, nil
}
