package dnfbridge

import (
	"context"
	"maps"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// Keep the same completed full snapshots (including known missing characters)
// as the single-row mirror readers. Only unresolved IDs reach the next store.
func (r memoCharacterRepository) LoadCharacterMirrorStatsBatch(ctx context.Context, ids []string, keys ...string) (map[string]dnfrepo.CharacterMirrorStats, error) {
	hits := make(map[string]dnfrepo.CharacterMirrorStats)
	var missing []string
	r.memo.mu.Lock()
	for _, id := range ids {
		entry, ok := r.memo.character[id]
		if !ok {
			missing = append(missing, id)
		} else if entry.found {
			hits[id] = dnfrepo.SelectCharacterMirrorStats(entry.record, keys...)
		}
	}
	r.memo.mu.Unlock()
	source := r.inner
	_, single := source.(dnfrepo.CharacterMirrorStatsReader)
	_, batch := source.(dnfrepo.CharacterMirrorStatsBatchReader)
	if !single && !batch {
		// A legacy store must load the whole character anyway. Keep that full
		// read available to subsequent ownership and actor-detail checks.
		source = struct{ dnfrepo.CharacterRepository }{r}
	}
	return completeRaidMirrorStats(ctx, hits, source, missing, keys)
}

func (r partyLoadingCharacterRepository) LoadCharacterMirrorStatsBatch(ctx context.Context, ids []string, keys ...string) (map[string]dnfrepo.CharacterMirrorStats, error) {
	hits := make(map[string]dnfrepo.CharacterMirrorStats)
	var missing []string
	r.cache.mu.Lock()
	for _, id := range ids {
		if entry := r.cache.characters[id]; entry != nil {
			select {
			case <-entry.done:
				if entry.err != nil {
					r.cache.mu.Unlock()
					return nil, entry.err
				}
				if entry.found {
					hits[id] = dnfrepo.SelectCharacterMirrorStats(entry.record, keys...)
				}
				continue
			default:
			}
		}
		missing = append(missing, id)
	}
	r.cache.mu.Unlock()
	return completeRaidMirrorStats(ctx, hits, r.CharacterRepository, missing, keys)
}

func completeRaidMirrorStats(ctx context.Context, hits map[string]dnfrepo.CharacterMirrorStats, source dnfrepo.CharacterRepository, missing, keys []string) (map[string]dnfrepo.CharacterMirrorStats, error) {
	rows, err := dnfrepo.LoadCharacterMirrorStatsBatch(ctx, source, missing, keys...)
	if err != nil { return nil, err }
	maps.Copy(hits, rows)
	return hits, nil
}
