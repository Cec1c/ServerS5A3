package dnfbridge

import (
	"context"
	"errors"
	"sync/atomic"

	"longheng.io/server/internal/modules/dnf/worldmap"
)

const currentPartyMonsterExperienceQueueLimit = 64

type currentPartyMonsterExperienceReceipt struct {
	room      *runtimeDungeonRoom
	objectKey uint32
}

type currentPartyMonsterExperienceKey struct {
	partyID  uint16
	instance *dungeonPartyInstance
	room     *runtimeDungeonRoom
	scene    *worldmap.DungeonSession
}

type currentPartyMonsterExperienceItem struct {
	identity boundGameSessionCharacter
	key      currentPartyMonsterExperienceKey
	monster  runtimeDungeonMonster
}

// The mailbox only owns routing data. Party membership, life state, room
// ownership and the committed receipt remain authoritative when the recipient
// event runs. Producers atomically prepend to an immutable list. The recipient
// detaches that generation once, reverses it for FIFO order, and leaves later
// arrivals to post their own queued event. Tokens fence stale selections.
type currentPartyMonsterExperienceQueueNode struct {
	item currentPartyMonsterExperienceItem
	next *currentPartyMonsterExperienceQueueNode
}

type currentPartyMonsterExperienceQueueState struct {
	head     *currentPartyMonsterExperienceQueueNode
	count    int
	queued   bool
	identity boundGameSessionCharacter
	token    uint64
}

type currentPartyMonsterExperienceQueue struct {
	state atomic.Pointer[currentPartyMonsterExperienceQueueState]
}

type currentPartyMonsterExperienceEnqueueResult struct {
	token uint64
	post  bool
	stale bool
	full  bool
}

func (q *currentPartyMonsterExperienceQueue) enqueue(item currentPartyMonsterExperienceItem) currentPartyMonsterExperienceEnqueueResult {
	for {
		current := q.state.Load()
		continuing := current != nil && current.queued && current.identity == item.identity
		next := currentPartyMonsterExperienceQueueState{}
		if current != nil {
			next = *current
		}
		if next.queued && next.identity != item.identity {
			if item.identity.generation <= next.identity.generation {
				return currentPartyMonsterExperienceEnqueueResult{stale: true}
			}
			next.head = nil
			next.count = 0
			next.queued = false
			next.identity = boundGameSessionCharacter{}
			next.token++
		}
		if next.count >= currentPartyMonsterExperienceQueueLimit {
			return currentPartyMonsterExperienceEnqueueResult{full: true}
		}
		next.head = &currentPartyMonsterExperienceQueueNode{item: item, next: next.head}
		next.count++
		if !next.queued {
			next.queued = true
			next.identity = item.identity
			next.token++
		}
		if q.state.CompareAndSwap(current, &next) {
			return currentPartyMonsterExperienceEnqueueResult{token: next.token, post: !continuing}
		}
	}
}

func (q *currentPartyMonsterExperienceQueue) detach(token uint64) []currentPartyMonsterExperienceItem {
	for {
		current := q.state.Load()
		if current == nil || token != current.token || !current.queued {
			return nil
		}
		next := &currentPartyMonsterExperienceQueueState{token: current.token}
		if !q.state.CompareAndSwap(current, next) {
			continue
		}
		items := make([]currentPartyMonsterExperienceItem, current.count)
		node := current.head
		for i := len(items) - 1; i >= 0; i-- {
			items[i] = node.item
			node = node.next
		}
		return items
	}
}

func (q *currentPartyMonsterExperienceQueue) discard(token uint64) int {
	for {
		current := q.state.Load()
		if current == nil || token != current.token {
			return 0
		}
		n := current.count
		next := &currentPartyMonsterExperienceQueueState{token: current.token + 1}
		if q.state.CompareAndSwap(current, next) {
			return n
		}
	}
}

func (q *currentPartyMonsterExperienceQueue) discardAll() int {
	for {
		current := q.state.Load()
		next := &currentPartyMonsterExperienceQueueState{}
		n := 0
		if current != nil {
			n = current.count
			next.token = current.token + 1
		}
		if q.state.CompareAndSwap(current, next) {
			return n
		}
	}
}

// Only the accepted combat death fans out. Peer death replays cannot award the
// original killer again. Consecutive kills share one recipient event and one
// progression transaction per level segment.
func (s *Service) dispatchCurrentDungeonMonsterExperienceToPeersLocked(source *gameSession, runtime *runtimeDungeonState, monster runtimeDungeonMonster) {
	if runtime == nil || runtime.partyInstance == nil || runtime.Room == nil || !runtime.Room.HasCombatDeath(monster.ObjectKey) {
		return
	}
	instance, room := runtime.partyInstance, runtime.Room
	partyID := instance.key.PartyID
	sourceIdentity, ok := s.boundGameSessionCharacterSnapshot(source)
	if !ok {
		return
	}
	manager := s.runtimePartyManagerForService()
	snapshot, ok := manager.SnapshotByUser(sourceIdentity.character, sourceIdentity.generation)
	if !ok || snapshot.ID != partyID {
		return
	}
	for _, peer := range s.partyDungeonInstancePeers(runtime, sourceIdentity.character) {
		identity, bound := s.boundGameSessionCharacterSnapshot(peer.Session)
		if !bound || identity.character != peer.CharacterID {
			continue
		}
		eligible := false
		for _, member := range snapshot.Members {
			if member.UserID == identity.character && member.SessionGeneration == identity.generation {
				eligible = true
			}
		}
		if !eligible {
			continue
		}
		item := currentPartyMonsterExperienceItem{
			identity: identity,
			key: currentPartyMonsterExperienceKey{
				partyID: partyID, instance: instance, room: room, scene: peer.Scene,
			},
			monster: monster,
		}
		queued := peer.Session.partyMonsterExperience.enqueue(item)
		if queued.stale {
			continue
		}
		if queued.full {
			run := func() error {
				return s.commitCurrentPartyMonsterExperienceGroup(peer.Session, identity, []currentPartyMonsterExperienceItem{item})
			}
			if err := s.tryPostGameSessionCharacterEvent(peer.Session, "party-monster-experience-overflow", identity.character, identity.generation, run); err != nil {
				s.logGameEvent(source, "game-party-monster-experience-deferred", "peer_char_id", identity.character,
					"monster_object_key", monster.ObjectKey, "error", err)
			}
			continue
		}
		if !queued.post {
			continue
		}
		s.postCurrentPartyMonsterExperienceQueueEvent(peer.Session, identity, queued.token)
	}
}

func (s *Service) drainCurrentPartyMonsterExperienceQueue(session *gameSession, identity boundGameSessionCharacter, token uint64) error {
	items := session.partyMonsterExperience.detach(token)
	if len(items) == 0 {
		return nil
	}
	var groupErr error
	for len(items) != 0 {
		key := items[0].key
		end := 1
		for end < len(items) && items[end].key == key {
			end++
		}
		if err := s.commitCurrentPartyMonsterExperienceGroup(session, identity, items[:end]); err != nil {
			s.logGameEvent(session, "game-party-monster-experience-batch-failed", "character_id", identity.character,
				"count", end, "error", err)
			groupErr = errors.Join(groupErr, err)
		}
		items = items[end:]
	}
	return groupErr
}

func (s *Service) postCurrentPartyMonsterExperienceQueueEvent(session *gameSession, identity boundGameSessionCharacter, token uint64) {
	run := func() error {
		return s.drainCurrentPartyMonsterExperienceQueue(session, identity, token)
	}
	discard := func() {
		if dropped := session.partyMonsterExperience.discard(token); dropped > 0 {
			s.logGameEvent(session, "game-party-monster-experience-discarded", "character_id", identity.character,
				"count", dropped, "reason", "recipient_event_stale_or_closed")
		}
	}
	if err := s.tryPostGameSessionCharacterEventWithDiscard(session, "party-monster-experience", identity.character, identity.generation, run, discard); err != nil {
		discard()
		s.logGameEvent(session, "game-party-monster-experience-deferred", "character_id", identity.character, "error", err)
	}
}

func (s *Service) commitCurrentPartyMonsterExperienceGroup(session *gameSession, identity boundGameSessionCharacter, items []currentPartyMonsterExperienceItem) error {
	session.dungeon.mu.Lock()
	defer session.dungeon.mu.Unlock()
	if !s.boundGameSessionCharacterCurrent(identity) {
		return nil
	}
	current := session.dungeon.runtime
	if current == nil || current.partyInstance == nil || current.Room == nil || len(items) == 0 {
		return nil
	}
	key := items[0].key
	if current.Session != key.scene || current.Room != key.room || current.partyInstance != key.instance || current.townReturnPending {
		return nil
	}
	manager := s.runtimePartyManagerForService()
	live, found := manager.SnapshotByUser(identity.character, identity.generation)
	if !found || live.ID != key.partyID {
		return nil
	}
	key.instance.mu.Lock()
	dead := key.instance.deadMembers[identity.character]
	key.instance.mu.Unlock()
	if dead {
		return nil
	}

	seen := make(map[currentPartyMonsterExperienceReceipt]bool, len(items))
	accepted := make([]currentPartyMonsterExperienceItem, 0, len(items))
	for _, item := range items {
		if item.identity != identity || item.key != key || !key.room.HasCombatDeath(item.monster.ObjectKey) {
			continue
		}
		receipt := currentPartyMonsterExperienceReceipt{room: key.room, objectKey: item.monster.ObjectKey}
		if current.partyExperienceReceipts[receipt] || seen[receipt] {
			continue
		}
		seen[receipt] = true
		accepted = append(accepted, item)
	}
	if len(accepted) == 0 {
		return nil
	}

	resources, err := s.currentDungeonExperienceCommitResources()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	bonusCache := newCurrentDungeonMonsterExperienceBonusCache()

	var pending []currentDungeonDeathBurstAward

	projectedEXP := statU32(current.Character, "exp", 0)
	notification := currentPartyMonsterExperienceNotification{}
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		var results []currentDungeonMonsterExperienceCommitResult
		var err error
		if len(accepted) == 1 && pending[0].result.Award.Gain != 0 {
			// Preserve the single-kill writer for eventless and isolated awards.
			item := pending[0]
			var result currentDungeonMonsterExperienceCommitResult
			result, err = s.commitCurrentDungeonExperience(ctx, session, current, item.tables, item.result)
			results = []currentDungeonMonsterExperienceCommitResult{result}
		} else {
			results, err = s.commitCurrentDungeonExperienceBatch(ctx, session, current, pending)
		}
		if err != nil {
			return err
		}
		if len(results) != len(pending) {
			return errCurrentDungeonMonsterExperienceStateInvalid
		}
		if current.partyExperienceReceipts == nil {
			current.partyExperienceReceipts = make(map[currentPartyMonsterExperienceReceipt]bool)
		}
		for i, result := range results {
			monster := pending[i].monster
			// Commit receipts before any network output. In particular, a
			// notification failure must not grant this kill a second time.
			current.partyExperienceReceipts[currentPartyMonsterExperienceReceipt{room: key.room, objectKey: monster.ObjectKey}] = true
			recordCurrentDungeonMonsterExperience(current, monster, result)
			if result.Award.Gain == 0 {
				continue
			}
			current.Character = result.Character
			notification.last = result
			notification.adventurePending = notification.adventurePending || result.AdventureExperienceGain > 0
			notification.committed++
		}
		pending = nil
		projectedEXP = statU32(current.Character, "exp", 0)
		return nil
	}

	var preparationErr error
	for _, item := range accepted {
		award, err := currentDungeonMonsterExperienceAwardFor(current, item.monster, resources.Sources)
		if err != nil {
			preparationErr = errors.Join(preparationErr, err)
			continue
		}
		result := currentDungeonMonsterExperienceCommitResult{Award: award}
		if award.Gain > 0 {
			result, err = s.prepareCurrentDungeonMonsterExperienceBonusesWithCache(ctx, session, current, result, bonusCache)
			if err != nil {
				preparationErr = errors.Join(preparationErr, err)
				continue
			}
		}
		pending = append(pending, currentDungeonDeathBurstAward{monster: item.monster, result: result, tables: resources.Progression})

		var crossing bool
		projectedEXP, crossing, err = currentDungeonDeathBurstExperienceProjection(current.Character, resources.Progression, projectedEXP, result)
		if err != nil {
			s.logGameEvent(session, "组队击杀升级边界预测失败，恢复即时提交", "error", err)
			crossing = true
		}
		if crossing {
			if commitErr := flush(); commitErr != nil {
				// Earlier level segments already committed. Publish their
				// authoritative state even if the next transaction failed.
				preparationErr = errors.Join(preparationErr, commitErr)
				pending = nil
				break
			}
		}
	}
	preparationErr = errors.Join(preparationErr, flush())
	if notification.committed == 0 {
		return errors.Join(preparationErr, s.flushCurrentMonsterAdventureInfo(session, current))
	}
	body := buildCurrentFinishLoadingCharacterStateBodyWithPresentation(notification.last.Character, notification.last.Skill.Points,
		&currentFinishLoadingExperiencePresentation{GrowthContractBonus: notification.last.GrowthContractBonus})
	if err := s.sendGameUpperRawClass(session, currentDungeonCharacterStateMsgID, body, 0); err != nil {
		return errors.Join(preparationErr, err)
	}
	s.logGameEvent(session, "组队连续击杀经验汇总通知", "committed_count", notification.committed, "body_len", len(body))
	if notification.adventurePending {
		if err := s.sendCurrentMonsterAdventureInfo(session, current, "party_monster_experience_batch_committed"); err != nil {
			return errors.Join(preparationErr, err)
		}
	}
	return errors.Join(preparationErr, s.flushCurrentMonsterAdventureInfo(session, current))
}

type currentPartyMonsterExperienceNotification struct {
	last             currentDungeonMonsterExperienceCommitResult
	committed        int
	adventurePending bool
}
