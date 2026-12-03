package quest

import (
	"context"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// Supplied only after an owned Fiend War phase succeeds on the Fiend War
// channel and after the weekly receipt is committed, never from op33.
// ResetHour is the deployment's existing service-day policy (UTC+8 06:00).
type FiendWarPhaseClear struct {
	CharacterID, AccountID, InstanceID string
	CompletedAt                        time.Time
	ResetHour                          int
}

type FiendWarPhaseClearProgress struct {
	QuestID       int64
	ProgressValue int64
	Changed       bool
}

func isFiendWarMissionPhaseClearDefinition(d Definition) bool {
	// Matches Fiend War [raid phase clear] mission quests such as 8643
	// (`[超时空之战]宇宙恶魔`, `[int data] 0 2 10 -1`: phase=0, raidType=2,
	// targetCount=10, role=-1). Role-restricted title quests (`role != -1`)
	// require role evidence and are intentionally excluded here.
	return normalizeQuestTag(d.Type) == "raid phase clear" &&
		d.SubType == 0 &&
		len(d.IntData) == 4 &&
		d.IntData[0] == 0 &&
		d.IntData[1] == 2 &&
		d.IntData[2] >= 1 &&
		d.IntData[2] <= 511 &&
		d.IntData[3] == -1
}

func (c *Catalog) planFiendWarPhaseClear(record dnfrepo.QuestRecord, input FiendWarPhaseClear) (dnfrepo.QuestRecord, []dnfrepo.QuestField, []FiendWarPhaseClearProgress, error) {
	id, err := hex.DecodeString(input.InstanceID)
	if err != nil || len(id) != 16 || input.CharacterID == "" || input.AccountID == "" || record.CharacterID != input.CharacterID || input.CompletedAt.IsZero() || input.ResetHour < 0 || input.ResetHour > 23 {
		return record, nil, nil, fmt.Errorf("Fiend War phase clear identity or clock invalid")
	}
	idSet := make(map[int64]struct{}, len(record.States)+len(record.Progress))
	for qid := range record.States {
		idSet[qid] = struct{}{}
	}
	for qid := range record.Progress {
		idSet[qid] = struct{}{}
	}
	if len(idSet) == 0 {
		return record, nil, nil, nil
	}
	questIDs := make([]int64, 0, len(idSet))
	for qid := range idSet {
		questIDs = append(questIDs, qid)
	}
	sort.Slice(questIDs, func(i, j int) bool { return questIDs[i] < questIDs[j] })

	local := input.CompletedAt.In(time.FixedZone("DNF service UTC+8", 8*60*60))
	day := time.Date(local.Year(), local.Month(), local.Day(), input.ResetHour, 0, 0, 0, local.Location())
	if local.Before(day) {
		day = day.AddDate(0, 0, -1)
	}
	const (
		dayKey      = "fiendwar_phase_clear_day_v1"
		instanceKey = "fiendwar_phase_clear_instance_v1"
	)

	next := dnfrepo.CloneQuest(record)
	fieldSet := make(map[dnfrepo.QuestField]bool)
	var changed []FiendWarPhaseClearProgress
	for _, questID := range questIDs {
		d, found := c.Find(questID)
		if !found || !isFiendWarMissionPhaseClearDefinition(d) {
			continue
		}
		state, field, active := mutableQuestState(&next, questID)
		if !active || !isActiveQuestStatus(state.Status) {
			continue
		}
		if state.ProgressValue < 0 || state.ProgressValue > d.IntData[2] {
			return record, nil, nil, fmt.Errorf("Fiend War quest %d remaining counter %d exceeds requirement %d", questID, state.ProgressValue, d.IntData[2])
		}
		// Reject later activations/updates: a delayed old result must not credit a
		// newly accepted quest or roll back a newer authoritative record.
		if state.UpdatedAt.After(input.CompletedAt) {
			continue
		}
		if stored := state.Extra[dayKey]; stored != "" {
			previous, err := strconv.ParseInt(stored, 10, 64)
			if err != nil || previous <= 0 || previous > day.Unix() || state.Extra[instanceKey] == "" {
				return record, nil, nil, fmt.Errorf("Fiend War quest %d daily receipt inconsistent", questID)
			}
			if previous == day.Unix() || state.Extra[instanceKey] == input.InstanceID {
				continue
			}
		} else if state.Extra[instanceKey] != "" {
			return record, nil, nil, fmt.Errorf("Fiend War quest %d daily receipt missing", questID)
		}
		if state.ProgressValue == 0 {
			continue
		}
		state.ProgressValue -= 1
		state.UpdatedAt = input.CompletedAt
		if state.Extra == nil {
			state.Extra = make(map[string]string)
		}
		state.Extra[dayKey] = strconv.FormatInt(day.Unix(), 10)
		state.Extra[instanceKey] = input.InstanceID
		// Reaching zero only enables normal quest submission. No completed flag,
		// selected reward or inventory mutation happens in this owner.
		if field == dnfrepo.QuestFieldStates {
			next.States[questID] = state
		} else {
			next.Progress[questID] = state
		}
		fieldSet[field] = true
		changed = append(changed, FiendWarPhaseClearProgress{
			QuestID:       questID,
			ProgressValue: state.ProgressValue,
			Changed:       true,
		})
	}
	if len(changed) == 0 {
		return record, nil, nil, nil
	}
	next.UpdatedAt = input.CompletedAt
	fields := make([]dnfrepo.QuestField, 0, len(fieldSet))
	for _, candidate := range []dnfrepo.QuestField{dnfrepo.QuestFieldStates, dnfrepo.QuestFieldProgress} {
		if fieldSet[candidate] {
			fields = append(fields, candidate)
		}
	}
	return next, fields, changed, nil
}

func (o *Owner) ApplyFiendWarPhaseClear(ctx context.Context, catalog *Catalog, input FiendWarPhaseClear) ([]FiendWarPhaseClearProgress, error) {
	if o == nil || o.repositories.CharacterSettlement == nil || catalog == nil {
		return nil, ErrOwnerUnavailable
	}
	var results []FiendWarPhaseClearProgress
	err := o.repositories.CharacterSettlement.WithinCharacterSettlement(ctx, input.CharacterID, func(tx dnfrepo.Group) error {
		if tx.Character == nil || tx.Quest == nil {
			return ErrOwnerUnavailable
		}
		character, found, err := tx.Character.Load(ctx, input.CharacterID)
		if err != nil {
			return err
		}
		if !found || character.CharacterID != input.CharacterID || strings.TrimSpace(character.AccountID) != input.AccountID {
			return fmt.Errorf("Fiend War phase clear frozen account mismatch")
		}
		record, found, err := tx.Quest.Load(ctx, input.CharacterID)
		if err != nil || !found {
			return err
		}
		next, fields, planned, err := catalog.planFiendWarPhaseClear(record, input)
		if err != nil {
			return err
		}
		if len(planned) > 0 {
			if err := dnfrepo.SaveQuestFields(ctx, tx.Quest, next, fields...); err != nil {
				return err
			}
		}
		results = planned
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}
