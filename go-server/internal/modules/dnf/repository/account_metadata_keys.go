package repository

import "context"

// AccountMetadataKeysReader returns fresh read-only keys, never a writable account.
type AccountMetadataKeysReader interface {
	LoadAccountMetadataKeys(context.Context, string, ...string) (map[string]string, bool, error)
}

func SelectAccountMetadataKeys(values map[string]string, keys ...string) map[string]string {
	var out map[string]string
	for _, key := range keys {
		if value, ok := values[key]; ok {
			if out == nil {
				out = make(map[string]string)
			}
			out[key] = value
		}
	}
	return out
}
func LoadAccountMetadataKeys(ctx context.Context, store AccountRepository, id string, keys ...string) (map[string]string, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if reader, ok := store.(AccountMetadataKeysReader); ok {
		return reader.LoadAccountMetadataKeys(ctx, id, keys...)
	}
	record, found, err := store.Load(ctx, id)
	if err != nil || !found {
		return nil, found, err
	}
	return SelectAccountMetadataKeys(record.Metadata, keys...), true, nil
}
