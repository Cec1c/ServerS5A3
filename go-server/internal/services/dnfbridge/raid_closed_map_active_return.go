package dnfbridge

import (
	"context"
	"fmt"

	"longheng.io/server/internal/modules/dnf/worldmap"
)

const currentRaidClosedMapReturnSource = "raid_closed_map_active_return"

// Return-only owner for active Anton raid runs whose entered dungeon has closed
// (e.g., another party cleared Anton Leg and closed/hid the map, or finished
// the phase). Preserves the ordinary party on town confirmation and never
// fabricates a clear, reward, or admission receipt.
type currentRaidClosedMapReturn struct {
	Raid          *runtimeRaidState
	Battle        *runtimeRaidBattle
	Identity      boundGameSessionCharacter
	Runtime       *runtimeDungeonState
	InstanceID    string
	Phase         byte
	Attempt       uint64
	RunID         string
	DungeonID     uint32
	AccountID     string
	ChannelID     int
	ChannelType   byte
	PartyInstance *dungeonPartyInstance
	Origin        currentTownPositionSnapshot
	Captured      bool
}

func currentRaidDungeonIsOpenLocked(b *runtimeRaidBattle, dungeonID uint32) bool {
	if b == nil || dungeonID == 0 {
		return false
	}
	for _, d := range b.Dungeons {
		if d.ID == dungeonID && d.State == 0 {
			return true
		}
	}
	return false
}

// Collect active Anton runs whose entered dungeon is no longer open (or phase
// has completed) under raidMu, then dispatch per-owner return workers without
// nesting dungeon locks.
func (s *Service) queueCurrentAntonClosedMapReturns(raidKey uint32) {
	if s == nil || s.options.currentClientVersion != "official-24.9" || raidKey == 0 {
		return
	}
	var owners []*currentRaidClosedMapReturn
	s.raidMu.Lock()
	state := s.raids[raidKey]
	if state != nil && state.Started && state.Battle != nil {
		b := state.Battle
		if b.Mode == 1 && !b.Single && !b.TimedOut && b.InstanceID != "" {
			attempt := uint64(1)
			if b.Anton != nil {
				attempt = b.Anton.Epoch()
			}
			for id, entry := range b.Participation {
				account := b.MemberAccounts[id]
				if id == 0 || entry.Runtime == nil || entry.Session == nil || entry.RunID == "" || entry.DungeonID == 0 ||
					entry.Phase != b.Phase || entry.Attempt != attempt || account == "" ||
					runtimeRaidMemberIndex(*state, id) < 0 || s.currentRaidClosedMapQueued[entry.Runtime] {
					continue
				}
				if _, cleared := b.ClearedRuns[entry.RunID]; cleared {
					continue
				}
				if !b.PhaseCompleted && currentRaidDungeonIsOpenLocked(b, entry.DungeonID) {
					continue
				}
				if s.currentRaidClosedMapQueued == nil {
					s.currentRaidClosedMapQueued = map[*runtimeDungeonState]bool{}
				}
				s.currentRaidClosedMapQueued[entry.Runtime] = true
				owners = append(owners, &currentRaidClosedMapReturn{
					Raid:        state,
					Battle:      b,
					Identity:    boundGameSessionCharacter{session: entry.Session, character: id, generation: entry.Generation},
					Runtime:     entry.Runtime,
					InstanceID:  b.InstanceID,
					Phase:       b.Phase,
					Attempt:     attempt,
					RunID:       entry.RunID,
					DungeonID:   entry.DungeonID,
					AccountID:   account,
					ChannelID:   b.ChannelID,
					ChannelType: b.ChannelType,
				})
			}
		}
	}
	s.raidMu.Unlock()
	for _, owner := range owners {
		go func(o *currentRaidClosedMapReturn) {
			defer func() {
				s.raidMu.Lock()
				delete(s.currentRaidClosedMapQueued, o.Runtime)
				s.raidMu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
			defer cancel()
			err := s.callGameSession(ctx, o.Identity.session, currentRaidClosedMapReturnSource, func() error {
				return s.sendCurrentAntonClosedMapReturn(o)
			})
			if err != nil {
				s.logGameEvent(o.Identity.session, "game-raid-closed-map-return-deferred",
					"instance_id", o.InstanceID, "run_id", o.RunID, "dungeon_id", o.DungeonID, "error", err)
			}
		}(owner)
	}
}

// Caller holds dungeon.mu.
func (s *Service) currentRaidClosedMapReturnValid(o *currentRaidClosedMapReturn) bool {
	if o == nil || o.Raid == nil || o.Battle == nil || o.Runtime == nil || o.Identity.session == nil || !s.boundGameSessionCharacterCurrent(o.Identity) {
		return false
	}
	session, r := o.Identity.session, o.Runtime
	if session.dungeon.runtime != r || r.Session == nil || r.raidEntry == nil ||
		r.Session.Snapshot().Run.Status != worldmap.DungeonRunActive ||
		r.Session.Snapshot().Run.DungeonID != int64(o.DungeonID) ||
		!dungeonRuntimeOwnsCharacter(r, o.Identity.character) ||
		r.AccountID != o.AccountID || session.accountID != o.AccountID ||
		session.channel.ID != o.ChannelID || session.channel.Type != o.ChannelType {
		return false
	}
	e := r.raidEntry
	if e.RaidKey != o.Raid.RaidKey || e.InstanceID != o.InstanceID || e.Phase != o.Phase || e.Attempt != o.Attempt ||
		e.RunID != o.RunID || r.Dungeon.ID != int64(o.DungeonID) || e.ChannelID != o.ChannelID || e.ChannelType != o.ChannelType {
		return false
	}
	participant := false
	for _, id := range e.Participants {
		if id == o.Identity.character {
			participant = true
			break
		}
	}
	if !participant {
		return false
	}
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	state := s.raids[o.Raid.RaidKey]
	if state != o.Raid || state.Battle != o.Battle || !state.Started || runtimeRaidMemberIndex(*state, o.Identity.character) < 0 {
		return false
	}
	b := state.Battle
	if b.Mode != 1 || b.Single || b.TimedOut || b.InstanceID != o.InstanceID || b.Phase != o.Phase ||
		b.MemberAccounts[o.Identity.character] != o.AccountID || b.ChannelID != o.ChannelID || b.ChannelType != o.ChannelType {
		return false
	}
	if b.Anton != nil && b.Anton.Epoch() != o.Attempt {
		return false
	}
	if !b.PhaseCompleted && currentRaidDungeonIsOpenLocked(b, o.DungeonID) {
		return false
	}
	entry, registered := b.Participation[o.Identity.character]
	if !registered || entry.Session != session || entry.Runtime != r || entry.Generation != o.Identity.generation ||
		entry.RunID != o.RunID || entry.DungeonID != o.DungeonID || entry.Phase != o.Phase || entry.Attempt != o.Attempt {
		return false
	}
	if _, accepted := b.ClearedRuns[o.RunID]; accepted {
		return false
	}
	return true
}

func (s *Service) sendCurrentAntonClosedMapReturn(owner *currentRaidClosedMapReturn) error {
	if owner == nil || owner.Identity.session == nil {
		return nil
	}
	session, runtime := owner.Identity.session, owner.Runtime
	session.dungeon.mu.Lock()
	if !s.currentRaidClosedMapReturnValid(owner) || (runtime.townReturnPending && runtime.townReturnOp24Sent) {
		session.dungeon.mu.Unlock()
		return nil
	}
	session.dungeon.mu.Unlock()
	if !s.currentRaidAuthenticated(session) {
		return nil
	}
	s.raidMu.Lock()
	latest := cloneRuntimeRaidState(*owner.Raid)
	s.raidMu.Unlock()
	if latest.Battle != nil && latest.Battle.Anton != nil {
		if err := s.sendCurrentRaidProgressProjection(session, latest, false, false); err != nil {
			return err
		}
		if latest.Battle.PhaseCompleted {
			if err := s.sendCurrentAntonTerminalResult(session, latest); err != nil {
				return err
			}
			if err := s.sendCurrentAntonRewardFlowProjection(session, latest); err != nil {
				return err
			}
		}
	}
	session.dungeon.mu.Lock()
	if !s.currentRaidClosedMapReturnValid(owner) {
		session.dungeon.mu.Unlock()
		return nil
	}
	if runtime.townReturnPending && (runtime.raidClosedMapReturn == nil || runtime.townReturnSource != currentRaidClosedMapReturnSource || runtime.townReturnOp24Sent) {
		session.dungeon.mu.Unlock()
		return nil
	}
	if runtime.raidClosedMapReturn != nil {
		owner = runtime.raidClosedMapReturn
		if !s.currentRaidClosedMapReturnValid(owner) {
			session.dungeon.mu.Unlock()
			return nil
		}
	} else {
		owner.PartyInstance = runtime.partyInstance
		owner.Origin = runtime.townReturnOrigin
		owner.Captured = true
		runtime.raidClosedMapReturn = owner
	}
	session.dungeon.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	transition, err := s.prepareCurrentDungeonTownTransitionForSession(ctx, session, owner.Identity.character)
	if err != nil {
		return err
	}
	session.dungeon.mu.Lock()
	defer session.dungeon.mu.Unlock()
	if runtime.raidClosedMapReturn != owner || !s.currentRaidClosedMapReturnValid(owner) ||
		runtime.partyInstance != owner.PartyInstance || runtime.townReturnOrigin != owner.Origin {
		return nil
	}
	err = s.sendCurrentDungeonReturnToTownLocked(session, runtime, transition, 0, currentRaidClosedMapReturnSource)
	if err == nil {
		s.logGameEvent(session, "game-raid-closed-map-return-sent",
			"instance_id", owner.InstanceID, "run_id", owner.RunID, "dungeon_id", owner.DungeonID,
			"char_id", owner.Identity.character)
	}
	return err
}

func (s *Service) validateCurrentRaidClosedMapSceneCommit(session *gameSession, runtime *runtimeDungeonState) error {
	o := runtime.raidClosedMapReturn
	if o == nil {
		return nil
	}
	if !o.Captured || o.Identity.session != session || o.Runtime != runtime ||
		!s.currentRaidClosedMapReturnValid(o) || !runtime.townReturnOp24Sent ||
		runtime.townReturnSource != currentRaidClosedMapReturnSource ||
		runtime.townReturnOrigin != o.Origin || runtime.partyInstance != o.PartyInstance {
		return fmt.Errorf("raid closed-map return owner changed before town confirmation")
	}
	return nil
}
