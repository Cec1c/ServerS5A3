package dnfbridge

import (
	"context"
	"errors"
	r "longheng.io/server/internal/modules/dnf/repository"
	"testing"
)

type wave34MirrorReader struct {
	r.CharacterRepository
	row   r.CharacterRecord
	calls int
	err   error
}

func (s *wave34MirrorReader) LoadCharacterMirrorStats(_ context.Context, _ string, keys ...string) (r.CharacterMirrorStats, bool, error) {
	s.calls++
	return r.SelectCharacterMirrorStats(s.row, keys...), s.err == nil, s.err
}
func TestWave34CharacterMirrorMemo(t *testing.T) {
	ctx := context.Background()
	inner := &wave34MirrorReader{row: r.CharacterRecord{CharacterID: "19", AccountID: "a", Stats: map[string]int64{"gold": 42, "town_id": 38}}}
	memo := &repositoryMemo{}
	store := memoCharacterRepository{memo: memo, inner: inner}
	got, found, err := store.LoadCharacterMirrorStats(ctx, "19", "gold")
	if err != nil || !found || got.Stats["gold"] != 42 || inner.calls != 1 || len(memo.character) != 0 {
		t.Fatal(got, err, inner.calls)
	}
	memo.character = map[string]memoCharacterEntry{"19": {record: inner.row, found: true}}
	got, found, err = store.LoadCharacterMirrorStats(ctx, "19", "gold")
	got.Stats["gold"] = 999
	if err != nil || !found || inner.calls != 1 || inner.row.Stats["gold"] != 42 {
		t.Fatal(got, err, inner.calls)
	}
	memo.invalidate()
	_, _, _ = store.LoadCharacterMirrorStats(ctx, "19", "gold")
	if inner.calls != 2 {
		t.Fatal(inner.calls)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := store.LoadCharacterMirrorStats(cancelled, "19"); err != context.Canceled || inner.calls != 2 {
		t.Fatal(err)
	}
	inner.err = errors.New("narrow failure")
	if _, _, err := store.LoadCharacterMirrorStats(ctx, "19"); err != inner.err {
		t.Fatal(err)
	}
}
func TestWave34CharacterMirrorPartyCompletedOnly(t *testing.T) {
	ctx := context.Background()
	inner := &wave34MirrorReader{row: r.CharacterRecord{CharacterID: "19", Stats: map[string]int64{"gold": 42}}}
	cache := newPartyLoadingSnapshots()
	store := partyLoadingCharacterRepository{CharacterRepository: inner, cache: cache}
	_, _, err := store.LoadCharacterMirrorStats(ctx, "19", "gold")
	if err != nil || inner.calls != 1 || len(cache.characters) != 0 {
		t.Fatal(err, inner.calls)
	}
	entry := &partyLoadingRead[r.CharacterRecord]{done: make(chan struct{})}
	cache.characters["19"] = entry
	// An in-flight full load must not block or be read before publication.
	_, _, err = store.LoadCharacterMirrorStats(ctx, "19", "gold")
	if err != nil || inner.calls != 2 {
		t.Fatal(err, inner.calls)
	}
	entry.record = inner.row
	entry.found = true
	close(entry.done)
	got, found, err := store.LoadCharacterMirrorStats(ctx, "19", "gold")
	if err != nil || !found || inner.calls != 2 {
		t.Fatal(err, found, inner.calls)
	}
	got.Stats["gold"] = 999
	if entry.record.Stats["gold"] != 42 {
		t.Fatal("snapshot alias")
	}
	cache.invalidate()
	_, _, _ = store.LoadCharacterMirrorStats(ctx, "19", "gold")
	if inner.calls != 3 {
		t.Fatal(inner.calls)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := store.LoadCharacterMirrorStats(cancelled, "19"); err != context.Canceled {
		t.Fatal(err)
	}
}
