package dnfbridge

import (
	"context"
	"fmt"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/pvf"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

const currentFiendWarCoinExhaustedReturnDelay = 3 * time.Second

func isCurrentFiendWarRuntime(runtime *runtimeDungeonState) bool {
	return runtime != nil && runtime.raidEntry != nil && runtime.raidEntry.ChannelType == 42
}

// currentFiendWarDungeonCoinLimit reads the authoritative PVF [coin limit] for
// a FiendWar dungeon (e.g., 8 for Boss rooms 4953/4978). Returns 0 if no
// positive map coin cap is configured.
func currentFiendWarDungeonCoinLimit(d worldmap.Dungeon) uint32 {
	for _, sec := range d.SourceSections {
		if !strings.EqualFold(strings.TrimSpace(sec.Name), "coin limit") {
			continue
		}
		if len(sec.Tokens) == 1 && sec.Tokens[0].Kind == pvf.TokenInt && sec.Tokens[0].Int > 0 && sec.Tokens[0].Int <= 255 {
			return uint32(sec.Tokens[0].Int)
		}
		return 0
	}
	if d.Metadata.IntegerValues != nil {
		if val, ok := d.Metadata.IntegerValues["coin limit"]; ok && val > 0 && val <= 255 {
			return uint32(val)
		}
	}
	return 0
}

// consumeCurrentFiendWarReviveCoinLocked enforces and accounts the per-run
// PVF [coin limit] for FiendWar encounters (ChannelType == 42). Caller holds
// session.dungeon.mu.
func (s *Service) consumeCurrentFiendWarReviveCoinLocked(
	ctx context.Context,
	session *gameSession,
	r *runtimeDungeonState,
	char uint16,
) (currentDungeonReviveCoinConsumeResult, error) {
	empty := currentDungeonReviveCoinConsumeResult{}
	auditReason := "asset_transaction_failed"
	auditFields := []any{"char_id", char, "has_runtime", r != nil}
	if r != nil {
		auditFields = append(auditFields, "dungeon_id", r.Dungeon.ID)
		if r.raidEntry != nil {
			auditFields = append(auditFields, "run_id", r.raidEntry.RunID, "instance_id", r.raidEntry.InstanceID)
		}
	}
	defer func() {
		s.logGameEvent(session, "game-fiendwar-coin-validation", append(auditFields, "reason", auditReason)...)
	}()
	reject := func(reason, message string) (currentDungeonReviveCoinConsumeResult, error) {
		auditReason = reason
		return empty, fmt.Errorf("%s", message)
	}
	if session == nil || r == nil || r.raidEntry == nil || r.Session == nil ||
		r.Session.Snapshot().Run.Status != worldmap.DungeonRunActive ||
		!dungeonRuntimeOwnsCharacter(r, char) || r.townReturnPending ||
		!r.deathReturnWaiting || !r.deathStateSent {
		return reject("accepted_death_owner_required", "FiendWar coin requires accepted death in active owned run")
	}
	mapLimit := currentFiendWarDungeonCoinLimit(r.Dungeon)
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	entry := r.raidEntry
	state := s.runtimeRaidByMemberLocked(char)
	if state == nil || !state.Started || state.Battle == nil || state.Battle.FiendWar == nil || state.RaidKey != entry.RaidKey {
		return reject("raid_owner_missing", "FiendWar coin raid owner missing")
	}
	b := state.Battle
	auditFields = append(auditFields, "map_coin_used", b.RunCoins[entry.RunID], "map_coin_limit", mapLimit)
	if b.InstanceID != entry.InstanceID || entry.RunID == "" ||
		b.ChannelID != entry.ChannelID || b.ChannelType != entry.ChannelType ||
		b.MemberAccounts[char] != r.AccountID || b.PhaseCompleted || b.TimedOut ||
		b.FiendWarRetreatRuns[entry.RunID] {
		return reject("binding_expired", "FiendWar coin binding expired")
	}
	if mapLimit > 0 && b.RunCoins[entry.RunID] >= mapLimit {
		return reject("map_coin_limit_reached", "FiendWar revive coin limit reached")
	}
	if len(b.RunCoins) >= 4096 {
		if _, exists := b.RunCoins[entry.RunID]; !exists {
			return reject("run_journal_limit", "FiendWar coin run journal limit")
		}
	}
	coinCtx := ctx
	var cancel context.CancelFunc
	if !b.Deadline.IsZero() {
		coinCtx, cancel = context.WithDeadline(ctx, b.Deadline)
		defer cancel()
	}
	result, err := s.consumeCurrentDungeonReviveCoin(coinCtx, char)
	if err != nil || (!result.Consumed && !result.FreeRevive) {
		if err == nil {
			auditReason = "coin_unavailable"
		}
		return result, err
	}
	if b.RunCoins == nil {
		b.RunCoins = map[string]uint32{}
	}
	b.RunCoins[entry.RunID]++
	auditFields = append(auditFields, "map_coin_used_after", b.RunCoins[entry.RunID])
	auditReason = "accepted"
	return result, nil
}

// currentFiendWarRunCoinLimitReached reports whether this FiendWar run has
// exhausted its PVF [coin limit]. Caller may hold session.dungeon.mu (must NOT
// hold s.raidMu).
func (s *Service) currentFiendWarRunCoinLimitReached(session *gameSession, r *runtimeDungeonState) bool {
	if s == nil || session == nil || !isCurrentFiendWarRuntime(r) {
		return false
	}
	mapLimit := currentFiendWarDungeonCoinLimit(r.Dungeon)
	if mapLimit == 0 {
		return false
	}
	entry := r.raidEntry
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	state := s.raids[entry.RaidKey]
	if state == nil || !state.Started || state.Battle == nil || state.Battle.FiendWar == nil ||
		state.Battle.InstanceID != entry.InstanceID {
		return false
	}
	return state.Battle.RunCoins[entry.RunID] >= mapLimit
}

// currentFiendWarDeathReturnDelayLocked chooses the death return timer delay.
// When all members of a FiendWar encounter are dead (including this dying
// character) and the run's PVF revive coin limit is already exhausted, no
// member can revive anymore, so return after a short 3s death-animation delay.
func (s *Service) currentFiendWarDeathReturnDelayLocked(
	session *gameSession,
	runtime *runtimeDungeonState,
	dyingCharID uint16,
) time.Duration {
	if !isCurrentFiendWarRuntime(runtime) {
		return currentDungeonDeathReturnDelay
	}
	if !partyDungeonAllOthersDead(runtime, dyingCharID) {
		return currentDungeonDeathReturnDelay
	}
	if s.currentFiendWarRunCoinLimitReached(session, runtime) {
		return currentFiendWarCoinExhaustedReturnDelay
	}
	return currentDungeonDeathReturnDelay
}

// shouldTriggerCurrentFiendWarPartyWipeLocked reports whether a FiendWar party
// dungeon has wiped and should now fail/return everyone to WaitingArea.
func (s *Service) shouldTriggerCurrentFiendWarPartyWipeLocked(
	session *gameSession,
	runtime *runtimeDungeonState,
	now time.Time,
) bool {
	if s == nil || session == nil || !isCurrentFiendWarRuntime(runtime) {
		return false
	}
	if !partyDungeonAllMembersDead(runtime) {
		return false
	}
	if s.currentFiendWarRunCoinLimitReached(session, runtime) {
		return true
	}
	return partyDungeonAllMembersDeadAndExpired(runtime, now)
}

// beginCurrentFiendWarPartyWipeRetreatLocked marks the wiped FiendWar encounter
// (and, for Boss rooms 4978/4953, the coupled other Boss room per PVF Abandon
// rules) as retreated so every participant returns to WaitingArea (起点) via
// maintainCurrentFiendWarSession without cross-locking peer dungeon mutexes.
// Caller holds p.dungeon.mu and must already have sent op24 for p.
func (s *Service) beginCurrentFiendWarPartyWipeRetreatLocked(
	p *gameSession,
	r *runtimeDungeonState,
	now time.Time,
) (*runtimeRaidState, error) {
	if s == nil || p == nil || !isCurrentFiendWarRuntime(r) || p.dungeon.runtime != r ||
		r.Session == nil || r.Session.Snapshot().Run.Status != worldmap.DungeonRunActive || !r.townReturnOp24Sent {
		return nil, nil
	}
	if !isCurrentFiendWarChannel(p) {
		return nil, nil
	}
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	e := r.raidEntry
	state := s.raids[e.RaidKey]
	if state == nil || !state.Started || state.Battle == nil || state.Battle.FiendWar == nil ||
		state.Battle.InstanceID != e.InstanceID || state.Battle.ChannelID != p.channel.ID ||
		state.Battle.ChannelType != p.channel.Type || state.Battle.TimedOut || state.Battle.PhaseCompleted ||
		state.Battle.MemberAccounts[p.selectedCharacterID] != r.AccountID {
		return nil, nil
	}
	b := state.Battle
	if b.FiendWarRetreatRuns[e.RunID] {
		r.fiendWarRetreatKeepsParty = true
		return nil, nil
	}
	if err := validateCurrentFiendWarDungeon(b, p.selectedCharacterID, r); err != nil {
		return nil, err
	}
	next := b.FiendWar.Clone()
	if err := next.Abandon(int(r.Dungeon.ID), now); err != nil {
		return nil, err
	}
	if b.FiendWarRetreatRuns == nil {
		b.FiendWarRetreatRuns = map[string]bool{}
	}
	// Mark every active encounter whose area Group transitioned !=0 -> 0.
	// For Boss rooms (4978/4953), FiendWarBattle.Abandon automatically abandons
	// the coupled Boss room as well, so both teams return to WaitingArea.
	for area, encounter := range b.FiendWarEncounters {
		if b.FiendWar.Areas[area].Group != 0 && next.Areas[area].Group == 0 {
			b.FiendWarRetreatRuns[encounter.RunID] = true
		}
	}
	b.FiendWarRetreatRuns[e.RunID] = true
	b.FiendWar = next
	b.ProgressVersion++
	r.fiendWarRetreatKeepsParty = true
	syncCurrentFiendWarDungeons(b)
	snapshot := cloneRuntimeRaidState(*state)
	return &snapshot, nil
}

// tryCurrentFiendWarWipeMaintenance serves as a 1-second safety net called from
// maintainCurrentFiendWarSession in case the last survivor disconnected or a
// spectator was left alone with an already-expired death timer.
func (s *Service) tryCurrentFiendWarWipeMaintenance(p *gameSession, r *runtimeDungeonState) (bool, error) {
	if s == nil || p == nil || !isCurrentFiendWarRuntime(r) {
		return false, nil
	}
	now := s.gameplayNow()
	p.dungeon.mu.Lock()
	if p.dungeon.runtime != r || r.Session == nil || r.Session.Snapshot().Run.Status != worldmap.DungeonRunActive ||
		r.townReturnPending || !r.deathReturnWaiting {
		p.dungeon.mu.Unlock()
		return false, nil
	}
	ready := false
	if partyDungeonHasPartner(r, p.selectedCharacterID) {
		ready = partyDungeonAllMembersDeadAndExpired(r, now)
	} else if !r.deathReturnDueAt.IsZero() && !now.Before(r.deathReturnDueAt) {
		ready = true
	}
	p.dungeon.mu.Unlock()
	if !ready {
		return false, nil
	}
	transition, err := s.prepareCurrentFiendWarReturn(p, r)
	if err != nil {
		return false, err
	}
	var projection *runtimeRaidState
	p.dungeon.mu.Lock()
	if p.dungeon.runtime != r || r.Session == nil || r.Session.Snapshot().Run.Status != worldmap.DungeonRunActive ||
		r.townReturnPending || !r.deathReturnWaiting {
		p.dungeon.mu.Unlock()
		return false, nil
	}
	if partyDungeonHasPartner(r, p.selectedCharacterID) {
		if !partyDungeonAllMembersDeadAndExpired(r, now) {
			p.dungeon.mu.Unlock()
			return false, nil
		}
	} else if r.deathReturnDueAt.IsZero() || now.Before(r.deathReturnDueAt) {
		p.dungeon.mu.Unlock()
		return false, nil
	}
	r.fiendWarRetreatKeepsParty = true
	err = s.sendCurrentDungeonReturnToTownLocked(
		p,
		r,
		transition,
		uint16(dnfenum.CmdPacketDieCharacter),
		"fiendwar_party_wipe_maintenance_return",
	)
	if err == nil {
		var wipeErr error
		projection, wipeErr = s.beginCurrentFiendWarPartyWipeRetreatLocked(p, r, now)
		if wipeErr != nil {
			s.logGameEvent(p, "超时空团灭撤退登记失败", "char_id", p.selectedCharacterID, "error", wipeErr)
		}
	}
	p.dungeon.mu.Unlock()
	if projection != nil {
		s.queueCurrentRaidDungeonProgress(*projection)
		s.queueCurrentFiendWarMaintenance()
	}
	return true, err
}
