package dnfbridge

import (
	"context"
	r "longheng.io/server/internal/modules/dnf/repository"
)

// Only for pure metadata consumers. Never pass this projection to Save.
func loadReadOnlyAccountMetadata(ctx context.Context, store r.AccountRepository, id string, keys ...string) (r.AccountRecord, bool, error) {
	values, found, err := r.LoadAccountMetadataKeys(ctx, store, id, keys...)
	if err != nil || !found {
		return r.AccountRecord{}, found, err
	}
	return r.AccountRecord{AccountID: id, Metadata: values}, true, nil
}

// For pure readers that compare the actual persisted AccountID. Never Save this view.
func loadReadOnlyOwnedAccountMetadata(ctx context.Context, store r.AccountRepository, id string, keys ...string) (r.AccountRecord, bool, error) {
	projection, found, err := r.LoadAccountMetadataOwner(ctx, store, id, keys...)
	if err != nil || !found {
		return r.AccountRecord{}, found, err
	}
	return r.AccountRecord{AccountID: projection.AccountID, Metadata: projection.Metadata}, true, nil
}
