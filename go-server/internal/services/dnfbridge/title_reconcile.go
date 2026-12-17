package dnfbridge

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"longheng.io/server/internal/modules/dnf/achievement"
	"longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

func (s *Service) finishTitleDefinition(ctx context.Context, catalog *quest.Catalog, source int64) *achievement.Definition {
	task, found := catalog.Find(source)
	if !found || strings.Trim(task.RewardType, "[] ") != "title" || len(task.RewardIntData) != 2 {
		return nil
	}
	for id, entry := range s.currentTitleBookMapping() {
		if int64(entry.titleItemID) != task.RewardIntData[0] {
			continue
		}
		def, err := s.resolveAchievementDefinition(ctx, id)
		if err == nil && def.ClearQuest == source {
			return &def
		}
	}
	return nil
}

func (s *Service) sendSettledTitle(ctx context.Context, session *gameSession, repos repo.Group, def achievement.Definition) error {
	var body packetWriter
	body.writeInt32(int(def.QuestID))
	body.writeUint16(0)
	body.writeUint16(0)
	body.writeUint16(0)
	if err := s.sendGameUpperSuccess(session, currentAchievementTriggerMsgID, body.bytes()); err != nil {
		return err
	}
	return s.sendCurrentTitleBookList(session, ctx, repos, strconv.Itoa(int(session.selectedCharacterID)), def.Reward.Category)
}

func (s *Service) advanceDimensionTitles(ctx context.Context, session *gameSession, dungeonID int64, elapsed uint32, replay bool) {
	if replay || dungeonID < 7165 || dungeonID > 7179 {
		return
	}
	repos, ok := s.repositoryGroup()
	if !ok {
		return
	}
	owner, err := achievement.NewOwner(repos, currentAchievementRewardResolver{service: s})
	if err != nil {
		return
	}
	for _, id := range []int32{6558, 6559, 6560, 6561, 6649} {
		def, err := s.resolveAchievementDefinition(ctx, id)
		if err != nil || def.ClearDungeon != dungeonID {
			continue
		}
		result, err := owner.Trigger(ctx, achievement.Command{SelectedCharacterID: session.selectedCharacterID, QuestID: id, ClearedDungeon: dungeonID, ClearTimeMS: elapsed})
		if err != nil {
			s.logGameEvent(session, "game-title-clear-failed", "quest_id", id, "error", err)
			continue
		}
		if result.AlreadyCompleted {
			continue
		}
		if result.TitleGranted {
			err = s.sendSettledTitle(ctx, session, repos, def)
		} else {
			var body packetWriter
			body.writeInt32(int(id))
			body.writeUint16(result.Remain1)
			body.writeUint16(result.Remain2)
			body.writeUint16(result.Remain3)
			err = s.sendGameUpperSuccess(session, currentAchievementTriggerMsgID, body.bytes())
		}
		if err != nil {
			s.logGameEvent(session, "game-title-clear-refresh-failed", "error", err)
			return
		}
	}
}

func (s *Service) titleSnapshotDefinitions(ctx context.Context) []achievement.Definition {
	s.titleSnapshotMu.Lock()
	defer s.titleSnapshotMu.Unlock()
	if s.titleSnapshots != nil {
		return s.titleSnapshots
	}
	mapping := s.currentTitleBookMapping()
	if len(mapping) == 0 {
		return nil
	}
	var defs []achievement.Definition
	for id := range mapping {
		def, err := s.resolveAchievementDefinition(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			continue
		}
		if len(def.Holdings) > 0 || def.DespairFloor > 0 || def.RequiredLevel > 0 {
			defs = append(defs, def)
		}
	}
	slices.SortFunc(defs, func(left, right achievement.Definition) int { return int(left.QuestID) - int(right.QuestID) })
	s.titleSnapshots = defs
	return defs
}

func (s *Service) reconcileTitleHoldings(ctx context.Context, session *gameSession, repos repo.Group, changed []int64) {
	if repos.Inventory == nil || repos.Quest == nil || repos.Character == nil {
		return
	}
	defs := s.titleSnapshotDefinitions(ctx)
	if changed != nil {
		var selected []achievement.Definition
		for _, def := range defs {
			for index := 0; index < len(def.Holdings); index += 2 {
				if slices.Contains(changed, def.Holdings[index]) {
					selected = append(selected, def)
					break
				}
			}
		}
		defs = selected
	}
	if len(defs) == 0 {
		return
	}
	owner, err := achievement.NewOwner(repos, currentAchievementRewardResolver{service: s})
	if err != nil {
		return
	}
	granted, err := owner.Reconcile(ctx, session.selectedCharacterID, defs)
	if err != nil {
		s.logGameEvent(session, "game-title-holdings-failed", "error", err)
		return
	}
	if changed != nil {
		for _, def := range granted {
			if err := s.sendSettledTitle(ctx, session, repos, def); err != nil {
				s.logGameEvent(session, "game-title-refresh-failed", "quest_id", def.QuestID, "error", err)
				return
			}
		}
	}
}
