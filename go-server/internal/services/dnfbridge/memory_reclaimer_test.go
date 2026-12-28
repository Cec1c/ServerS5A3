package dnfbridge

import (
	"runtime"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

func TestMemoryReclaimerLevelsCooldownAndCacheTrim(t *testing.T) {
	now := time.Unix(1000, 0)
	s := &Service{
		liveGameSessions: make(map[string]*gameSession),
		gameSessions:     make(map[uint16]*gameSession),
		privateCombatCache: privateCombatSnapshotCache{entries: map[privateCombatCacheKey]privateCombatCacheEntry{
			{characterID: 1}: {expiresAt: now.Add(-time.Second), body: []byte("expired")},
		}},
		clientGuildRosterCache: clientGuildRosterCache{
			entries: map[uint32]*clientGuildRosterEntry{1: {expiresAt: now.Add(-time.Second)}},
			grades:  map[uint32]*clientGuildGradeEntry{1: {expiresAt: now.Add(-time.Second)}},
		},
		tagTournamentSentRosters: map[currentTagTournamentRosterCacheKey]currentTagTournamentRosterCacheEntry{
			{account: "offline"}: {rows: []repo.CharacterRecord{{CharacterID: "1"}}},
		},
	}
	r := newMemoryReclaimer(s, nil)
	r.limit = memoryReclaimerDefault
	r.thresholds = [3]uint64{
		r.threshold(.50, memoryReclaimerL1Floor),
		r.threshold(.75, memoryReclaimerL2Floor),
		r.threshold(.90, memoryReclaimerL3Floor),
	}
	r.now = func() time.Time { return now }
	heap := uint64(4<<30 + 1)
	r.readMem = func(ms *runtime.MemStats) { ms.HeapInuse = heap }
	s.memoryReclaimer = r
	if level := r.sample(); level != 1 {
		t.Fatalf("L1 level=%d", level)
	}
	if len(s.privateCombatCache.entries) != 0 || len(s.clientGuildRosterCache.entries) != 0 || len(s.tagTournamentSentRosters) != 0 {
		t.Fatal("expired or offline cache entries were retained")
	}
	if level := r.sample(); level != 0 {
		t.Fatalf("cooldown level=%d", level)
	}
	freedOS, ranGC := 0, 0
	r.freeOS = func() { freedOS++ }
	r.runGC = func() { ranGC++ }
	now = now.Add(61 * time.Second)
	heap = 6<<30 + 1
	if level := r.sample(); level != 2 {
		t.Fatalf("L2 level=%d", level)
	}
	if freedOS != 0 {
		t.Fatalf("L2 freeOS without idle pages=%d", freedOS)
	}
	now = now.Add(61 * time.Second)
	heap = 8 << 30
	if level := r.sample(); level != 3 {
		t.Fatalf("L3 level=%d", level)
	}
	if ranGC != 0 || freedOS != 1 {
		t.Fatalf("L3 hooks gc=%d free=%d", ranGC, freedOS)
	}
	r.reclaim(3, now.Add(5*time.Second), runtime.MemStats{})
	if ranGC != 0 || freedOS != 1 {
		t.Fatalf("L3 cooldown hooks gc=%d free=%d", ranGC, freedOS)
	}
}
