package dnfbridge

import (
	"bytes"
	"fmt"
	"time"
)

func (m *OnlinePlayerManager) installedVisualVersion(v, a uint16) (uint64, bool) {
	if m == nil {
		return 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	key, ok := m.byChar[v]
	other, found := m.byChar[a]
	if !ok || !found || key != other {
		return 0, false
	}
	if m.visual.visible[v] == nil {
		return 0, true
	}
	e := m.visual.watchers[a][v]
	return visualEdgeVersion(e, m.byArea[key][v])
}
func visualEdgeVersion(e *townVisualEdge, v *onlinePlayerInfo) (uint64, bool) {
	if e == nil || !e.installed || v == nil || v.Session == nil || e.viewerCharGen != v.Session.visualCharacter.Load() || e.viewerSceneGen != v.Session.visualScene.Load() {
		return 0, false
	}
	return e.version, true
}

func (m *OnlinePlayerManager) updateVisualPosition(id uint16, p *gameSession, x, y uint16, direction byte, motion uint16) (onlinePlayerInfo, []onlinePlayerInfo, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	area := m.byArea[m.byChar[id]]
	a := area[id]
	if a == nil || a.Session != p {
		return onlinePlayerInfo{}, nil, 0
	}
	a.PositionX, a.PositionY = x, y
	if m.visual.visible[id] != nil {
		a.Direction, a.MotionState = direction, motion
	}
	mover := *a
	mover.Direction, mover.MotionState = direction, motion
	return mover, m.visualPeersLocked(id, true, true), len(area)
}

type townThrottleState struct {
	timer         string
	last          time.Time
	body, pending []byte
}

// 同一移动状态的中间坐标可覆盖。首包和状态变化立即入队，计时器保证静止后的尾坐标送达。
func (s *Service) throttleTownMove(v, a onlinePlayerInfo, op uint16, body []byte, source string, interval time.Duration) {
	p := v.Session
	key := townMoveKey{actor: a.CharacterID, actorEpoch: a.presenceGeneration, targetEpoch: v.presenceGeneration, edgeVersion: v.visualVersion}
	q := s.ensureGameplayTimeQueue()
	timer := fmt.Sprintf("town-move/%d/%d/%d/%d", key.actor, key.actorEpoch, key.targetEpoch, key.edgeVersion)
	p.visualMoveMu.Lock()
	defer p.visualMoveMu.Unlock()
	if p.visualThrottle == nil {
		p.visualThrottle = make(map[townMoveKey]*townThrottleState)
	}
	state := p.visualThrottle[key]
	now := q.Now()
	immediate := state == nil || !now.Before(state.last.Add(interval)) || !bytes.Equal(state.body[6:], body[6:])
	if state == nil {
		state = &townThrottleState{timer: timer}
		p.visualThrottle[key] = state
	}
	emit := func(b []byte) {
		s.queueTownPeerDeliveryPolicy(v, source, func() bool {
			return s.onlinePlayers.presenceCurrent(a) && s.onlinePlayers.visualCurrent(v.CharacterID, a.CharacterID, key.edgeVersion, true)
		}, func() error { return s.sendCurrentSceneFixedClass0Packet(p, op, b, source) }, true, nil)
	}
	if immediate {
		state.last = now
		state.body = body
		state.pending = nil
		emit(body)
	} else {
		state.pending = body
		return // 首包已经登记此截止时间，不为每个中间坐标重排计时器。
	}
	var expire func(time.Time)
	expire = func(t time.Time) {
		p.visualMoveMu.Lock()
		defer p.visualMoveMu.Unlock()
		if p.visualThrottle[key] != state {
			return
		}
		if t.Before(state.last.Add(interval)) {
			return
		}
		if state.pending == nil {
			delete(p.visualThrottle, key)
			return
		}
		state.body, state.pending = state.pending, nil
		state.last = t
		emit(state.body)
		_ = q.ScheduleAfter(timer, interval, expire)
	}
	_ = q.ScheduleAfter(timer, state.last.Add(interval).Sub(now), expire)
}

func (s *Service) cancelTownMoveTail(v, a onlinePlayerInfo) {
	p := v.Session
	key := townMoveKey{actor: a.CharacterID, actorEpoch: a.presenceGeneration, targetEpoch: v.presenceGeneration, edgeVersion: v.visualVersion}
	p.visualMoveMu.Lock()
	defer p.visualMoveMu.Unlock()
	if state := p.visualThrottle[key]; state != nil {
		delete(p.visualThrottle, key)
		s.ensureGameplayTimeQueue().Cancel(state.timer)
	}
}
