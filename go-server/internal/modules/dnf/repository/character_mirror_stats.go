package repository

import (
	"context"
	"time"
)

// CharacterMirrorStats is a fresh read-only projection, never a writable record.
type CharacterMirrorStats struct {
	CharacterID string
	AccountID   string
	Slot        int
	Name        string
	Job         string
	Level       int
	Stats       map[string]int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type CharacterMirrorStatsReader interface {
	LoadCharacterMirrorStats(context.Context, string, ...string) (CharacterMirrorStats, bool, error)
}

// Missing characters have no map entry. An error invalidates the whole read.
type CharacterMirrorStatsBatchReader interface {
	LoadCharacterMirrorStatsBatch(context.Context, []string, ...string) (map[string]CharacterMirrorStats, error)
}

func LoadCharacterMirrorStatsBatch(ctx context.Context, store CharacterRepository, ids []string, keys ...string) (map[string]CharacterMirrorStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil || len(ids) == 0 {
		return nil, err
	}
	keys = CharacterMirrorStatKeys(keys)
	if reader, ok := store.(CharacterMirrorStatsBatchReader); ok {
		return reader.LoadCharacterMirrorStatsBatch(ctx, ids, keys...)
	}
	return LoadCharacterMirrorStatsIndividually(ctx, store, ids, keys...)
}

// LoadCharacterMirrorStatsIndividually preserves the store's normal ownership,
// locking and stat-tracking behavior when a narrow batch is unavailable.
func LoadCharacterMirrorStatsIndividually(ctx context.Context, store CharacterRepository, ids []string, keys ...string) (map[string]CharacterMirrorStats, error) {
	rows := make(map[string]CharacterMirrorStats, len(ids))
	for _, id := range ids {
		row, found, err := LoadCharacterMirrorStats(ctx, store, id, keys...)
		if err != nil {
			return nil, err
		}
		if found {
			rows[id] = row
		}
	}
	return rows, nil
}

// CharacterMirrorStatKeys normalizes keys without modifying the caller's slice.
// Zero and one key need no allocation.
func CharacterMirrorStatKeys(keys []string) []string {
	if len(keys) == 0 {
		return nil
	}
	if len(keys) == 1 {
		if keys[0] == "" {
			return nil
		}
		return keys
	}
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		if key == "" {
			continue
		}
		duplicate := false
		for _, prior := range out {
			if prior == key {
				duplicate = true
				break
			}
		}
		if !duplicate {
			out = append(out, key)
		}
	}
	return out
}

func LoadCharacterMirrorStats(ctx context.Context, store CharacterRepository, id string, statKeys ...string) (CharacterMirrorStats, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CharacterMirrorStats{}, false, err
	}
	keys := CharacterMirrorStatKeys(statKeys)
	if reader, ok := store.(CharacterMirrorStatsReader); ok {
		return reader.LoadCharacterMirrorStats(ctx, id, keys...)
	}
	record, found, err := store.Load(ctx, id)
	return SelectCharacterMirrorStats(record, keys...), found, err
}

func SelectCharacterMirrorStats(record CharacterRecord, keys ...string) CharacterMirrorStats {
	out := CharacterMirrorStats{CharacterID: record.CharacterID, AccountID: record.AccountID, Slot: record.Slot, Name: record.Name, Job: record.Job, Level: record.Level, CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt}
	for _, key := range keys {
		if key == "" {
			continue
		}
		if value, ok := record.Stats[key]; ok {
			if out.Stats == nil {
				out.Stats = make(map[string]int64, len(keys))
			}
			out.Stats[key] = value
		}
	}
	return out
}
