package dnfbridge

import (
	"fmt"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/worldmap"
)

// Called with raidMu. The exact run owns cleanup; an old runtime cannot free
// a replacement encounter in the same area.
func (s *Service) releaseCurrentFiendWarEncounterLocked(b *runtimeRaidBattle, r *runtimeDungeonState, leaver uint16) {
	if b.FiendWar == nil || r == nil || r.raidEntry == nil {
		return
	}
	a, ok := b.FiendWar.AreaForDungeon(int(r.Dungeon.ID))
	if !ok {
		return
	}
	e, ok := b.FiendWarEncounters[a.Index]
	if !ok || e.RunID != r.raidEntry.RunID {
		return
	}
	if e.Reservation != nil {
		return // The entry owner's deferred cancellation restores this reservation.
	}
	if leaver != 0 {
		if b.RunDepartures == nil {
			b.RunDepartures = map[string]map[uint16]bool{}
		}
		if b.RunDepartures[r.raidEntry.RunID] == nil {
			b.RunDepartures[r.raidEntry.RunID] = map[uint16]bool{}
		}
		b.RunDepartures[r.raidEntry.RunID][leaver] = true
		for id, entry := range b.Participation {
			if id != leaver && entry.RunID == r.raidEntry.RunID && entry.Runtime != nil {
				return
			}
		}
	}
	next := b.FiendWar.Clone()
	if err := next.Abandon(int(r.Dungeon.ID), time.Now()); err != nil {
		return
	}
	// A real boss retreat may eject the other room via PVF. Preserve that
	// exact run's party during its ensuing town transition, as for op42.
	for area, encounter := range b.FiendWarEncounters {
		if encounter.RunID != e.RunID && b.FiendWar.Areas[area].Group != 0 && next.Areas[area].Group == 0 {
			if b.FiendWarRetreatRuns == nil {
				b.FiendWarRetreatRuns = map[string]bool{}
			}
			b.FiendWarRetreatRuns[encounter.RunID] = true
		}
	}
	b.FiendWar = next
	delete(b.FiendWarEncounters, a.Index)
	delete(b.FiendWarRetreatRuns, r.raidEntry.RunID)
	b.ProgressVersion++
	syncCurrentFiendWarDungeons(b)
}
func (s *Service) prepareCurrentFiendWarReturn(p *gameSession, r *runtimeDungeonState) (currentDungeonTownTransition, error) {
	if !s.currentRaidAuthenticated(p) || r == nil || r.raidEntry == nil || !dungeonRuntimeOwnsCharacter(r, p.selectedCharacterID) {
		return currentDungeonTownTransition{}, fmt.Errorf("超时空回城角色不符")
	}
	s.raidMu.Lock()
	state := s.raids[r.raidEntry.RaidKey]
	if state == nil || state.Battle == nil || state.Battle.FiendWar == nil || state.Battle.InstanceID != r.raidEntry.InstanceID || state.Battle.MemberAccounts[p.selectedCharacterID] != s.accountIDForSession(p) {
		s.raidMu.Unlock()
		return currentDungeonTownTransition{}, fmt.Errorf("超时空回城战场已更换")
	}
	b := state.Battle
	f := b.FiendWar
	area := f.Config.WaitingArea
	a, found := f.AreaForDungeon(int(r.Dungeon.ID))
	_, cleared := b.ClearedRuns[r.raidEntry.RunID]
	if found && cleared && !b.PhaseCompleted && !b.TimedOut && !strings.HasSuffix(a.Kind, "boss") {
		area = a.Index
	}
	town := f.Config.WaitingTown
	s.raidMu.Unlock()
	target, ok := s.townArea(int64(town), int64(area))
	if !ok || target.MapPath == "" {
		return currentDungeonTownTransition{}, fmt.Errorf("超时空真实PVF回城落点缺失 %d/%d", town, area)
	}
	origin := r.townReturnOrigin
	if origin.CharacterID == p.selectedCharacterID && origin.PositionValid && int(origin.TownID) == town && int(origin.AreaID) == area {
		row := currentSceneTransitionRow{ObjectOrResourceKey: currentSceneActorObjectKey(p.selectedCharacterID), Value1: origin.PositionX, Value2: origin.PositionY, Value3: origin.MovementCode}
		body, err := buildCurrentSceneTransitionBody(byte(town), byte(area), []currentSceneTransitionRow{row})
		if err != nil {
			return currentDungeonTownTransition{}, err
		}
		return currentDungeonTownTransition{TownID: byte(town), AreaID: byte(area), ActorObjectKey: row.ObjectOrResourceKey, PositionX: int16(origin.PositionX), PositionY: int16(origin.PositionY), Direction: origin.MovementCode, PositionSource: "超时空已冻结区域原点", Body: body}, nil
	}
	x, y, err := s.currentFiendWarLanding(town, area)
	if err != nil {
		return currentDungeonTownTransition{}, err
	}
	if x < -32768 || x > 32767 || y < -32768 || y > 32767 {
		return currentDungeonTownTransition{}, fmt.Errorf("超时空回城坐标越界")
	}
	row := currentSceneTransitionRow{ObjectOrResourceKey: currentSceneActorObjectKey(p.selectedCharacterID), Value1: uint16(int16(x)), Value2: uint16(int16(y))}
	body, err := buildCurrentSceneTransitionBody(byte(town), byte(area), []currentSceneTransitionRow{row})
	if err != nil {
		return currentDungeonTownTransition{}, err
	}
	return currentDungeonTownTransition{TownID: byte(town), AreaID: byte(area), ActorObjectKey: row.ObjectOrResourceKey, PositionX: int16(x), PositionY: int16(y), PositionSource: "超时空PVF区域落点", Body: body}, nil
}

// Mirror CNTownModule::onEnterModule (0x0370441a -> 0x00b88f90), which wipes
// [g_FiendWarMgr+0x34] boss symbols on every dungeon->town transition.
func clearClientWipedFiendWarBossSymbols(p *gameSession) {
	if p == nil {
		return
	}
	p.raidProjection.mu.Lock()
	defer p.raidProjection.mu.Unlock()
	p.fiendWarProjection.Dirty = true
	if p.fiendWarProjection.Battle == nil || p.fiendWarProjection.Battle.Symbols == nil {
		return
	}
	for _, key := range []uint32{92, 93, 94, 95, 96, 102, 103, 110, 111} {
		delete(p.fiendWarProjection.Battle.Symbols, key)
	}
	if cfg := p.fiendWarProjection.Battle.Config; cfg != nil {
		for _, name := range []string{
			"top boss state", "bot boss state", "boss pattern state",
			"top boss hp", "bot boss hp", "top boss view hp", "bot boss view hp",
		} {
			if key, ok := cfg.Symbols[name]; ok {
				delete(p.fiendWarProjection.Battle.Symbols, key)
			}
		}
	}
}

// Called only after the typed op24 was confirmed by a town-side client report.
func (s *Service) commitCurrentFiendWarReturnLocked(p *gameSession, r *runtimeDungeonState) error {
	if r == nil || r.raidEntry == nil || r.raidEntry.ChannelType != 42 {
		return nil
	}
	s.raidMu.Lock()
	bstate := s.raids[r.raidEntry.RaidKey]
	if bstate == nil || bstate.Battle == nil || bstate.Battle.FiendWar == nil || bstate.Battle.InstanceID != r.raidEntry.InstanceID || bstate.Battle.MemberAccounts[p.selectedCharacterID] != s.accountIDForSession(p) {
		s.raidMu.Unlock()
		return fmt.Errorf("超时空回城提交归属失效")
	}
	b := bstate.Battle
	next := b.FiendWar.Clone()
	next.MemberAreas[p.selectedCharacterID] = int(r.townReturnTransition.AreaID)
	if r.Session.Snapshot().Run.Status == worldmap.DungeonRunActive && !currentFiendWarRunClearedFor(b, r, p.selectedCharacterID) {
		next.ImprisonMember(p.selectedCharacterID, time.Now())
	}
	b.FiendWar = next
	b.ProgressVersion++
	s.raidMu.Unlock()
	clearClientWipedFiendWarBossSymbols(p)
	return nil
}
func (s *Service) queueCurrentFiendWarMaintenance() {
	type maintenanceCandidate struct {
		id         uint16
		mustRun    bool
		inOpenArea bool
	}
	now := time.Now()
	s.raidMu.Lock()
	var candidates []maintenanceCandidate
	for _, state := range s.raids {
		if state == nil || !state.Started || state.Battle == nil || state.Battle.FiendWar == nil {
			continue
		}
		b := state.Battle
		f := b.FiendWar
		terminal := b.PhaseCompleted || b.TimedOut
		canEnter := !terminal && !now.Before(b.EnterAfter) && now.Before(b.Deadline)
		for _, m := range state.Members {
			inDungeon := b.Participation[m.CharID].Runtime != nil
			openArea := false
			if canEnter && !inDungeon {
				area := f.MemberArea(m.CharID, b.MemberGroups[m.CharID])
				openArea = f.AreaOpen(area) && f.Areas[area].Group == 0
			}
			candidates = append(candidates, maintenanceCandidate{
				id:         m.CharID,
				mustRun:    terminal || inDungeon,
				inOpenArea: openArea,
			})
		}
	}
	s.raidMu.Unlock()
	for _, c := range candidates {
		identity, ok := s.onlineGameSessionCharacterSnapshot(c.id)
		if !ok {
			continue
		}
		peer := identity.session
		if !c.mustRun && !c.inOpenArea {
			// Skip idle members standing in non-encounter town areas (e.g. waiting
			// camp or cleared nodes) unless they have an active dungeon runtime.
			peer.dungeon.mu.Lock()
			hasRuntime := peer.dungeon.runtime != nil
			peer.dungeon.mu.Unlock()
			if !hasRuntime {
				continue
			}
		}
		pending := &peer.raidRefresh.fiendWarMaintenancePending
		if !pending.CompareAndSwap(false, true) {
			continue
		}
		release := func() { pending.Store(false) }
		run := func() error {
			defer release()
			if !s.boundGameSessionCharacterCurrent(identity) {
				return nil
			}
			if err := s.maintainCurrentFiendWarSession(peer); err != nil {
				s.logGameEvent(peer, "超时空维护等待重试", "error", err)
			}
			return nil
		}
		if err := s.tryPostGameSessionCharacterEventWithDiscard(peer, "超时空战场维护", identity.character, identity.generation, run, release); err != nil {
			release()
			s.logGameEvent(peer, "超时空维护投递失败", "source", "raid-clock", "error", err)
		}
	}
}
func (s *Service) maintainCurrentFiendWarSession(p *gameSession) error {
	if !isCurrentFiendWarChannel(p) {
		return nil
	}
	p.dungeon.mu.Lock()
	r := p.dungeon.runtime
	if r == nil {
		p.dungeon.mu.Unlock()
		return s.tryCurrentFiendWarEncounter(p)
	}
	if r.raidEntry == nil || r.Session == nil {
		p.dungeon.mu.Unlock()
		return nil
	}
	e := *r.raidEntry
	pending, op24Sent := r.townReturnPending, r.townReturnOp24Sent
	s.raidMu.Lock()
	state := s.raids[e.RaidKey]
	exit := false
	retreat := false
	if state != nil && state.Battle != nil && state.Battle.InstanceID == e.InstanceID && state.Battle.FiendWar != nil {
		b := state.Battle
		a, ok := b.FiendWar.AreaForDungeon(int(r.Dungeon.ID))
		owned := ok && b.FiendWarEncounters[a.Index].RunID == e.RunID
		_, cleared := b.ClearedRuns[e.RunID]
		retreat = b.FiendWarRetreatRuns[e.RunID]
		exit = b.PhaseCompleted || b.TimedOut || !owned || ok && !b.FiendWar.Areas[a.Index].Deadline.After(time.Now()) || cleared || retreat
	}
	// The common in-progress tick must not hit DB auth or copy the aggregate.
	// Resolve every no-op gate first, then authenticate and snapshot only for an actual exit path.
	if !exit || pending && (!retreat || op24Sent) {
		s.raidMu.Unlock()
		p.dungeon.mu.Unlock()
		if !exit && !pending {
			if handled, wipeErr := s.tryCurrentFiendWarWipeMaintenance(p, r); handled || wipeErr != nil {
				return wipeErr
			}
		}
		return nil
	}
	snapshot := cloneRuntimeRaidState(*state)
	s.raidMu.Unlock()
	p.dungeon.mu.Unlock()
	if !s.currentRaidAuthenticated(p) {
		return nil
	}
	if snapshot.Battle != nil && (snapshot.Battle.PhaseCompleted || snapshot.Battle.TimedOut) {
		if err := s.sendCurrentRaidProgressProjection(p, snapshot, false, false); err != nil {
			return err
		}
		if err := s.sendCurrentAntonTerminalResult(p, snapshot); err != nil {
			return err
		}
		if err := s.sendCurrentAntonRewardFlowProjection(p, snapshot); err != nil {
			return err
		}
		if snapshot.Battle.TimedOut {
			if !s.currentRaidFailurePresentationReady(p, snapshot) {
				return nil
			}
		} else if !currentRaidOwnerSquadDisplayFinished(p, snapshot, time.Now()) {
			return nil
		}
	}
	transition, err := s.prepareCurrentFiendWarReturn(p, r)
	if err != nil {
		return err
	}
	p.dungeon.mu.Lock()
	defer p.dungeon.mu.Unlock()
	if p.dungeon.runtime != r || r.townReturnPending && (!retreat || r.townReturnOp24Sent) {
		return nil
	}
	if retreat {
		r.fiendWarRetreatKeepsParty = true
	}
	return s.sendCurrentDungeonReturnToTownLocked(p, r, transition, 0, "超时空区域战斗结束")
}
