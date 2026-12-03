package dnfbridge

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"
)

const townVisualInstallSource = "town_visibility_actor_install"

func (s *Service) townProjectionRoster(v onlinePlayerInfo, peers []onlinePlayerInfo) []onlinePlayerInfo {
	cfg := s.townVisibilityConfig()
	if !s.ordinaryVisualTown(v) {
		return peers
	}
	peers = slices.DeleteFunc(peers, func(p onlinePlayerInfo) bool { return p.visualSuppressed })
	if cfg.mode != "enforce" || cfg.cap <= 0 {
		return peers
	}
	now := s.gameplayNow()
	return selectTownVisible(v, peers, cfg.cap, nil, s.townVisualPriorities(v, peers, now), now)
}
func (m *OnlinePlayerManager) visualRetention(id uint16) map[uint16]time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()
	old := map[uint16]time.Time{}
	if v := m.visual.visible[id]; v != nil {
		for a, e := range v.edges {
			old[a] = e.since
			if v.lastReplacement.After(e.since) {
				old[a] = v.lastReplacement
			}
		}
	}
	return old
}

func (m *OnlinePlayerManager) beginVisualEdge(v, a onlinePlayerInfo, charGen, scene uint64, now time.Time) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	key, ok := m.byChar[v.CharacterID]
	area := m.byArea[key]
	if !ok || area[v.CharacterID] == nil || area[a.CharacterID] == nil || area[v.CharacterID].presenceGeneration != v.presenceGeneration || area[a.CharacterID].presenceGeneration != a.presenceGeneration {
		return 0
	}
	view := m.visual.visible[v.CharacterID]
	if view == nil {
		return 0
	}
	prev := view.edges[a.CharacterID]
	if prev != nil && prev.installed && !prev.needsReplay && prev.viewerCharGen == charGen && prev.viewerSceneGen == scene && prev.actorPresenceGen == a.presenceGeneration {
		return 0
	}
	m.visual.next++
	edge := &townVisualEdge{version: m.visual.next, viewerCharGen: charGen, viewerSceneGen: scene, actorPresenceGen: a.presenceGeneration, since: now}
	if prev != nil {
		edge.since = prev.since
	}
	view.edges[a.CharacterID] = edge
	if m.visual.watchers[a.CharacterID] == nil {
		m.visual.watchers[a.CharacterID] = make(map[uint16]*townVisualEdge)
	}
	m.visual.watchers[a.CharacterID][v.CharacterID] = edge
	return edge.version
}

func (m *OnlinePlayerManager) prepareVisualView(v onlinePlayerInfo, shadow int) (bool, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	row := m.byArea[m.byChar[v.CharacterID]][v.CharacterID]
	if row == nil || row.presenceGeneration != v.presenceGeneration {
		return false, false
	}
	view := m.ensureVisualViewLocked(v.CharacterID)
	changed := view.shadowCount != shadow
	view.shadowCount = shadow
	return true, changed
}
func (m *OnlinePlayerManager) ensureVisualViewLocked(id uint16) *townVisualView {
	if m.visual.visible == nil {
		m.visual.visible = make(map[uint16]*townVisualView)
		m.visual.watchers = make(map[uint16]map[uint16]*townVisualEdge)
	}
	view := m.visual.visible[id]
	if view == nil {
		view = &townVisualView{edges: make(map[uint16]*townVisualEdge)}
		m.visual.visible[id] = view
	}
	return view
}

// 在接收者的城镇事件内处理安装和视觉退场，避免慢速组包与同一观察者的裁剪交错。
func (s *Service) reconcileTownViewer(v onlinePlayerInfo, frozen []onlinePlayerInfo) error {
	m := s.onlinePlayers
	if v.Session == nil {
		return nil
	}
	v.Session.visualReconcileMu.Lock()
	defer v.Session.visualReconcileMu.Unlock()
	live, ok := m.PlayerForCharacter(v.CharacterID)
	if !ok || live.Session != v.Session || live.presenceGeneration != v.presenceGeneration {
		return nil
	}
	v = live
	if !m.presenceCurrent(v) || !s.ordinaryVisualTown(v) {
		return nil
	}
	bound, ok := s.boundGameSessionCharacterSnapshot(v.Session)
	if !ok || bound.character != v.CharacterID {
		return nil
	}
	peers := m.PeersInSameArea(v.CharacterID)
	peers = slices.DeleteFunc(peers, func(p onlinePlayerInfo) bool { return p.visualSuppressed })
	now := s.gameplayNow()
	cfg := s.townVisibilityConfig()
	shadow := len(peers)
	target := peers
	if cfg.mode != "off" && cfg.cap > 0 && len(peers) > cfg.cap {
		picked := selectTownVisible(v, peers, cfg.cap, m.visualRetention(v.CharacterID), s.townVisualPriorities(v, peers, now), now)
		shadow = len(picked)
		if cfg.mode == "enforce" {
			target = picked
		}
	}
	if frozen != nil {
		target = frozen
	} else {
		sort.Slice(target, func(i, j int) bool { return target[i].CharacterID < target[j].CharacterID })
	}
	prepared, changed := m.prepareVisualView(v, shadow)
	if changed && cfg.mode == "shadow" {
		s.logGameEvent(v.Session, "town-visibility-shadow", "peers", len(peers), "would_install", shadow, "budget", cfg.cap)
	}
	if !prepared {
		return nil
	}
	wanted := make(map[uint16]bool, len(target))
	for _, a := range target {
		wanted[a.CharacterID] = true
	}
	for _, a := range m.visualPeers(v.CharacterID, false, false) {
		if wanted[a.CharacterID] {
			continue
		}
		// 独立的同区裁剪路径。原离线 op6 的 !PeerInSameArea 防护仍在原处。
		if s.townVisualPriorities(v, []onlinePlayerInfo{a}, s.gameplayNow())[a.CharacterID] == townVisibleMust || townDisplayOnlySameMultiplayerParty(runtimePartyStateSnapshot(v.Session), runtimePartyStateSnapshot(a.Session), v.CharacterID, a.CharacterID) {
			continue
		}
		if current := s.townVisibilityConfig(); current.mode != "enforce" || current.cap <= 0 {
			return nil
		}
		if !m.presenceCurrent(v) || !m.presenceCurrent(a) || !s.boundGameSessionCharacterCurrent(bound) {
			continue
		}
		m.mu.Lock()
		e := m.visual.watchers[a.CharacterID][v.CharacterID]
		retiring := e != nil && e.version == a.visualVersion
		installed := retiring && e.installed
		if retiring {
			m.dropVisualEdgeLocked(v.CharacterID, a.CharacterID)
			m.visual.visible[v.CharacterID].lastReplacement = now
		}
		m.mu.Unlock()
		if installed {
			vcopy := v
			vcopy.visualVersion = a.visualVersion
			s.cancelTownMoveTail(vcopy, a)
			v.Session.forgetTownDisplayPeer(a.CharacterID)
			if err := s.sendCurrentSceneFixedClass0Packet(v.Session, currentTownUserLeaveMsgID, buildTownUserLeaveBody(a.CharacterID), "town_visibility_prune"); err != nil {
				return err
			}
		}
	}
	for _, a := range target {
		if a.Session == nil || a.CharacterID == v.CharacterID {
			continue
		}
		version := m.beginVisualEdge(v, a, bound.generation, v.Session.visualScene.Load(), now)
		if version == 0 {
			continue
		}
		current := func() bool {
			return s.boundGameSessionCharacterCurrent(bound) && m.visualCurrent(v.CharacterID, a.CharacterID, version, false)
		}
		if !current() {
			continue
		}
		if err := s.sendTownRemoteActorStateChecked(v.Session, a, townVisualInstallSource, true, current); err != nil {
			return err
		}
		if !current() {
			continue
		}
		// 安装期间发生的移动不走 watchers，取最后一次已登记坐标补齐 op23。
		live, ok := m.PlayerForCharacter(a.CharacterID)
		if !ok || live.presenceGeneration != a.presenceGeneration {
			continue
		}
		body := buildCurrentTownUserAreaNotificationBody(currentSceneActorObjectKey(a.CharacterID), live.TownID, live.AreaID, live.PositionX, live.PositionY, live.Direction, live.AreaState)
		if err := s.sendCurrentSceneFixedClass0Packet(v.Session, currentTownUserAreaNotificationMsgID, body, "town_visibility_enter"); err != nil {
			return err
		}
		m.mu.Lock()
		var catchUp *onlinePlayerInfo
		if e := m.visual.watchers[a.CharacterID][v.CharacterID]; e != nil && e.version == version {
			e.installed = true
			row := m.byArea[m.byChar[a.CharacterID]][a.CharacterID]
			if row != nil && (row.PositionX != live.PositionX || row.PositionY != live.PositionY || row.Direction != live.Direction || row.MotionState != live.MotionState) {
				copy := *row
				catchUp = &copy
			}
		}
		m.mu.Unlock()
		if catchUp != nil && current() {
			motion := catchUp.MotionState
			if !currentTownPeerMotionStateFromClient() {
				motion = currentTownInitialMovementRate
			}
			body := buildCurrentTownUserPositionNotificationBodyWithMotionState(currentSceneActorObjectKey(a.CharacterID), catchUp.PositionX, catchUp.PositionY, catchUp.Direction, motion)
			if err := s.sendCurrentSceneFixedClass0Packet(v.Session, currentTownUserPositionNotificationMsgID, body, "town_visibility_install_position"); err != nil {
				return err
			}
		}
		if v.Session.petPeerObserver.Load() != nil && current() {
			ctx, cancel := context.WithTimeout(v.Session.gameTransportContext(), createWriteTimeout)
			s.projectPetToPeer(ctx, v.Session, a.Session)
			cancel()
		}
	}
	return nil
}
func (s *Service) queueTownVisualRefresh(v onlinePlayerInfo) {
	if v.Session == nil || !v.Session.visualRefreshPending.CompareAndSwap(false, true) {
		return
	}
	done := func() { v.Session.visualRefreshPending.Store(false) }
	s.queueTownPeerDeliveryPolicy(v, "town_visibility_refresh", nil, func() error { return s.reconcileTownViewer(v, nil) }, true, done)
}

// 使用已有玩法时钟，每个区域仅注册一个到期任务；最后一人离开后自然结束。
func (s *Service) scheduleTownVisualRefresh(v onlinePlayerInfo) {
	q := s.ensureGameplayTimeQueue()
	key := fmt.Sprintf("town-visibility/%d/%d/%d", v.ChannelID, v.TownID, v.AreaID)
	_ = q.ScheduleAfter(key, time.Second, func(time.Time) {
		peers := s.onlinePlayers.GetAreaScopePlayers(v.TownID, v.AreaID, v.ChannelID, 0, "")
		if len(peers) == 0 {
			return
		}
		cfg := s.townVisibilityConfig()
		for _, p := range peers {
			if cfg.mode != "off" && cfg.cap > 0 && len(peers)-1 > cfg.cap || !s.onlinePlayers.visualRosterComplete(p, len(peers)-1) {
				s.queueTownVisualRefresh(p)
			}
		}
		s.scheduleTownVisualRefresh(peers[0])
	})
}

func (s *Service) pinTownSpeaker(p *gameSession) {
	if p != nil {
		p.visualChatUntil.Store(s.gameplayNow().Add(30 * time.Second).UnixNano())
	}
}
func (s *Service) ensureTownNoticeActor(v onlinePlayerInfo, actor *gameSession, id uint16) error {
	if !s.ordinaryVisualTown(v) {
		return nil
	}
	a, ok := s.onlinePlayers.PlayerForCharacter(id)
	if !ok || a.Session != actor || !s.onlinePlayers.PeerInSameArea(v.CharacterID, id) {
		return nil
	}
	if _, ok := s.onlinePlayers.installedVisualVersion(v.CharacterID, id); ok {
		return nil
	}
	return s.reconcileTownViewer(v, nil)
}

func (m *OnlinePlayerManager) hasVisualView(id uint16) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.visual.visible[id] != nil
}
func (m *OnlinePlayerManager) invalidateVisualInstalls(v onlinePlayerInfo, peers []onlinePlayerInfo) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	view := m.visual.visible[v.CharacterID]
	if view == nil {
		return false
	}
	for _, a := range peers {
		if e := view.edges[a.CharacterID]; e != nil && e.version == a.visualVersion {
			e.needsReplay = true
		}
	}
	return true
}

func (m *OnlinePlayerManager) visualRosterComplete(v onlinePlayerInfo, want int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	view := m.visual.visible[v.CharacterID]
	if view == nil || len(view.edges) != want || v.Session == nil {
		return false
	}
	scene := v.Session.visualScene.Load()
	for _, e := range view.edges {
		if !e.installed || e.needsReplay || e.viewerSceneGen != scene {
			return false
		}
	}
	return true
}
