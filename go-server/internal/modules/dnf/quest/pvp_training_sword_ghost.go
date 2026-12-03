package quest

import (
	"context"
	"slices"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

const (
	pvpTrainingSkillSetupRemaining = 1
	pvpTrainingBookRemaining       = 1 << 18
)

var swordGhostPVPPracticeQuests = [...]int64{2672, 2673, 2674, 2676, 2677, 2678}

func isSwordGhost(character repo.CharacterRecord) bool {
	return character.Job == "0" && character.Stats["grow_type"]&0x0f == 5
}

// IsSwordGhostPVPTrainingQuest 限定采用替代修炼条件的职业和任务。
func (c *Catalog) IsSwordGhostPVPTrainingQuest(character repo.CharacterRecord, questID int64) bool {
	return c.SwordGhostEnabled() && isSwordGhost(character) && slices.Contains(swordGhostPVPPracticeQuests[:], questID)
}

type SwordGhostPVPPracticeResult struct {
	Quests repo.QuestRecord
	Ready  []int64
	Book   PVPTrainingRewardResult
}

// ApplySwordGhostPVPPractice 只接受风铃修炼房实际返场后的服务端调用。
// 复用两个原任务链的编号和交接，逐条推进已接任务的战斗条件。
func (o *Owner) ApplySwordGhostPVPPractice(
	ctx context.Context, catalog *Catalog, accountID, characterID string, now time.Time, allocate FinishItemAllocator,
) (SwordGhostPVPPracticeResult, error) {
	if catalog != nil && !catalog.SwordGhostEnabled() {
		return SwordGhostPVPPracticeResult{}, nil
	}
	if o == nil || o.repositories.CharacterSettlement == nil || catalog == nil || allocate == nil || accountID == "" || characterID == "" {
		return SwordGhostPVPPracticeResult{}, ErrOwnerUnavailable
	}
	var result SwordGhostPVPPracticeResult
	err := o.repositories.CharacterSettlement.WithinCharacterSettlement(ctx, characterID, func(tx repo.Group) error {
		character, found, err := tx.Character.Load(ctx, characterID)
		if err != nil {
			return err
		}
		if !found || character.CharacterID != characterID || character.AccountID != accountID {
			return ErrCharacterNotFound
		}
		if !isSwordGhost(character) {
			return nil
		}
		record, found, err := tx.Quest.Load(ctx, characterID)
		if err != nil || !found {
			return err
		}
		if record.CharacterID != characterID {
			return ErrQuestPersistVerify
		}
		record = repo.CloneQuest(record)
		var fields []repo.QuestField
		for _, id := range swordGhostPVPPracticeQuests {
			definition, exists := catalog.Find(id)
			if !exists {
				continue
			}
			initial, valid := pvpTrainingInitialTrigger(definition)
			state, field, active := mutableQuestState(&record, id)
			if !valid || !active || !isActiveQuestStatus(state.Status) || state.Extra["pvf_path"] != definition.Path ||
				state.ProgressValue <= 0 || state.ProgressValue & ^int64(initial) != 0 {
				continue
			}
			// 单项对练步骤直接计进出房。其余步骤先完成原来的自动加点。
			if initial != 1 && state.ProgressValue&pvpTrainingSkillSetupRemaining != 0 {
				continue
			}
			if id == 2674 {
				if _, valid := pvpTrainingTPReward(definition); !valid {
					return ErrQuestRewardMalformed
				}
				state.ProgressValue = pvpTrainingBookRemaining
				result.Book, err = o.ensurePVPTrainingBook(ctx, tx, character, definition, &state, now, allocate)
				if err != nil {
					return err
				}
			}
			state.ProgressValue = 0
			state.UpdatedAt = now
			if field == repo.QuestFieldStates {
				record.States[id] = state
			} else {
				record.Progress[id] = state
			}
			if !slices.Contains(fields, field) {
				fields = append(fields, field)
			}
			result.Ready = append(result.Ready, id)
		}
		if len(fields) == 0 {
			return nil
		}
		record.UpdatedAt = now
		if err := repo.SaveQuestFields(ctx, tx.Quest, record, fields...); err != nil {
			return err
		}
		result.Quests = record
		return nil
	})
	if err != nil {
		return SwordGhostPVPPracticeResult{}, err
	}
	return result, nil
}
