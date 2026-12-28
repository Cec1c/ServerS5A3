package quest

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func isPVPWinDefinition(definition Definition) bool {
	return normalizeQuestTag(definition.Type) == "pvp quest" && definition.SubType == 1 &&
		len(definition.IntData) == 2 && definition.IntData[0] > 0 &&
		definition.IntData[0] <= math.MaxUint32 && (definition.IntData[1] == 0 || definition.IntData[1] == -1)
}

type PVPProgressResult struct {
	Quest            dnfrepo.QuestRecord
	SnapshotRequired bool
}

// ApplyPVPWin consumes one authoritative ranked 1v1 win. The existing quest
// finish transaction remains responsible for granting the quest reward.
func (o *Owner) ApplyPVPWin(ctx context.Context, catalog *Catalog, accountID, characterID, completionKey string, completedAt time.Time) (PVPProgressResult, error) {
	if o == nil || o.repositories.CharacterSettlement == nil || catalog == nil {
		return PVPProgressResult{}, ErrOwnerUnavailable
	}
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(characterID) == "" ||
		strings.TrimSpace(completionKey) == "" || completedAt.IsZero() {
		return PVPProgressResult{}, fmt.Errorf("PVP quest completion identity/time missing")
	}
	digest := sha256.Sum256([]byte(completionKey))
	var result PVPProgressResult
	err := o.repositories.CharacterSettlement.WithinCharacterSettlement(ctx, characterID, func(tx dnfrepo.Group) error {
		if tx.Character == nil || tx.Quest == nil {
			return ErrOwnerUnavailable
		}
		character, found, err := tx.Character.Load(ctx, characterID)
		if err != nil {
			return err
		}
		if !found || character.CharacterID != characterID || character.AccountID != accountID {
			return ErrCharacterNotFound
		}
		record, found, err := tx.Quest.Load(ctx, characterID)
		if err != nil {
			return err
		}
		if found && record.CharacterID != characterID {
			return fmt.Errorf("PVP quest character mismatch")
		}
		result.Quest = dnfrepo.CloneQuest(record)
		result.SnapshotRequired = found
		replayed := true
		for i := 0; i < 4; i++ {
			v, exists := character.Stats[fmt.Sprintf("pvp_quest_receipt_%d", i)]
			replayed = replayed && exists && v == int64(binary.LittleEndian.Uint64(digest[i*8:]))
		}
		if replayed {
			return nil
		}
		var fields []dnfrepo.QuestField
		seen := make(map[int64]bool)
		visit := func(states map[int64]dnfrepo.QuestState, field dnfrepo.QuestField) {
			changed := false
			for id, state := range states {
				if seen[id] {
					continue
				}
				seen[id] = true
				definition, exists := catalog.Find(id)
				if !exists || !isPVPWinDefinition(definition) || !isActiveQuestStatus(state.Status) ||
					state.ProgressValue <= 0 || state.ProgressValue > definition.IntData[0] || state.UpdatedAt.After(completedAt) {
					continue
				}
				state.ProgressValue--
				state.UpdatedAt = completedAt
				if state.Extra == nil {
					state.Extra = make(map[string]string)
				}
				state.Extra["completion_kind"] = "pvp_win"
				state.Extra["completion_key"] = completionKey
				state.Extra["pvf_path"] = definition.Path
				if state.ProgressValue == 0 {
					state.Extra["reward_state"] = "pending"
				}
				states[id] = state
				changed = true
			}
			if changed {
				fields = append(fields, field)
			}
		}
		visit(result.Quest.States, dnfrepo.QuestFieldStates)
		visit(result.Quest.Progress, dnfrepo.QuestFieldProgress)
		if len(fields) > 0 {
			result.Quest.UpdatedAt = completedAt
			if err := dnfrepo.SaveQuestFields(ctx, tx.Quest, result.Quest, fields...); err != nil {
				return err
			}
		}
		character = dnfrepo.CloneCharacter(character)
		if character.Stats == nil {
			character.Stats = make(map[string]int64)
		}
		for i := 0; i < 4; i++ {
			character.Stats[fmt.Sprintf("pvp_quest_receipt_%d", i)] = int64(binary.LittleEndian.Uint64(digest[i*8:]))
		}
		return dnfrepo.SaveCharacterFields(ctx, tx.Character, character, dnfrepo.CharacterFieldStats)
	})
	if err != nil {
		return PVPProgressResult{}, err
	}
	return result, nil
}

func isPVPRank(d Definition) bool {
	tag := normalizeQuestTag(d.Type)
	return tag == "pvp rank" || tag == "pvp quest" && d.SubType == 8
}

func rankSatisfied(d Definition, grade int64) bool {
	return len(d.IntData) == 1 && d.IntData[0] > 0 && grade >= d.IntData[0]
}

// These IDs must fail closed even if the catalog is offline and a legacy
// acceptance row carries no type. The threshold always comes from PVF.
func knownRankID(id int64) bool {
	return id == 349 || id == 4742 || id == 4744 || id >= 6663 && id <= 6671
}

func projectRank(state dnfrepo.QuestState, d Definition, grade int64, now time.Time) dnfrepo.QuestState {
	state.UpdatedAt = now
	if state.Extra == nil {
		state.Extra = map[string]string{}
	}
	if rankSatisfied(d, grade) {
		state.ProgressValue = 0
		if state.Extra["completion_key"] == "" {
			state.Extra["completion_key"] = fmt.Sprintf("pvp-rank/%d/%d", d.ID, now.UnixNano())
		}
		state.Extra["completion_kind"] = "pvp_rank"
		state.Extra["reward_state"] = clearMapRewardPending
	} else {
		state.ProgressValue = 1
		delete(state.Extra, "completion_key")
		delete(state.Extra, "completion_kind")
		delete(state.Extra, "reward_state")
	}
	return state
}

// SyncPVPRank runs inside the same transaction as the duel ledger. Both
// promotions and demotions use current grade, never the personal best.
func SyncPVPRank(ctx context.Context, tx dnfrepo.Group, ch dnfrepo.CharacterRecord, now time.Time, load func(context.Context) (*Catalog, error)) error {
	if tx.Quest == nil {
		return ErrOwnerUnavailable
	}
	record, found, err := tx.Quest.Load(ctx, ch.CharacterID)
	if err != nil || !found {
		return err
	}
	if record.CharacterID != ch.CharacterID {
		return ErrCharacterNotFound
	}
	record = dnfrepo.CloneQuest(record)
	var catalog *Catalog
	var fields []dnfrepo.QuestField
	for _, field := range []dnfrepo.QuestField{dnfrepo.QuestFieldStates, dnfrepo.QuestFieldProgress} {
		states := record.States
		if field == dnfrepo.QuestFieldProgress {
			states = record.Progress
		}
		changed := false
		for id, state := range states {
			if !isActiveQuestStatus(state.Status) {
				continue
			}
			if catalog == nil {
				catalog, err = load(ctx)
				if err != nil {
					return err
				}
				if catalog == nil {
					return ErrQuestDefinitionMissing
				}
			}
			d, ok := catalog.Find(id)
			if !ok || !isPVPRank(d) {
				if knownRankID(id) {
					return ErrQuestDefinitionMissing
				}
				continue
			}
			ready := rankSatisfied(d, ch.Stats["pvp_grade"])
			pending := state.ProgressValue == 0 && state.Extra["reward_state"] == clearMapRewardPending && state.Extra["completion_key"] != ""
			waiting := state.ProgressValue == 1 && state.Extra["reward_state"] == "" && state.Extra["completion_key"] == ""
			if (ready && pending) || (!ready && waiting) {
				continue
			}
			states[id] = projectRank(state, d, ch.Stats["pvp_grade"], now)
			changed = true
		}
		if changed {
			fields = append(fields, field)
		}
	}
	if len(fields) == 0 {
		return nil
	}
	record.UpdatedAt = now
	return dnfrepo.SaveQuestFields(ctx, tx.Quest, record, fields...)
}

func (o *Owner) applyRankTrigger(ctx context.Context, cmd Command, d Definition, result PlanResult) (PlanResult, error) {
	if o.repositories.CharacterSettlement == nil {
		return PlanResult{}, ErrOwnerUnavailable
	}
	err := o.repositories.CharacterSettlement.WithinCharacterSettlement(ctx, result.CharacterID, func(tx dnfrepo.Group) error {
		ch, found, err := tx.Character.Load(ctx, result.CharacterID)
		if err != nil {
			return err
		}
		if !found || ch.CharacterID != result.CharacterID || ch.AccountID != result.AccountID || cmd.AccountID != "" && ch.AccountID != cmd.AccountID {
			return ErrCharacterNotFound
		}
		if !rankSatisfied(d, ch.Stats["pvp_grade"]) {
			return ErrPVPRankRequired
		}
		r, found, err := tx.Quest.Load(ctx, result.CharacterID)
		if err != nil {
			return err
		}
		if !found || r.CharacterID != result.CharacterID {
			return ErrQuestNotActive
		}
		r = dnfrepo.CloneQuest(r)
		state, field, known := mutableQuestState(&r, d.ID)
		if !known || !isActiveQuestStatus(state.Status) {
			return ErrQuestNotActive
		}
		result.ProgressValue = 0
		if state.ProgressValue == 0 && state.Extra["reward_state"] == clearMapRewardPending && state.Extra["completion_key"] != "" {
			result.EchoOnly, result.RankEcho = true, true
			return nil
		}
		r.UpdatedAt = time.Now().UTC()
		state = projectRank(state, d, ch.Stats["pvp_grade"], r.UpdatedAt)
		if field == dnfrepo.QuestFieldStates {
			r.States[d.ID] = state
		} else {
			r.Progress[d.ID] = state
		}
		result.StateChanged = true
		return dnfrepo.SaveQuestFields(ctx, tx.Quest, r, field)
	})
	return result, err
}
