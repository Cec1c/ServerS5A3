package dnfbridge

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"longheng.io/server/internal/modules/dnf/experiencebuff"
	"longheng.io/server/internal/modules/dnf/inventory"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

// Current client class0/174 reads u8 count + (u32 itemID, i32 remaining
// seconds). The item effect method multiplies seconds by 1000 and records a
// local deadline; 0 expires that item and -1 would restart its PVF duration.
// This is the native item-effect path, separate from VariousBuff and swap gear.
const currentExperiencePotionEffectMsgID uint16 = 174

type currentExperiencePotionProjection struct {
	character    uint16
	generation   uint64
	items        map[uint32]bool
	upgradeItems map[uint32]time.Time
	revision     uint64
	timerName    string
}

func currentExperiencePotionRows(c repo.CharacterRecord, now time.Time) (map[uint32]uint32, time.Time) {
	rows := make(map[uint32]uint32)
	var next time.Time
	for _, kind := range []string{experiencebuff.Clear, experiencebuff.Quest} {
		p := "experience_potion_" + kind + "_"
		id, end := c.Stats[p+"item_id"], c.Stats[p+"until_ms"]
		// Bonus validates the same rate/time ledger used by settlement. A base
		// of 10000 preserves every allowed positive basis-point value.
		if id <= 0 || id > math.MaxUint32 || experiencebuff.Bonus(c, kind, 10000, now) == 0 {
			continue
		}
		left := end - now.UnixMilli()
		if left <= 0 || left > int64(30*24*time.Hour/time.Millisecond) {
			continue
		}
		// The client multiplies using signed i32 milliseconds. Long valid
		// ledgers are refreshed before that native interval reaches its limit.
		seconds := min((left+999)/1000, int64(math.MaxInt32/1000))
		rows[uint32(id)] = uint32(seconds)
		due := time.UnixMilli(end)
		if refresh := now.Add(time.Duration(seconds) * time.Second); refresh.Before(due) {
			due = refresh
		}
		if next.IsZero() || due.Before(next) {
			next = due
		}
	}
	return rows, next
}

func buildCurrentExperiencePotionEffects(rows map[uint32]uint32, previous map[uint32]bool) []byte {
	keys := make([]uint32, 0, len(rows)+len(previous))
	for id := range rows {
		keys = append(keys, id)
	}
	for id := range previous {
		if _, ok := rows[id]; !ok {
			keys = append(keys, id)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	body := make([]byte, 1+len(keys)*8)
	body[0] = byte(len(keys))
	for i, id := range keys {
		binary.LittleEndian.PutUint32(body[1+i*8:], id)
		binary.LittleEndian.PutUint32(body[5+i*8:], rows[id])
	}
	return body
}

// An item may have been renewed after the first read. Use the locked record
// both for deletion and for the next projection.
func (s *Service) pruneExpiredUpgradePotions(ctx context.Context, charID uint16, account string) (c repo.CharacterRecord, found bool, err error) {
	group, ok := s.repositoryGroup()
	if !ok || group.CharacterAssets == nil {
		return c, false, repo.ErrCharacterAssetTransactionUnavailable
	}
	id := strconv.Itoa(int(charID))
	err = group.CharacterAssets.WithinCharacterAssets(ctx, id, func(chars repo.CharacterRepository, _ repo.InventoryRepository, _ repo.EquipmentRepository) error {
		var loadErr error
		c, found, loadErr = chars.Load(ctx, id)
		if loadErr != nil || !found {
			return loadErr
		}
		if c.CharacterID != id || c.AccountID != account {
			return fmt.Errorf("upgrade potion character owner mismatch")
		}
		c = repo.CloneCharacter(c)
		if inventory.PruneExpiredUpgradePotions(c, s.gameplayNow()) {
			return repo.SaveCharacterFields(ctx, chars, c, repo.CharacterFieldStats)
		}
		return nil
	})
	return c, found, err
}

// Called only from the session event owner after consumption or scene setup.
func (s *Service) sendCurrentPotionEffects(p *gameSession, usedItem uint32) error {
	identity, bound := s.boundGameSessionCharacterSnapshot(p)
	if !bound || identity.generation == 0 || p.channelExitAcknowledged {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	c, found, err := s.loadExperiencePotionCharacter(ctx, p)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	if !s.boundGameSessionCharacterCurrent(identity) {
		return nil
	}
	now := s.gameplayNow()
	upgrades, expired := inventory.UpgradePotionDeadlines(c, now)
	if expired {
		c, found, err = s.pruneExpiredUpgradePotions(ctx, identity.character, s.accountIDForSession(p))
		if err != nil || !found {
			return err
		}
		if !s.boundGameSessionCharacterCurrent(identity) {
			return nil
		}
		now = s.gameplayNow()
		upgrades, _ = inventory.UpgradePotionDeadlines(c, now)
	}
	rows, next := currentExperiencePotionRows(c, now)
	old := p.experiencePotionEffects
	previous := old
	if previous.character != identity.character || previous.generation != identity.generation {
		previous = currentExperiencePotionProjection{}
	}
	// The client applies individual item changes. Clear old upgrade sources
	// before setting the new ones, including across same-socket reselection.
	removed := make(map[uint32]bool)
	// An op44 ACK can also install a shorter source while a stronger or
	// longer source of the same mode still owns this effect.
	if _, active := upgrades[usedItem]; usedItem != 0 && !active {
		removed[usedItem] = true
	}
	for id := range old.upgradeItems {
		if _, active := upgrades[id]; !active {
			removed[id] = true
		}
	}
	if len(removed) != 0 {
		if err := s.sendGameUpperRawClass(p, currentExperiencePotionEffectMsgID, buildCurrentExperiencePotionEffects(nil, removed), 0); err != nil {
			return err
		}
	}
	projection := currentExperiencePotionProjection{
		character: identity.character, generation: identity.generation, revision: old.revision + 1,
		items: make(map[uint32]bool, len(rows)), upgradeItems: upgrades,
	}
	for id := range rows {
		projection.items[id] = true
	}
	for id, end := range upgrades {
		left := end.Sub(now)
		seconds := min((left-1)/time.Second+1, time.Duration(math.MaxInt32/1000))
		rows[id] = uint32(seconds)
		due := now.Add(min(left, seconds*time.Second))
		if next.IsZero() || due.Before(next) {
			next = due
		}
	}
	if len(rows) > 0 || len(previous.items) > 0 {
		if err := s.sendGameUpperRawClass(p, currentExperiencePotionEffectMsgID, buildCurrentExperiencePotionEffects(rows, previous.items), 0); err != nil {
			return err
		}
	}
	queue := s.ensureGameplayTimeQueue()
	if old.timerName != "" {
		queue.Cancel(old.timerName)
	}
	if next.IsZero() {
		p.experiencePotionEffects = projection
		return nil
	}
	// A late retry for an old projection must not replace a renewed timer,
	// even when the character and connection generation are unchanged.
	name := fmt.Sprintf("experience-potion:%p:%d:%d:%d", p, identity.character, identity.generation, projection.revision)
	projection.timerName = name
	p.experiencePotionEffects = projection
	return queue.ScheduleAfter(name, next.Sub(now), func(time.Time) { s.enqueueCurrentExperiencePotionExpiry(identity, name, 0) })
}

func (s *Service) enqueueCurrentExperiencePotionExpiry(identity boundGameSessionCharacter, name string, retry int) {
	if !s.boundGameSessionCharacterCurrent(identity) {
		return
	}
	err := s.tryPostGameSessionCharacterEvent(identity.session, "experience-potion-expiry", identity.character, identity.generation, func() error {
		if !s.boundGameSessionCharacterCurrent(identity) || identity.session.experiencePotionEffects.timerName != name {
			return nil
		}
		return s.sendCurrentPotionEffects(identity.session, 0)
	})
	// The native timer still expires locally when a saturated queue refuses
	// refresh. Retry boundedly, without blocking the shared timer dispatcher.
	if err != nil && retry < 3 && s.boundGameSessionCharacterCurrent(identity) {
		_ = s.ensureGameplayTimeQueue().ScheduleAfter(name, time.Second, func(time.Time) { s.enqueueCurrentExperiencePotionExpiry(identity, name, retry+1) })
	}
}
