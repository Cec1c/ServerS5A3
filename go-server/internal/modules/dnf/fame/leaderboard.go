package fame

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// LeaderboardEntry represents one ranked character on the all-server fame leaderboard.
type LeaderboardEntry struct {
	Rank        int       `json:"rank"`
	CharacterID string    `json:"characterId"`
	Name        string    `json:"name"`
	Job         int       `json:"job"`
	Profession  string    `json:"profession"`
	Level       int       `json:"level"`
	Total       int       `json:"total"`
	Core        int       `json:"core"`
	Other       int       `json:"other"`
	RankIndex   int       `json:"rankIndex"`
	RankName    string    `json:"rankName"`
	Categories  [8]uint16 `json:"categories"`
	UpdatedAt   int64     `json:"updatedAt"`
}

// LeaderboardQuery filters and paginates the all-server leaderboard.
type LeaderboardQuery struct {
	SelfCharacterID string
	Search          string
	Profession      string
	RankIndex       int // -1 for all tiers, 0..6 for a specific tier
	Page            int
	PageSize        int
}

// LeaderboardPage is the JSON response payload returned to the in-game WebView.
type LeaderboardPage struct {
	TotalPlayers    int                `json:"totalPlayers"`
	FilteredPlayers int                `json:"filteredPlayers"`
	Page            int                `json:"page"`
	PageSize        int                `json:"pageSize"`
	TotalPages      int                `json:"totalPages"`
	UpdatedAt       int64              `json:"updatedAt"`
	TierCounts      [7]int             `json:"tierCounts"`
	RankNames       []string           `json:"rankNames"`
	RankThresholds  []int              `json:"rankThresholds"`
	Professions     []string           `json:"professions"`
	Self            *LeaderboardEntry  `json:"self,omitempty"`
	Items           []LeaderboardEntry `json:"items"`
}

// Leaderboard maintains a thread-safe, deterministically ranked view of all characters' fame.
type Leaderboard struct {
	mu        sync.Mutex
	upsertSeq uint64
	byCharID  map[string]leaderboardRecord
	snap      atomic.Pointer[rankedSnapshot]
}

// Keep publication order private to the writer, separate from wall time and JSON.
type leaderboardRecord struct {
	entry LeaderboardEntry
	seq   uint64
}

// Only timestamps can change without a new ranking. Keep them outside the
// immutable entries so readers never race a refresh of an unchanged score.
type rankedSnapshot struct {
	ranked      []LeaderboardEntry
	rankPosByID map[string]int
	updated     []atomic.Int64
	tierCounts  [7]int
	professions []string
	syncedAt    time.Time
}

func NewLeaderboard() *Leaderboard { return &Leaderboard{} }

func (l *Leaderboard) snapshot() *rankedSnapshot {
	if l != nil {
		return l.snap.Load()
	}
	return nil
}

func (l *Leaderboard) LastSyncedAt() time.Time {
	if s := l.snapshot(); s != nil {
		return s.syncedAt
	}
	return time.Time{}
}

func (l *Leaderboard) Count() int {
	if s := l.snapshot(); s != nil {
		return len(s.ranked)
	}
	return 0
}

func (s *rankedSnapshot) lookup(id string) (LeaderboardEntry, bool) {
	if s != nil {
		if i, ok := s.rankPosByID[strings.TrimSpace(id)]; ok {
			e := s.ranked[i]
			e.UpdatedAt = s.updated[i].Load()
			return e, true
		}
	}
	return LeaderboardEntry{}, false
}

func (l *Leaderboard) Lookup(id string) (LeaderboardEntry, bool) { return l.snapshot().lookup(id) }

func normalizeEntry(e LeaderboardEntry) LeaderboardEntry {
	e.CharacterID = strings.TrimSpace(e.CharacterID)
	e.Name = strings.TrimSpace(e.Name)
	e.Profession = strings.TrimSpace(e.Profession)
	e.Rank = 0
	e.RankIndex = min(6, max(0, e.RankIndex))
	if e.RankName == "" {
		e.RankName = RankNames[e.RankIndex]
	}
	return e
}

// Upsert publishes changes synchronously, without locking readers.
func (l *Leaderboard) Upsert(entry LeaderboardEntry) {
	entry = normalizeEntry(entry)
	id := entry.CharacterID
	if l == nil || id == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byCharID == nil {
		l.byCharID = make(map[string]leaderboardRecord)
	}
	prev, exists := l.byCharID[id]
	// Even a timestamp-only refresh supersedes an in-flight scan.
	l.upsertSeq++
	l.byCharID[id] = leaderboardRecord{entry: entry, seq: l.upsertSeq}
	prev.entry.UpdatedAt = entry.UpdatedAt
	if exists && prev.entry == entry {
		snap := l.snap.Load()
		snap.updated[snap.rankPosByID[id]].Store(entry.UpdatedAt)
		return
	}
	l.snap.Store(buildSnapshot(l.byCharID, l.LastSyncedAt()))
}

// UpsertSeq captures the write order before the first roster or input read.
func (l *Leaderboard) UpsertSeq() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.upsertSeq
}

// ReplaceAll publishes an already available roster. Background scans must
// capture UpsertSeq before reading their inputs and call ReplaceAllSince.
func (l *Leaderboard) ReplaceAll(entries []LeaderboardEntry, syncedAt time.Time) {
	if l != nil {
		_ = l.ReplaceAllSince(context.Background(), l.UpsertSeq(), entries, syncedAt, nil)
	}
}

// ReplaceAllSince preserves online writes after scanSeq, including characters
// absent from the earlier roster. Explicit exclusions override those writes.
// The next scan starts at or beyond their sequence and can retire missing IDs.
func (l *Leaderboard) ReplaceAllSince(ctx context.Context, scanSeq uint64, entries []LeaderboardEntry, syncedAt time.Time, excluded map[string]bool) error {
	next := make(map[string]leaderboardRecord, len(entries))
	for _, e := range entries {
		e = normalizeEntry(e)
		if e.CharacterID != "" && !excluded[e.CharacterID] {
			next[e.CharacterID] = leaderboardRecord{entry: e}
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		if l.upsertSeq != scanSeq {
			for id, cur := range l.byCharID {
				if cur.seq > scanSeq && !excluded[id] {
					next[id] = cur
				}
			}
			scanSeq = l.upsertSeq
		}
		// Sort the private copy without blocking writers. If another write
		// wins during the sort, merge just the newer writes and retry.
		l.mu.Unlock()
		snap := buildSnapshot(next, syncedAt)
		l.mu.Lock()
		if l.upsertSeq != scanSeq {
			l.mu.Unlock()
			continue
		}
		defer l.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		l.byCharID = next
		l.snap.Store(snap)
		return nil
	}
}

func buildSnapshot(byID map[string]leaderboardRecord, syncedAt time.Time) *rankedSnapshot {
	ranked := make([]LeaderboardEntry, 0, len(byID))
	var tiers [7]int
	profSet := make(map[string]struct{})
	for _, record := range byID {
		entry := record.entry
		if entry.RankIndex >= 0 && entry.RankIndex < 7 {
			tiers[entry.RankIndex]++
		}
		if prof := strings.TrimSpace(entry.Profession); prof != "" {
			profSet[prof] = struct{}{}
		}
		ranked = append(ranked, entry)
	}
	profs := make([]string, 0, len(profSet))
	for prof := range profSet {
		profs = append(profs, prof)
	}
	sort.Strings(profs)
	sort.Slice(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.Total != b.Total {
			return a.Total > b.Total
		}
		if a.Core != b.Core {
			return a.Core > b.Core
		}
		if a.Level != b.Level {
			return a.Level > b.Level
		}
		ai, aErr := strconv.ParseInt(a.CharacterID, 10, 64)
		bi, bErr := strconv.ParseInt(b.CharacterID, 10, 64)
		if aErr == nil && bErr == nil && ai != bi {
			return ai < bi
		}
		return a.CharacterID < b.CharacterID
	})
	pos := make(map[string]int, len(ranked))
	updated := make([]atomic.Int64, len(ranked))
	for i := range ranked {
		updated[i].Store(ranked[i].UpdatedAt)
		ranked[i].Rank = i + 1
		pos[ranked[i].CharacterID] = i
	}
	return &rankedSnapshot{ranked: ranked, rankPosByID: pos, updated: updated, tierCounts: tiers, professions: profs, syncedAt: syncedAt}
}

// Query returns a paginated, optionally filtered leaderboard view plus the caller's own rank card.
func (l *Leaderboard) Query(q LeaderboardQuery, rules Rules) LeaderboardPage {
	r := rules.Normalize()
	pageSize := q.PageSize
	if pageSize <= 0 {
		pageSize = 10
	}
	if pageSize > 50 {
		pageSize = 50
	}
	page := q.Page
	if page <= 0 {
		page = 1
	}

	out := LeaderboardPage{
		Page:           page,
		PageSize:       pageSize,
		TotalPages:     1,
		RankNames:      slices.Clone(r.RankNames),
		RankThresholds: slices.Clone(r.RankThresholds),
		Items:          []LeaderboardEntry{},
	}
	snap := l.snapshot()
	if snap == nil {
		return out
	}
	ranked := snap.ranked
	out.TotalPlayers = len(ranked)
	out.TierCounts = snap.tierCounts
	out.Professions = slices.Clone(snap.professions)
	if !snap.syncedAt.IsZero() {
		out.UpdatedAt = snap.syncedAt.Unix()
	}
	if self, ok := snap.lookup(q.SelfCharacterID); ok {
		out.Self = &self
	}
	needle := strings.ToLower(strings.TrimSpace(q.Search))
	profFilter := strings.TrimSpace(q.Profession)
	filterTier := q.RankIndex >= 0 && q.RankIndex < 7

	var filtered []LeaderboardEntry
	if needle == "" && profFilter == "" && !filterTier {
		filtered = ranked
	} else {
		filtered = make([]LeaderboardEntry, 0, min(len(ranked), 64))
		for _, item := range ranked {
			if filterTier && item.RankIndex != q.RankIndex {
				continue
			}
			if profFilter != "" && !strings.EqualFold(strings.TrimSpace(item.Profession), profFilter) {
				continue
			}
			if needle != "" {
				nameMatch := strings.Contains(strings.ToLower(item.Name), needle)
				profMatch := strings.Contains(strings.ToLower(item.Profession), needle)
				rankMatch := strings.Contains(strings.ToLower(item.RankName), needle)
				if !nameMatch && !profMatch && !rankMatch {
					continue
				}
			}
			filtered = append(filtered, item)
		}
	}

	out.FilteredPlayers = len(filtered)
	totalPages := (len(filtered) + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}
	out.Page = page
	out.TotalPages = totalPages

	start := (page - 1) * pageSize
	if start < len(filtered) {
		end := min(start+pageSize, len(filtered))
		out.Items = make([]LeaderboardEntry, end-start)
		copy(out.Items, filtered[start:end])
		for i, e := range out.Items {
			out.Items[i].UpdatedAt = snap.updated[e.Rank-1].Load()
		}
	}
	return out
}
