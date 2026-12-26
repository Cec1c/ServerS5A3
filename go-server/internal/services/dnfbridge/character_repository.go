package dnfbridge

import (
	"context"
	"errors"
	"sort"
	"time"

	"longheng.io/server/internal/modules/dnf/characterdata"
	dnfpvp "longheng.io/server/internal/modules/dnf/pvp"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func (s *Service) listCharacters(ctx context.Context, repos dnfrepo.Group, accountID string) ([]dnfrepo.CharacterRecord, error) {
	if repos.Character == nil {
		return nil, errCharacterRepositoryMissing
	}
	records, err := repos.Character.ListByAccount(ctx, accountID, defaultCharacterSlots)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(records, func(i, j int) bool {
		if records[i].Slot == records[j].Slot {
			return records[i].CharacterID < records[j].CharacterID
		}
		return records[i].Slot < records[j].Slot
	})
	for idx := range records {
		s.attachEquipmentSummary(ctx, repos, &records[idx])
		if repos.Quest != nil {
			if reader, ok := repos.Quest.(dnfrepo.QuestStatusReader); ok {
				status, _, err := reader.LoadQuestStatus(ctx, records[idx].CharacterID, 2670)
				if err != nil {
					return nil, err
				}
				records[idx].Roster.PVPEntryQuestCompleted = status == "done" || status == "cleared" || status == "completed"
				if !records[idx].Roster.PVPEntryQuestCompleted {
					completed, err := convertedPrivatePVPEntryQuestCompleted(ctx, repos.Quest, records[idx])
					if err != nil {
						return nil, err
					}
					records[idx].Roster.PVPEntryQuestCompleted = completed
				}
				continue
			}
			q, ok, err := repos.Quest.Load(ctx, records[idx].CharacterID)
			if err != nil {
				return nil, err
			}
			if ok {
				state, present := q.States[2670]
				if !present {
					state = q.Progress[2670]
				}
				switch state.Status {
				case "done", "cleared", "completed":
					records[idx].Roster.PVPEntryQuestCompleted = true
				}
			}
			if !records[idx].Roster.PVPEntryQuestCompleted {
				completed, err := convertedPrivatePVPEntryQuestCompleted(ctx, repos.Quest, records[idx])
				if err != nil {
					return nil, err
				}
				records[idx].Roster.PVPEntryQuestCompleted = completed
			}
		}
	}
	return records, nil
}

func convertedPrivatePVPEntryQuestCompleted(ctx context.Context, quests dnfrepo.QuestRepository, character dnfrepo.CharacterRecord) (bool, error) {
	if quests == nil || character.Stats[dnfpvp.PrivateConvertedKey] != 1 {
		return false, nil
	}
	record, found, err := quests.Load(ctx, character.CharacterID)
	if err != nil || !found {
		return false, err
	}
	return dnfpvp.ArcadeTrainingCompleted(character, record), nil
}

func (s *Service) characterNameExists(ctx context.Context, repos dnfrepo.Group, records []dnfrepo.CharacterRecord, name string) (bool, error) {
	if repos.Character == nil {
		return false, errCharacterRepositoryMissing
	}
	if repos.Settings == nil {
		_, found, err := repos.Character.FindIDByName(ctx, name)
		return found, err
	}
	err := characterdata.CheckNameAvailable(ctx, repos.Character, repos.Settings, name, time.Now().UTC())
	if errors.Is(err, dnfrepo.ErrCharacterNameExists) {
		return true, nil
	}
	return false, err
}

func (s *Service) nextCharacterID(ctx context.Context, repos dnfrepo.Group, records []dnfrepo.CharacterRecord) (int, error) {
	if repos.Character == nil {
		return 0, errCharacterRepositoryMissing
	}
	return repos.Character.NextNumericID(ctx)
}

func nextCharacterSlot(records []dnfrepo.CharacterRecord) int {
	used := make(map[int]struct{}, len(records))
	for _, record := range records {
		used[record.Slot] = struct{}{}
	}
	for slot := 0; slot < defaultCharacterSlots; slot++ {
		if _, ok := used[slot]; !ok {
			return slot
		}
	}
	return len(records)
}
