package dnfbridge

import (
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"longheng.io/server/internal/modules/dnf/raid"
)

// Actual 01A5D790 uses absolute end/duration for channel23, but for channel32
// it ignores the transmitted end and starts duration at the client's current
// server clock. Luke must therefore publish remaining duration on restores.
func currentRaidNativeDuration(mode byte, end time.Time, configured uint32, now time.Time) uint32 {
	if mode != 2 {
		return configured
	}
	seconds := math.Ceil(end.Sub(now).Seconds())
	if seconds <= 0 {
		return 0
	}
	return uint32(min(seconds, float64(configured)))
}

func currentRaidTimerProjectionForMode(mode byte, previous, next map[raid.AntonTimerKey]raid.AntonTimer, now time.Time) ([]currentRaidProjectionPacket, error) {
	packets, err := currentRaidTimerProjection(previous, next)
	if err != nil || mode != 2 {
		return packets, err
	}
	for i := range packets {
		body := packets[i].body
		key := raid.AntonTimerKey{Kind: body[0], DungeonID: binary.LittleEndian.Uint32(body[1:5])}
		if timer, ok := next[key]; ok {
			binary.LittleEndian.PutUint32(body[9:13], currentRaidNativeDuration(mode, timer.End, timer.Duration, now))
		}
	}
	return packets, nil
}

type currentRaidProjectionIdentity struct {
	InstanceID string
	Phase      byte
	CharID     uint16
	Generation uint64
}

// This mutex serializes the complete raid projection, including the initial
// send from another member's command loop. wireMu still owns socket encoding.
// Neither mutex is acquired while holding the raid aggregate mutex.
type currentRaidProjectionOwner struct {
	mu                          sync.Mutex
	identity                    currentRaidProjectionIdentity
	version                     uint64
	symbolCursor                uint64
	timers                      map[raid.AntonTimerKey]raid.AntonTimer
	mapProjection               currentRaidMapProjection
	initialized                 bool
	failed                      bool
	startTransitionSent         bool
	metadataReadyIdentity       currentRaidProjectionIdentity
	metadataReady               bool
	sessionRestorePending       bool
	resultIdentity              currentRaidProjectionIdentity
	resultSent                  bool
	failureResultAt             time.Time
	movieIdentity               currentRaidProjectionIdentity
	moviePromptSent             bool
	moviePromptAt               time.Time
	movieCompleted              bool
	rewardScreenIdentity        currentRaidProjectionIdentity
	rewardScreenSent            bool
	rewardFlowIdentity          currentRaidProjectionIdentity
	rewardFlowSignature         [32]byte
	rewardRefreshReceipts       [2]currentRaidPersonalRewardRefreshReceipt
	rewardDisplayIdentity       currentRaidProjectionIdentity
	rewardDisplaySignature      [32]byte
	rewardListIdentity          currentRaidProjectionIdentity
	rewardListSignatures        [4][32]byte
	rewardDisplayShownAt        time.Time
	rewardSquadDisplayIdentity  currentRaidProjectionIdentity
	rewardSquadDisplaySignature [32]byte
	rewardSquadDisplayShownAt   time.Time
	singleAntonReturnAt         time.Time
	singleAntonReturnTimer      *time.Timer
	participation               map[uint16]currentRaidParticipationPosition
	clearEvents                 map[currentRaidClearEvent]struct{}
	memberClearCounts           map[uint16]byte
	partyStatusSignature        [32]byte
	partyStatusSent             bool
	buffStatusSignature         [32]byte
	buffStatusSent              bool
	phaseDeadline               time.Time
}

type currentRaidProjectionPacket struct {
	opcode       uint16
	body         []byte
	symbolCursor uint64
}

// Native 585 -> 01A65320 -> the current controller vtbl+0x18 (Anton
// 01878400, Luke 01111F20) enqueues dstr30207 whenever a row's NEW state
// is 3; the old state is never compared. b.Dungeons keeps state 3 for the whole
// phase after a dungeon is finished, so re-publishing the full map on every
// ProgressVersion bump repeats that prompt. 585 carries a variable row list, so
// publish only rows whose state changed; a first subscription, a reconnect and
// a new projection identity still get the complete snapshot.
//
// Anton and Luke share this edge-triggered consumer. FiendWar has its own
// projection owner and does not inherit their row delta.
type currentRaidMapProjection struct {
	rows      map[uint32]byte
	infection uint32
	identity  currentRaidProjectionIdentity
	valid     bool
}

// packets returns the 585 frames this projection must publish and the cache to
// commit only after the whole batch reached the socket.
func (c currentRaidMapProjection) packets(mode byte, resubscribe bool, identity currentRaidProjectionIdentity, rows []raid.DungeonState, infection uint32, fullBody []byte) ([]currentRaidProjectionPacket, currentRaidMapProjection, error) {
	full := (mode != 1 && mode != 2) || resubscribe || !c.valid || c.identity != identity
	delta, cache := currentRaidMapRowDelta(c.rows, rows)
	next := currentRaidMapProjection{rows: cache, infection: infection, identity: identity, valid: true}
	if full {
		return []currentRaidProjectionPacket{{opcode: 585, body: fullBody}}, next, nil
	}
	if len(delta) > 0 {
		body, err := raid.BuildDungeonStateBody(delta, infection)
		if err != nil {
			return nil, c, err
		}
		return []currentRaidProjectionPacket{{opcode: 585, body: body}}, next, nil
	}
	// The infection word is the last field of every 585. A change limited to it
	// must still be published: an empty row count with the new infection.
	if c.infection != infection {
		body, err := raid.BuildDungeonStateBody(nil, infection)
		if err != nil {
			return nil, c, err
		}
		return []currentRaidProjectionPacket{{opcode: 585, body: body}}, next, nil
	}
	return nil, next, nil
}

func currentRaidMapRowDelta(previous map[uint32]byte, rows []raid.DungeonState) ([]raid.DungeonState, map[uint32]byte) {
	next := make(map[uint32]byte, len(rows))
	delta := make([]raid.DungeonState, 0, len(rows))
	for _, row := range rows {
		next[row.ID] = row.State
		if previous == nil {
			delta = append(delta, row)
			continue
		}
		if old, ok := previous[row.ID]; !ok || old != row.State {
			delta = append(delta, row)
		}
	}
	return delta, next
}

// currentRaidMapProjectionRows decodes the body this package encodes through
// raid.BuildDungeonStateBody so delta and snapshot share one row owner.
func currentRaidMapProjectionRows(body []byte) ([]raid.DungeonState, uint32, error) {
	if len(body) < 6 || body[0] != 0 {
		return nil, 0, fmt.Errorf("raid map projection header invalid")
	}
	count := int(body[1])
	if len(body) != 2+count*5+4 {
		return nil, 0, fmt.Errorf("raid map projection length mismatch")
	}
	rows := make([]raid.DungeonState, 0, count)
	for i := 0; i < count; i++ {
		base := 2 + i*5
		rows = append(rows, raid.DungeonState{ID: binary.LittleEndian.Uint32(body[base:]), State: body[base+4]})
	}
	return rows, binary.LittleEndian.Uint32(body[2+count*5:]), nil
}

// recordCurrentRaidMapProjection seeds the delta cache from a full 585 another
// owner already wrote (the battle-state start packet), so the same round does
// not publish a second, identical map.
func (o *currentRaidProjectionOwner) recordCurrentRaidMapProjection(identity currentRaidProjectionIdentity, body []byte) error {
	rows, infection, err := currentRaidMapProjectionRows(body)
	if err != nil {
		return err
	}
	cache := make(map[uint32]byte, len(rows))
	for _, row := range rows {
		cache[row.ID] = row.State
	}
	// Replace the whole cache in one assignment: a new start packet must never
	// inherit row or infection state from the previous identity.
	o.mapProjection = currentRaidMapProjection{rows: cache, infection: infection, identity: identity, valid: true}
	return nil
}

func currentRaidTimerProjection(previous, next map[raid.AntonTimerKey]raid.AntonTimer) ([]currentRaidProjectionPacket, error) {
	keys := make(map[raid.AntonTimerKey]bool, len(previous)+len(next))
	for key := range previous {
		keys[key] = true
	}
	for key := range next {
		keys[key] = true
	}
	ordered := make([]raid.AntonTimerKey, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Kind != ordered[j].Kind {
			return ordered[i].Kind < ordered[j].Kind
		}
		return ordered[i].DungeonID < ordered[j].DungeonID
	})
	var packets []currentRaidProjectionPacket
	for _, key := range ordered {
		if key.Kind < 1 || key.Kind > 3 || key.DungeonID == 0 {
			return nil, fmt.Errorf("raid dungeon timer key invalid")
		}
		old, existed := previous[key]
		now, present := next[key]
		if !present {
			packets = append(packets, currentRaidProjectionPacket{opcode: 596, body: raid.BuildTimerBody(key.Kind, key.DungeonID, 0, 0)})
			continue
		}
		if now.Duration == 0 || now.End.IsZero() || now.End.Unix() < int64(now.Duration) || now.End.Unix() > math.MaxUint32 {
			return nil, fmt.Errorf("raid dungeon timer deadline invalid")
		}
		if existed && old == now {
			continue
		}
		packets = append(packets, currentRaidProjectionPacket{opcode: 596, body: raid.BuildTimerBody(key.Kind, key.DungeonID, uint32(now.End.Unix()), now.Duration)})
	}
	return packets, nil
}

func currentRaidOrderedSymbolProjection(state *raid.AntonProgression, cursor uint64) ([]currentRaidProjectionPacket, error) {
	if state == nil {
		return nil, nil
	}
	writes, err := state.SymbolWritesAfter(cursor)
	if err != nil {
		return nil, err
	}
	var packets []currentRaidProjectionPacket
	for len(writes) > 0 {
		n := min(len(writes), 255)
		values := make([]raid.SymbolValue, n)
		for i := range values {
			values[i] = writes[i].SymbolValue
		}
		body, err := raid.BuildOrderedSymbolBody(values)
		if err != nil {
			return nil, err
		}
		packets = append(packets, currentRaidProjectionPacket{opcode: 583, body: body, symbolCursor: writes[n-1].Sequence})
		writes = writes[n:]
	}
	return packets, nil
}

// initial=true is exclusively the newly started phase. Reconnection restores
// values and subscribes at the current cursor, never replaying old instructions.
func (s *Service) sendCurrentRaidProgressProjectionLocked(session *gameSession, state runtimeRaidState, initial, resubscribe bool) error {
	o := &session.raidProjection
	if o.sessionRestorePending && !resubscribe {
		return nil
	}
	b := state.Battle
	if b != nil && b.FiendWar != nil {
		return s.sendCurrentFiendWarProjectionPreparedLocked(session, state, initial, resubscribe)
	}
	identity := currentRaidProjectionIdentity{InstanceID: b.InstanceID, Phase: b.Phase, CharID: session.selectedCharacterID, Generation: session.characterGeneration}
	if b.ChannelID != session.channel.ID || b.ChannelType != session.channel.Type {
		return fmt.Errorf("raid projection frozen channel mismatch")
	}
	if o.failed {
		return fmt.Errorf("raid projection requires a replacement connection after transport failure")
	}
	if !resubscribe && o.initialized && o.identity == identity && b.ProgressVersion <= o.version {
		return nil
	}
	fresh := resubscribe || !o.initialized || o.identity != identity
	var singleHP []byte
	if b.Single && b.Mode == 1 {
		var err error
		singleHP, err = currentSingleAntonHPBody(b)
		if err != nil {
			return err
		}
	}
	infection := uint32(0)
	if b.Anton != nil {
		infection = b.Anton.InfectionDungeon()
	}
	mapBody, err := currentRaidDungeonProjectionBody(b, infection)
	if err != nil {
		return err
	}
	rows, mapInfection, err := currentRaidMapProjectionRows(mapBody)
	if err != nil {
		return err
	}
	mapPackets, nextMapProjection, err := o.mapProjection.packets(b.Mode, resubscribe, identity, rows, mapInfection, mapBody)
	if err != nil {
		return err
	}
	packets := make([]currentRaidProjectionPacket, 0, len(mapPackets)+len(rows))
	packets = append(packets, mapPackets...)
	if b.Mode == 2 && !b.Single {
		coinBody, err := currentLukePhaseCoinBody(b)
		if err != nil {
			return err
		}
		// Absolute snapshot on initial phase, reconnect and every committed
		// progress update. No client-side zero/reset guesses survive a restore.
		packets = append(packets, currentRaidProjectionPacket{opcode: 775, body: coinBody})
	}
	cursor := o.symbolCursor
	previousTimers := o.timers
	if fresh {
		cursor = 0
		// Clear known timers from the previous phase as well as all symbol
		// values. The reset sentinel consumes exactly one pair in native583.
		clearTimers, err := currentRaidTimerProjection(previousTimers, nil)
		if err != nil {
			return err
		}
		packets = append(packets, clearTimers...)
		previousTimers = nil
		if b.Anton != nil || singleHP != nil {
			packets = append(packets, currentRaidProjectionPacket{opcode: 583, body: []byte{1, 0, 0, 0, 0, 0, 0, 0, 0}})
		}
		if b.Anton != nil {
			values := b.Anton.ReconnectSymbols()
			body, err := raid.BuildSymbolBody(values)
			if err != nil {
				return err
			}
			packets = append(packets, currentRaidProjectionPacket{opcode: 583, body: body})
			if !initial {
				cursor = b.Anton.SymbolSequence()
			}
		}
		if !initial {
			if b.Phase >= byte(len(b.Configuration.PhaseLimitSeconds)) || b.Deadline.Unix() < 0 || b.Deadline.Unix() > math.MaxUint32 {
				return fmt.Errorf("raid reconnect phase clock unavailable")
			}
			clockEnd := b.Deadline
			configured := b.Configuration.PhaseLimitSeconds[b.Phase] + b.Configuration.StartDelaySeconds
			remainingKind := byte(0)
			// A retained subscriber already has the finished reward projection's
			// signature. Rejoin must restore its current break clock here, not
			// overwrite it with the completed phase's old combat deadline and
			// rely on an identical reward projection to send the break again.
			if b.PhaseCompleted && !b.Single && b.Phase == 0 {
				if flow := b.RewardFlow[0]; flow != nil && flow.InstanceID == b.InstanceID && flow.Phase == b.Phase && flow.Mode == b.Mode && !flow.FinishedAt.IsZero() && !flow.BreakUntil.IsZero() {
					clockEnd, configured, remainingKind = flow.BreakUntil, flow.Configuration.PhaseBreakSeconds, 1
				}
			}
			seconds := int64(math.Ceil(time.Until(clockEnd).Seconds()))
			if seconds < 0 {
				seconds = 0
			}
			end, duration := uint32(clockEnd.Unix()), currentRaidNativeDuration(b.Mode, clockEnd, configured, time.Now())
			if b.TimedOut {
				end, duration, seconds = 0, 0, 0
			}
			packets = append(packets, currentRaidProjectionPacket{opcode: 596, body: raid.BuildTimerBody(0, 0, end, duration)}, currentRaidProjectionPacket{opcode: 597, body: raid.BuildRemainingTimeBody(remainingKind, uint32(seconds))})
		}
	}
	if !fresh && !o.phaseDeadline.IsZero() && !o.phaseDeadline.Equal(b.Deadline) && !b.TimedOut && !b.PhaseCompleted &&
		int(b.Phase) < len(b.Configuration.PhaseLimitSeconds) && b.Deadline.Unix() >= 0 && b.Deadline.Unix() <= math.MaxUint32 {
		configured := b.Configuration.PhaseLimitSeconds[b.Phase] + b.Configuration.StartDelaySeconds
		seconds := int64(math.Ceil(time.Until(b.Deadline).Seconds()))
		if seconds < 0 {
			seconds = 0
		}
		end, duration := uint32(b.Deadline.Unix()), currentRaidNativeDuration(b.Mode, b.Deadline, configured, time.Now())
		packets = append(packets, currentRaidProjectionPacket{opcode: 596, body: raid.BuildTimerBody(0, 0, end, duration)}, currentRaidProjectionPacket{opcode: 597, body: raid.BuildRemainingTimeBody(0, uint32(seconds))})
	}
	if singleHP != nil {
		packets = append(packets, currentRaidProjectionPacket{opcode: 583, body: singleHP})
	}
	symbols, err := currentRaidOrderedSymbolProjection(b.Anton, cursor)
	if err != nil {
		o.failed = true
		if session.conn != nil {
			_ = session.conn.Close()
		}
		return err
	}
	packets = append(packets, symbols...)
	var nextTimers map[raid.AntonTimerKey]raid.AntonTimer
	if b.Anton != nil && !b.TimedOut {
		nextTimers = b.Anton.Timers()
	}
	timers, err := currentRaidTimerProjectionForMode(b.Mode, previousTimers, nextTimers, time.Now())
	if err != nil {
		return err
	}
	packets = append(packets, timers...)
	nextParticipation, err := currentRaidParticipationPositions(b, state.Members)
	if err != nil {
		return err
	}
	previousClearEvents := o.clearEvents
	if !o.initialized || o.identity != identity {
		previousClearEvents = nil
	}
	participationPackets, clearEvents := currentRaidParticipationProjection(o.participation, nextParticipation, fresh, previousClearEvents)
	packets = append(packets, participationPackets...)
	partyStatusPkt, nextPartyStatusSig, hasPartyStatus, err := currentRaidPartyStatusPacket(state, nextParticipation)
	if err != nil {
		return err
	}
	// NOTI 634 (0x027a) 必须跟在 NOTI 584 之后下发，确保 0x02001b40 调用 0x01a57c50
	// 反查成员所在副本时能命中最新占用表，并在开团/换阶段 587 清空列表后立即重建小队列表。
	if hasPartyStatus && (fresh || !o.partyStatusSent || len(participationPackets) > 0 || o.partyStatusSignature != nextPartyStatusSig) {
		packets = append(packets, partyStatusPkt)
	}
	buffStatusPkt, nextBuffStatusSig, hasBuffStatus, err := currentRaidBuffStatusPacket(state)
	if err != nil {
		return err
	}
	if hasBuffStatus && (fresh || !o.buffStatusSent || o.buffStatusSignature != nextBuffStatusSig) {
		packets = append(packets, buffStatusPkt)
	}
	memberClearCounts := currentRaidMemberClearCounters(state)
	memberClearsSynced := true
	if !sameCurrentRaidMemberClearCounters(o.memberClearCounts, memberClearCounts) {
		if !fresh && !initial && !resubscribe && sessionInDungeon(session) {
			// Defer full 20-member NOTI 591 roster rebuilds while this viewer is
			// actively fighting inside a dungeon; keep the previous counter map so
			// it syncs immediately on the first refresh after returning to town.
			memberClearsSynced = false
		} else {
			// Accepted clears change the table's Field56 independently of map/584
			// positions. Push it now instead of waiting for a manual info request,
			// new member or manager action to rebuild the roster.
			body, err := s.buildRuntimeRaidRosterBody(state)
			if err != nil {
				return err
			}
			packets = append(packets, currentRaidProjectionPacket{opcode: raid.RaidMemberRefreshMsgID, body: body})
		}
	}
	for _, packet := range packets {
		if err := s.sendGameUpperRawClassCodec(session, packet.opcode, packet.body, 0, true); err != nil {
			o.failed = true
			// A partial event frame cannot be safely replayed on this socket.
			if session.conn != nil {
				_ = session.conn.Close()
			}
			return err
		}
		s.traceCurrentAntonBarrierProjection(session, b, packet, fresh, cursor)
		if packet.symbolCursor != 0 {
			cursor = packet.symbolCursor
		}
	}
	o.participation, o.clearEvents = nextParticipation, clearEvents
	if memberClearsSynced {
		o.memberClearCounts = memberClearCounts
	}
	if hasPartyStatus {
		o.partyStatusSignature, o.partyStatusSent = nextPartyStatusSig, true
	}
	if hasBuffStatus {
		o.buffStatusSignature, o.buffStatusSent = nextBuffStatusSig, true
	}
	o.phaseDeadline = b.Deadline
	o.mapProjection = nextMapProjection
	o.identity, o.version, o.symbolCursor, o.timers, o.initialized = identity, b.ProgressVersion, cursor, nextTimers, true
	if b.Mode == 2 && !b.Single && b.FiendWar == nil && (initial || resubscribe) {
		// For current Luke, every production caller of initial/resubscribe
		// progress sends metadata immediately before it. Ordinary background
		// progress (false,false) must not claim that the new client has metadata.
		o.metadataReadyIdentity, o.metadataReady = identity, true
	}
	if fresh {
		o.startTransitionSent = initial || resubscribe
	}
	return nil
}

// Caller holds only the subscriber mutex. Aggregate locking ends before IO.
func (s *Service) latestCurrentRaidProjectionState(session *gameSession, state runtimeRaidState) (runtimeRaidState, error) {
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	live, err := s.currentRaidLiveProjectionLocked(session, currentRaidProjectionExpectation{
		RaidKey:        state.RaidKey,
		InstanceID:     state.Battle.InstanceID,
		Phase:          state.Battle.Phase,
		MatchIdentity:  true,
		RequireStarted: true,
	})
	if err != nil {
		return runtimeRaidState{}, err
	}
	return cloneRuntimeRaidState(*live), nil
}

type currentRaidProjectionExpectation struct {
	RaidKey        uint32
	InstanceID     string
	Phase          byte
	MatchIdentity  bool
	RequireStarted bool
}

// currentRaidLiveProjectionLocked is the shared security gate for current
// clients reading a raid projection. Callers hold raidMu. The returned state
// remains live and must only be inspected while that lock is held.
func (s *Service) currentRaidLiveProjectionLocked(session *gameSession, expected currentRaidProjectionExpectation) (*runtimeRaidState, error) {
	if session == nil {
		return nil, fmt.Errorf("raid projection instance/phase replaced")
	}
	live := s.runtimeRaidByMemberLocked(session.selectedCharacterID)
	valid := live != nil && live.Battle != nil && (!expected.RequireStarted || live.Started)
	if valid && expected.MatchIdentity {
		valid = live.RaidKey == expected.RaidKey && live.Battle.InstanceID == expected.InstanceID && live.Battle.Phase == expected.Phase
	}
	if !valid || live.Battle.MemberAccounts[session.selectedCharacterID] != s.accountIDForSession(session) {
		return nil, fmt.Errorf("raid projection instance/phase replaced")
	}
	if live.Battle.ChannelID != session.channel.ID || live.Battle.ChannelType != session.channel.Type {
		return nil, fmt.Errorf("raid projection frozen channel mismatch")
	}
	return live, nil
}

// Caller holds session.raidProjection.mu. Initial and resubscribe projections
// perform a full repository authentication check; steady-state incremental
// updates for an already initialized instance/phase/generation rely on the
// frozen MemberAccounts binding and live session token state so 20-member raid
// broadcasts do not hammer MySQL on every member's single-threaded event loop.
func (s *Service) currentRaidProjectionAuthenticatedLocked(session *gameSession, state runtimeRaidState, initial, resubscribe bool) bool {
	if session == nil || state.Battle == nil {
		return false
	}
	b := state.Battle
	if runtimeRaidMemberIndex(state, session.selectedCharacterID) < 0 ||
		b.MemberAccounts[session.selectedCharacterID] == "" ||
		b.MemberAccounts[session.selectedCharacterID] != s.accountIDForSession(session) {
		return false
	}
	identity := currentRaidProjectionIdentity{
		InstanceID: b.InstanceID,
		Phase:      b.Phase,
		CharID:     session.selectedCharacterID,
		Generation: session.characterGeneration,
	}
	if !initial && !resubscribe && session.raidProjection.initialized && session.raidProjection.identity == identity {
		bound, ok := s.boundGameSessionCharacterSnapshot(session)
		return ok && bound.character == session.selectedCharacterID && bound.generation == session.characterGeneration &&
			session.loginPacketSeen && session.accountFromToken && !session.loginRevoked.Load() &&
			s.boundGameSessionCharacterCurrent(bound)
	}
	return s.currentRaidAuthenticated(session)
}

func (s *Service) sendCurrentRaidProgressProjection(session *gameSession, state runtimeRaidState, initial, resubscribe bool) error {
	if session == nil || state.Battle == nil {
		return fmt.Errorf("raid projection unavailable")
	}
	session.raidProjection.mu.Lock()
	defer session.raidProjection.mu.Unlock()
	if !s.currentRaidProjectionAuthenticatedLocked(session, state, initial, resubscribe) {
		return fmt.Errorf("raid projection frozen owner unavailable")
	}
	// Re-read after acquiring the subscriber mutex: a callback that waited
	// behind a newer send must neither roll back maps nor replay old effects.
	var err error
	state, err = s.latestCurrentRaidProjectionState(session, state)
	if err != nil {
		return err
	}
	return s.sendCurrentRaidProgressProjectionLocked(session, state, initial, resubscribe)
}
