package repository

import "context"

type CharacterUserStateBits struct {
	AccountID string
	Value     int64
	Exists    bool
}
type CharacterUserStateBitsReader interface {
	LoadCharacterUserStateBits(context.Context, string) (CharacterUserStateBits, bool, error)
}

func LoadCharacterUserStateBits(ctx context.Context, store CharacterRepository, id string) (CharacterUserStateBits, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CharacterUserStateBits{}, false, err
	}
	if reader, ok := store.(CharacterUserStateBitsReader); ok {
		return reader.LoadCharacterUserStateBits(ctx, id)
	}
	record, found, err := store.Load(ctx, id)
	value, exists := record.Stats["user_state_bits"]
	return CharacterUserStateBits{AccountID: record.AccountID, Value: value, Exists: exists}, found, err
}
