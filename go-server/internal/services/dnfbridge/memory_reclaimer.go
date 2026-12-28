package dnfbridge

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"longheng.io/server/internal/platform/metrics"
)

const (
	memoryReclaimerInterval = 15 * time.Second
	memoryReclaimerDefault  = uint64(8192) << 20
	memoryReclaimerL1Floor  = uint64(4) << 30
	memoryReclaimerL2Floor  = uint64(6) << 30
	memoryReclaimerL3Floor  = uint64(7.5 * float64(uint64(1)<<30))
)

var memoryReclaimerLevels = [...]string{"L1", "L2", "L3"}

type memoryReclaimer struct {
	service *Service

	mu         sync.Mutex
	last       [3]time.Time
	lastGC     time.Time
	readMem    func(*runtime.MemStats)
	now        func() time.Time
	freeOS     func()
	runGC      func()
	limit      uint64
	thresholds [3]uint64
	cooldowns  [3]time.Duration

	reclaims [3]atomic.Uint64
	freed    [3]atomic.Int64
}

func newMemoryReclaimer(service *Service, registry *metrics.Registry) *memoryReclaimer {
	r := &memoryReclaimer{
		service: service,
		readMem: runtime.ReadMemStats,
		now:     time.Now,
		freeOS:  debug.FreeOSMemory,
		runGC:   runtime.GC,
		limit:   currentMemorySoftLimit(),
	}
	r.thresholds = [3]uint64{
		memoryReclaimerThreshold("L1", r.threshold(.50, memoryReclaimerL1Floor)),
		memoryReclaimerThreshold("L2", r.threshold(.75, memoryReclaimerL2Floor)),
		memoryReclaimerThreshold("L3", r.threshold(.90, memoryReclaimerL3Floor)),
	}
	r.cooldowns = [3]time.Duration{
		memoryReclaimerCooldown("L1", 60*time.Second),
		memoryReclaimerCooldown("L2", 60*time.Second),
		memoryReclaimerCooldown("L3", 30*time.Second),
	}
	if registry != nil {
		registry.RegisterObserver("dnfbridge_memory_reclaimer", r.observe)
	}
	return r
}

func currentMemorySoftLimit() uint64 {
	limit := debug.SetMemoryLimit(-1)
	if limit > 0 && uint64(limit) < ^uint64(0)>>1 {
		return uint64(limit)
	}
	if raw := strings.TrimSpace(os.Getenv("DNFBRIDGE_MEMORY_SOFT_LIMIT_MB")); raw != "" {
		if mb, err := strconv.ParseUint(raw, 10, 64); err == nil && mb > 0 {
			return mb << 20
		}
	}
	return memoryReclaimerDefault
}

func memoryReclaimerEnv(level, suffix string) string {
	for _, name := range []string{
		fmt.Sprintf("DNFBRIDGE_MEMORY_RECLAIMER_%s_%s", level, suffix),
		fmt.Sprintf("DNFBRIDGE_MEMORY_RECLAIM_%s_%s", level, suffix),
		fmt.Sprintf("DNFBRIDGE_MEMORY_%s_%s", level, suffix),
	} {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value
		}
	}
	return ""
}

func memoryReclaimerThreshold(level string, fallback uint64) uint64 {
	if raw := memoryReclaimerEnv(level, "THRESHOLD_MB"); raw != "" {
		if mb, err := strconv.ParseUint(raw, 10, 64); err == nil && mb > 0 {
			return mb << 20
		}
	}
	return fallback
}

func memoryReclaimerCooldown(level string, fallback time.Duration) time.Duration {
	if raw := memoryReclaimerEnv(level, "COOLDOWN_SEC"); raw != "" {
		if seconds, err := strconv.ParseUint(raw, 10, 64); err == nil && seconds > 0 {
			return time.Duration(seconds) * time.Second
		}
	}
	return fallback
}

func (r *memoryReclaimer) start(ctx context.Context, wg *sync.WaitGroup) {
	if r == nil || ctx == nil || wg == nil {
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(memoryReclaimerInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.sample()
			}
		}
	}()
}

func (s *Service) startMemoryReclaimer(ctx context.Context) {
	if s == nil || s.memoryReclaimer == nil {
		return
	}
	s.memoryReclaimer.start(ctx, &s.wg)
}

func (r *memoryReclaimer) threshold(fraction float64, floor uint64) uint64 {
	limit := r.limit
	if limit == 0 {
		limit = memoryReclaimerDefault
	}
	value := uint64(float64(limit) * fraction)
	if value < floor && limit == memoryReclaimerDefault {
		return floor
	}
	return value
}

func (r *memoryReclaimer) sample() int {
	if r == nil || r.readMem == nil {
		return 0
	}
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	var ms runtime.MemStats
	r.readMem(&ms)
	level := 0
	thresholds := r.thresholds
	if thresholds[0] == 0 {
		thresholds = [3]uint64{
			r.threshold(.50, memoryReclaimerL1Floor),
			r.threshold(.75, memoryReclaimerL2Floor),
			r.threshold(.90, memoryReclaimerL3Floor),
		}
	}
	if uint64(ms.HeapInuse) >= thresholds[2] {
		level = 3
	} else if uint64(ms.HeapInuse) >= thresholds[1] {
		level = 2
	} else if uint64(ms.HeapInuse) >= thresholds[0] {
		level = 1
	}
	if level == 0 {
		return 0
	}
	cooldown := r.cooldowns[level-1]
	if cooldown <= 0 {
		cooldown = 60 * time.Second
		if level == 3 {
			cooldown = 30 * time.Second
		}
	}
	r.mu.Lock()
	if !r.last[level-1].IsZero() && now.Sub(r.last[level-1]) < cooldown {
		r.mu.Unlock()
		return 0
	}
	r.last[level-1] = now
	r.mu.Unlock()

	freed := r.reclaim(level, now, ms)
	r.reclaims[level-1].Add(1)
	r.freed[level-1].Add(freed)
	fields := []any{
		"level", memoryReclaimerLevels[level-1],
		"heap_alloc_mib", ms.HeapAlloc >> 20,
		"heap_inuse_mib", ms.HeapInuse >> 20,
		"heap_idle_mib", ms.HeapIdle >> 20,
		"live_sessions", r.liveSessions(),
		"timequeue_named", r.timeQueueCounts().named,
		"timequeue_pending", r.timeQueueCounts().pending,
		"freed_bytes", freed,
	}
	if r.service != nil {
		if level == 3 {
			r.service.logError("dnfbridge memory reclaimer emergency reclaim", fields...)
		} else if level == 2 {
			r.service.logWarn("dnfbridge memory reclaimer reclaim", fields...)
		} else {
			r.service.logInfo("dnfbridge memory reclaimer trim", fields...)
		}
	}
	return level
}

func (r *memoryReclaimer) reclaim(level int, now time.Time, ms runtime.MemStats) int64 {
	if r.service == nil {
		return 0
	}
	freed := r.service.reclaimPrivateCombatCache(now, level >= 3)
	freed += r.service.reclaimClientGuildRosterCache(now, level >= 3)
	freed += r.service.reclaimTagTournamentRosters()
	r.service.worldMapMu.RLock()
	table := r.service.worldMapTable
	r.service.worldMapMu.RUnlock()
	if table != nil {
		if level == 1 {
			freed += table.TrimNonPinned(.5)
		} else {
			freed += table.TrimNonPinned(0)
		}
	}
	if level == 2 && ms.HeapIdle > ms.HeapReleased && ms.HeapIdle-ms.HeapReleased >= 512<<20 && r.freeOS != nil {
		r.freeOS()
	}
	if level >= 3 {
		r.mu.Lock()
		shouldGC := r.lastGC.IsZero() || now.Sub(r.lastGC) >= 10*time.Second
		if shouldGC {
			r.lastGC = now
		}
		r.mu.Unlock()
		if shouldGC {
			if r.freeOS != nil {
				r.freeOS()
			} else if r.runGC != nil {
				r.runGC()
			}
		}
	}
	return freed
}

func (s *Service) reclaimPrivateCombatCache(now time.Time, all bool) int64 {
	s.privateCombatCache.mu.Lock()
	defer s.privateCombatCache.mu.Unlock()
	var freed int64
	for key, entry := range s.privateCombatCache.entries {
		if all || !now.Before(entry.expiresAt) {
			freed += int64(len(entry.body))
			delete(s.privateCombatCache.entries, key)
		}
	}
	return freed
}

func (s *Service) reclaimClientGuildRosterCache(now time.Time, all bool) int64 {
	c := &s.clientGuildRosterCache
	c.mu.Lock()
	defer c.mu.Unlock()
	var freed int64
	for id, entry := range c.entries {
		if entry == nil || all || !now.Before(entry.expiresAt) {
			if entry != nil && entry.g != nil {
				freed += int64(len(entry.g.Members)) * 256
			}
			delete(c.entries, id)
		}
	}
	for id, entry := range c.grades {
		if entry == nil || all || !now.Before(entry.expiresAt) {
			if entry != nil {
				freed += int64(len(entry.chunks)) * 64
			}
			delete(c.grades, id)
		}
	}
	return freed
}

func (s *Service) reclaimTagTournamentRosters() int64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	active := make(map[string]struct{})
	for _, session := range s.liveGameSessions {
		if session != nil && session.accountID != "" && !session.loginRevoked.Load() {
			active[session.accountID] = struct{}{}
		}
	}
	for _, session := range s.gameSessions {
		if session != nil && session.accountID != "" && !session.loginRevoked.Load() {
			active[session.accountID] = struct{}{}
		}
	}
	var freed int64
	for key, entry := range s.tagTournamentSentRosters {
		if _, ok := active[key.account]; ok {
			continue
		}
		freed += int64(len(entry.rows)) * 128
		delete(s.tagTournamentSentRosters, key)
	}
	return freed
}

func (r *memoryReclaimer) liveSessions() int {
	if r == nil || r.service == nil {
		return 0
	}
	r.service.mu.Lock()
	defer r.service.mu.Unlock()
	return len(r.service.liveGameSessions)
}

type memoryReclaimerTimeQueueSnapshot struct{ named, pending int }

func (r *memoryReclaimer) timeQueueCounts() memoryReclaimerTimeQueueSnapshot {
	if r == nil || r.service == nil {
		return memoryReclaimerTimeQueueSnapshot{}
	}
	r.service.gameplayTimersMu.Lock()
	queue := r.service.gameplayTimers
	r.service.gameplayTimersMu.Unlock()
	if process, ok := queue.(*processGameplayTimeQueue); ok && process != nil && process.queue != nil {
		snapshot := process.queue.Snapshot()
		return memoryReclaimerTimeQueueSnapshot{named: snapshot.Named, pending: snapshot.Pending}
	}
	return memoryReclaimerTimeQueueSnapshot{}
}

func (r *memoryReclaimer) observe(registry *metrics.Registry) {
	if r == nil || registry == nil {
		return
	}
	for index, level := range memoryReclaimerLevels {
		registry.SetCounter("dnfbridge_memory_reclaim_total", map[string]string{"level": level}, int64(r.reclaims[index].Load()))
		registry.SetCounter("dnfbridge_memory_reclaim_freed_bytes_total", map[string]string{"level": level}, r.freed[index].Load())
	}
	registry.SetGauge("dnfbridge_live_game_sessions", nil, int64(r.liveSessions()))
	queue := r.timeQueueCounts()
	registry.SetGauge("dnfbridge_timequeue_named", nil, int64(queue.named))
	registry.SetGauge("dnfbridge_timequeue_pending", nil, int64(queue.pending))
	if r.service != nil {
		registry.SetCounter("dnfbridge_transient_packet_errors_total", nil, int64(r.service.transientPacketErrors.Load()))
	}
}
