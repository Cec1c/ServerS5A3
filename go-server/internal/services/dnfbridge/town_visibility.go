package dnfbridge

import (
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

type townVisibilityConfig struct {
	mode     string
	cap      int
	interval time.Duration
}

func townVisibilitySettings() townVisibilityConfig {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("DNFBRIDGE_TOWN_VISIBILITY_MODE")))
	if mode == "" {
		mode = "enforce"
	}
	if mode != "enforce" && mode != "shadow" {
		mode = "off"
	}
	cap := 30
	if raw := strings.TrimSpace(os.Getenv("DNFBRIDGE_TOWN_VISIBILITY_CAP")); raw != "" {
		cap, _ = strconv.Atoi(raw)
	}
	ms, _ := strconv.ParseInt(strings.TrimSpace(os.Getenv("DNFBRIDGE_TOWN_MOVE_MIN_INTERVAL_MS")), 10, 32)
	if ms < 0 {
		ms = 0
	}
	return townVisibilityConfig{mode, cap, time.Duration(ms) * time.Millisecond}
}

const townVisibleMust = 3
const townSwitchInterval = 500 * time.Millisecond

type townCandidate struct {
	p        onlinePlayerInfo
	dist     int64
	priority int
	retained bool
	since    time.Time
}

// 必见优先填入，可单独超过预算。其余先保留旧边，再用更近的同级候选挑战边界。
func selectTownVisible(viewer onlinePlayerInfo, peers []onlinePlayerInfo, cap int, old map[uint16]time.Time, priority map[uint16]int, now time.Time) []onlinePlayerInfo {
	all := make([]townCandidate, 0, len(peers))
	for _, p := range peers {
		if p.CharacterID == 0 || p.CharacterID == viewer.CharacterID {
			continue
		}
		dx, dy := int64(p.PositionX)-int64(viewer.PositionX), int64(p.PositionY)-int64(viewer.PositionY)
		since, retained := old[p.CharacterID]
		all = append(all, townCandidate{p, dx*dx + dy*dy, priority[p.CharacterID], retained, since})
	}
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if a.priority != b.priority {
			return a.priority > b.priority
		}
		if a.retained != b.retained {
			return a.retained
		}
		if a.dist != b.dist {
			return a.dist < b.dist
		}
		return a.p.CharacterID < b.p.CharacterID
	})
	picked := make([]townCandidate, 0, len(all))
	for _, c := range all {
		if cap <= 0 || len(picked) < cap || c.priority == townVisibleMust {
			picked = append(picked, c)
			continue
		}
		if c.retained {
			continue
		}
		worst := -1
		for i, p := range picked {
			if p.priority != c.priority || !p.retained || now.Sub(p.since) < townSwitchInterval || c.dist*100 >= p.dist*64 {
				continue
			}
			if worst < 0 || p.dist > picked[worst].dist || p.dist == picked[worst].dist && p.p.CharacterID > picked[worst].p.CharacterID {
				worst = i
			}
		}
		if worst >= 0 {
			picked[worst] = c
		}
	}
	result := make([]onlinePlayerInfo, len(picked))
	for i, p := range picked {
		result[i] = p.p
	}
	sort.Slice(result, func(i, j int) bool { return result[i].CharacterID < result[j].CharacterID })
	return result
}

type townVisualEdge struct {
	version, viewerCharGen, viewerSceneGen, actorPresenceGen uint64
	installed, needsReplay                                   bool
	since                                                    time.Time
}
type townVisualView struct {
	edges           map[uint16]*townVisualEdge
	shadowCount     int
	lastReplacement time.Time
}
type townVisualIndex struct {
	visible  map[uint16]*townVisualView
	watchers map[uint16]map[uint16]*townVisualEdge
	next     uint64
}

func (m *OnlinePlayerManager) dropVisualEdgeLocked(v, a uint16) {
	if view := m.visual.visible[v]; view != nil {
		delete(view.edges, a)
	}
	delete(m.visual.watchers[a], v)
	if len(m.visual.watchers[a]) == 0 {
		delete(m.visual.watchers, a)
	}
}
func (m *OnlinePlayerManager) forgetVisualLocked(id uint16) {
	if view := m.visual.visible[id]; view != nil {
		for a := range view.edges {
			m.dropVisualEdgeLocked(id, a)
		}
		delete(m.visual.visible, id)
	}
	for v := range m.visual.watchers[id] {
		m.dropVisualEdgeLocked(v, id)
	}
}
func (m *OnlinePlayerManager) visualPeers(id uint16, reverse, installed bool) []onlinePlayerInfo {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.visualPeersLocked(id, reverse, installed)
}
func (m *OnlinePlayerManager) visualPeersLocked(id uint16, reverse, installed bool) []onlinePlayerInfo {
	area := m.byArea[m.byChar[id]]
	if area[id] == nil {
		return nil
	}
	var result []onlinePlayerInfo
	appendPeer := func(p *onlinePlayerInfo, version uint64) {
		if p != nil && p.CharacterID != id {
			copy := *p
			copy.visualVersion = version
			result = append(result, copy)
		}
	}
	if reverse {
		for v, e := range m.visual.watchers[id] {
			if _, current := visualEdgeVersion(e, area[v]); !installed || current {
				appendPeer(area[v], e.version)
			}
		}
		// 传统投影观察者（特殊场景或尚未启用索引）没有反向边。
		if m.visual.visible[id] == nil {
			for v, p := range area {
				if m.visual.visible[v] == nil {
					appendPeer(p, 0)
				}
			}
		}
	} else if view := m.visual.visible[id]; view != nil {
		for a, e := range view.edges {
			if _, current := visualEdgeVersion(e, area[id]); !installed || current {
				appendPeer(area[a], e.version)
			}
		}
	} else {
		for _, p := range area {
			appendPeer(p, 0)
		}
	}
	return result
}
func (m *OnlinePlayerManager) visualCurrent(v, a uint16, version uint64, installed bool) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	vk, ok := m.byChar[v]
	ak, present := m.byChar[a]
	if !ok || !present || vk != ak {
		return false
	}
	view := m.visual.visible[v]
	if view == nil {
		return version == 0
	}
	e := view.edges[a]
	return e != nil && e.version == version && (!installed || e.installed) && e.actorPresenceGen == m.byArea[ak][a].presenceGeneration && e.viewerSceneGen == m.byArea[vk][v].Session.visualScene.Load() && e.viewerCharGen == m.byArea[vk][v].Session.visualCharacter.Load()
}

func (s *Service) ordinaryVisualTown(v onlinePlayerInfo) bool {
	if v.visualSuppressed || v.Session == nil || v.Instance != 0 || v.RaidBattleInstance != "" || isPVPChannel(v.Session.channel) || sessionInDungeonNonBlocking(v.Session) || isCurrentFiendWarChannel(v.Session) {
		return false
	}
	if v.TownID == 19 && v.AreaID == 2 || v.TownID == 32 && v.AreaID == 4 || v.TownID == 98 {
		return false
	}
	area, ok := s.townArea(int64(v.TownID), int64(v.AreaID))
	return ok && area.MapPath != "" && !townMapPathIsOwnerPrivateRoom(area.MapPath) && !townMapPathLooksLikeGuildHall(area.MapPath) && !townMapPathLooksLikeWeddingChurch(area.MapPath)
}

type townVisualFriends struct {
	character uint16
	ids       map[uint16]bool
	names     map[string]struct{}
}

func (s *Service) townVisualPriorities(v onlinePlayerInfo, peers []onlinePlayerInfo, now time.Time) map[uint16]int {
	priority := make(map[uint16]int)
	if v.Session == nil {
		return priority
	}
	friends := v.Session.visualFriends.Load()
	accountFriends := v.Session.visualAccountFriends.Load()
	guild := townVisualGuild(v)
	for _, p := range peers {
		if p.Session == nil {
			continue
		}
		accountFriend := false
		if accountFriends != nil && accountFriends.character == v.CharacterID {
			_, accountFriend = accountFriends.names[p.Name]
		}
		if accountFriend || friends != nil && friends.character == v.CharacterID && friends.ids[p.CharacterID] || guild != 0 && townVisualGuild(p) == guild {
			priority[p.CharacterID] = 1
		}
		if v.Session.visualFocus.Load() == uint32(p.CharacterID) && now.UnixNano() < v.Session.visualFocusUntil.Load() {
			priority[p.CharacterID] = 2
		}
		if now.UnixNano() < p.Session.visualChatUntil.Load() {
			priority[p.CharacterID] = townVisibleMust
		}
	}
	for _, m := range runtimePartyMembers(runtimePartyStateSnapshot(v.Session)) {
		priority[m.UserID] = townVisibleMust
	}
	if mgr := s.runtimePartyManagerForService(); mgr != nil {
		if snap, ok := mgr.SnapshotByUser(v.CharacterID, 0); ok {
			for _, m := range runtimePartyMembers(snap.StateFor(v.CharacterID)) {
				priority[m.UserID] = townVisibleMust
			}
		}
	}
	s.raidMu.Lock()
	if raid := s.runtimeRaidByMemberLocked(v.CharacterID); raid != nil {
		for _, m := range raid.Members {
			priority[m.CharID] = townVisibleMust
		}
	}
	s.raidMu.Unlock()
	s.tradeMu.Lock()
	if other, ok := s.itemTrades[v.CharacterID].other(v.CharacterID); ok {
		priority[other] = townVisibleMust
	}
	s.tradeMu.Unlock()
	s.expertJobStoreMu.Lock()
	for owner := range s.expertJobStores {
		priority[owner] = townVisibleMust
	}
	for _, p := range peers {
		if p.Session != nil && s.expertJobVisitors[p.Session] == v.CharacterID {
			priority[p.CharacterID] = townVisibleMust
		}
	}
	s.expertJobStoreMu.Unlock()
	return priority
}
func townVisualGuild(p onlinePlayerInfo) uint32 {
	if p.Session == nil {
		return 0
	}
	g := &p.Session.guild
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sameChannelPrimeViewerChar != p.CharacterID {
		return 0
	}
	return g.sameChannelPrimeGuildID
}

func (s *Service) noteTownInteraction(viewer *gameSession, actor uint16) {
	viewer.visualFocus.Store(uint32(actor))
	viewer.visualFocusUntil.Store(s.gameplayNow().Add(5 * time.Second).UnixNano())
}
