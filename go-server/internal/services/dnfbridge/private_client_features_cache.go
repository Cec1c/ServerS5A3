package dnfbridge

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	privateCombatCacheTTLEnv = "DNFBRIDGE_PRIVATE_COMBAT_CACHE_TTL_MS"
	// Mutating item operations invalidate on their incremental refresh path. A
	// short fallback TTL still bounds staleness for legacy paths that do not emit
	// that refresh.
	defaultPrivateCombatCacheTTL = 3000 * time.Millisecond
	maxPrivateCombatCacheTTL     = 30000 * time.Millisecond
	maxPrivateCombatCacheEntries = 2048
)

type privateCombatCacheKey struct {
	characterID uint16
	version     uint16
	action      byte
	slot        byte
	inDungeon   bool
	runToken    uint32
}

type privateCombatCacheEntry struct {
	expiresAt time.Time
	body      []byte
}

type privateCombatSnapshotCache struct {
	mu      sync.Mutex
	entries map[privateCombatCacheKey]privateCombatCacheEntry
}

func currentPrivateCombatCacheTTL() time.Duration {
	raw := strings.TrimSpace(os.Getenv(privateCombatCacheTTLEnv))
	if raw == "" {
		return defaultPrivateCombatCacheTTL
	}
	ms, err := strconv.Atoi(raw)
	if err != nil || ms <= 0 {
		return 0
	}
	ttl := time.Duration(ms) * time.Millisecond
	if ttl > maxPrivateCombatCacheTTL {
		return maxPrivateCombatCacheTTL
	}
	return ttl
}

func (c *privateCombatSnapshotCache) get(key privateCombatCacheKey, now time.Time) ([]byte, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) == 0 {
		return nil, false
	}
	entry, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !now.Before(entry.expiresAt) {
		delete(c.entries, key)
		return nil, false
	}
	out := make([]byte, len(entry.body))
	copy(out, entry.body)
	return out, true
}

func (c *privateCombatSnapshotCache) put(key privateCombatCacheKey, body []byte, now time.Time, ttl time.Duration) {
	if c == nil || ttl <= 0 || len(body) == 0 {
		return
	}
	stored := make([]byte, len(body))
	copy(stored, body)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[privateCombatCacheKey]privateCombatCacheEntry, 64)
	}
	if len(c.entries) >= maxPrivateCombatCacheEntries {
		for k, v := range c.entries {
			if !now.Before(v.expiresAt) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= maxPrivateCombatCacheEntries {
			clear(c.entries)
		}
	}
	c.entries[key] = privateCombatCacheEntry{
		expiresAt: now.Add(ttl),
		body:      stored,
	}
}

func (c *privateCombatSnapshotCache) invalidateCharacter(characterID uint16) {
	if c == nil || characterID == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) == 0 {
		return
	}
	for k := range c.entries {
		if k.characterID == characterID {
			delete(c.entries, k)
		}
	}
}

func (s *Service) invalidatePrivateCombatSnapshot(characterID uint16) {
	if s == nil || characterID == 0 {
		return
	}
	s.privateCombatCache.invalidateCharacter(characterID)
}

func privateCombatRunToken(p *gameSession) uint32 {
	if p == nil {
		return 0
	}
	p.dungeon.mu.Lock()
	token := uint32(p.dungeon.runToken)
	p.dungeon.mu.Unlock()
	return token
}
