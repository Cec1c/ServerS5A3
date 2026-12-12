package fame

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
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
	mu           sync.RWMutex
	byCharID     map[string]LeaderboardEntry
	ranked       []LeaderboardEntry
	rankPosByID  map[string]int
	tierCounts   [7]int
	professions  []string
	lastSyncedAt time.Time
	dirty        bool
}

func NewLeaderboard() *Leaderboard {
	return &Leaderboard{
		byCharID:    make(map[string]LeaderboardEntry),
		rankPosByID: make(map[string]int),
	}
}

func (l *Leaderboard) LastSyncedAt() time.Time {
	if l == nil {
		return time.Time{}
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.lastSyncedAt
}

func (l *Leaderboard) Count() int {
	if l == nil {
		return 0
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.byCharID)
}

// Upsert records or updates a single character's fame snapshot in real time.
func (l *Leaderboard) Upsert(entry LeaderboardEntry) {
	if l == nil {
		return
	}
	id := strings.TrimSpace(entry.CharacterID)
	if id == "" {
		return
	}
	entry.CharacterID = id
	entry.Name = strings.TrimSpace(entry.Name)
	entry.Profession = strings.TrimSpace(entry.Profession)
	if entry.RankIndex < 0 {
		entry.RankIndex = 0
	}
	if entry.RankIndex > 6 {
		entry.RankIndex = 6
	}
	if entry.RankName == "" {
		entry.RankName = RankNames[entry.RankIndex]
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byCharID == nil {
		l.byCharID = make(map[string]LeaderboardEntry)
	}
	l.byCharID[id] = entry
	l.dirty = true
}

// ReplaceAll atomically replaces the entire roster snapshot after a full-server scan.
func (l *Leaderboard) ReplaceAll(entries []LeaderboardEntry, syncedAt time.Time) {
	if l == nil {
		return
	}
	next := make(map[string]LeaderboardEntry, len(entries))
	for _, entry := range entries {
		id := strings.TrimSpace(entry.CharacterID)
		if id == "" {
			continue
		}
		entry.CharacterID = id
		entry.Name = strings.TrimSpace(entry.Name)
		entry.Profession = strings.TrimSpace(entry.Profession)
		if entry.RankIndex < 0 {
			entry.RankIndex = 0
		}
		if entry.RankIndex > 6 {
			entry.RankIndex = 6
		}
		if entry.RankName == "" {
			entry.RankName = RankNames[entry.RankIndex]
		}
		next[id] = entry
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.byCharID = next
	l.lastSyncedAt = syncedAt
	l.dirty = true
	l.rebuildLocked()
}

func (l *Leaderboard) rebuildLocked() {
	ranked := make([]LeaderboardEntry, 0, len(l.byCharID))
	var tiers [7]int
	profSet := make(map[string]struct{})
	for _, entry := range l.byCharID {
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
	for i := range ranked {
		ranked[i].Rank = i + 1
		pos[ranked[i].CharacterID] = i
	}
	l.ranked = ranked
	l.rankPosByID = pos
	l.tierCounts = tiers
	l.professions = profs
	l.dirty = false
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
	if l == nil {
		return out
	}

	l.mu.Lock()
	if l.dirty {
		l.rebuildLocked()
	}
	ranked := l.ranked
	tierCounts := l.tierCounts
	professions := slices.Clone(l.professions)
	updatedAt := l.lastSyncedAt
	var selfEntry *LeaderboardEntry
	if selfID := strings.TrimSpace(q.SelfCharacterID); selfID != "" {
		if idx, ok := l.rankPosByID[selfID]; ok && idx >= 0 && idx < len(ranked) {
			cp := ranked[idx]
			selfEntry = &cp
		}
	}
	l.mu.Unlock()

	out.TotalPlayers = len(ranked)
	out.TierCounts = tierCounts
	out.Professions = professions
	if !updatedAt.IsZero() {
		out.UpdatedAt = updatedAt.Unix()
	}
	out.Self = selfEntry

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
	}
	return out
}
