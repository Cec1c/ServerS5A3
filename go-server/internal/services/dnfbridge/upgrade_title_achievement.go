package dnfbridge

import (
	"context"
	"sort"
	"strconv"
	"strings"

	dnfachievement "longheng.io/server/internal/modules/dnf/achievement"
	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/inventory"
	dnfquest "longheng.io/server/internal/modules/dnf/quest"
)

const upgradeTitleAchievementChronicleRarity int64 = 5

// advanceUpgradeTitleBookAchievements 在 op80（强化/增幅/便携器/强化增幅券）提交成功后，
// 推进称号簿中所有匹配的 [amplify item] 成就任务（例如 6589 破碎的心、6590 凯丽的最爱、
// 6591 尊贵的客人），并下发 C1/417 进度包；达成时同步下发 C0/0x0166 称号簿列表。
func (s *Service) advanceUpgradeTitleBookAchievements(session *gameSession, outcome *alignedcmd.EquipmentUpgradeOutcome) {
	if s == nil || session == nil || outcome == nil || session.selectedCharacterID == 0 || outcome.ItemID == 0 {
		return
	}
	if outcome.Mode != "reinforce" && outcome.Mode != "amplify" {
		return
	}
	if _, _, isGrowthTicket := inventory.GrowthTicketType(int64(outcome.ItemID)); isGrowthTicket {
		return
	}
	mapping := s.currentTitleBookMapping()
	if len(mapping) == 0 {
		return
	}
	itemCatalog, err := s.currentPVFItemCatalog()
	if err != nil || itemCatalog == nil {
		return
	}
	itemDef, err := itemCatalog.ResolveItem(outcome.ItemID)
	if err != nil || itemDef.Kind != dungeonDropItemEquipment {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	questCatalog, err := s.loadQuestCatalog(ctx)
	if err != nil || questCatalog == nil {
		return
	}
	repos, ok := s.repositoryGroup()
	if !ok {
		return
	}
	charLevel := 0
	if repos.Character != nil {
		if ch, found, loadErr := repos.Character.Load(ctx, strconv.FormatUint(uint64(session.selectedCharacterID), 10)); loadErr == nil && found {
			charLevel = ch.Level
		}
	}

	matchedQuestIDs := make([]int32, 0, 4)
	for questID := range mapping {
		qdef, found := questCatalog.Find(int64(questID))
		if !found {
			continue
		}
		if matchesUpgradeTitleAchievement(qdef, outcome, itemDef.Rarity, charLevel) {
			matchedQuestIDs = append(matchedQuestIDs, questID)
		}
	}
	if len(matchedQuestIDs) == 0 {
		return
	}
	sort.Slice(matchedQuestIDs, func(i, j int) bool { return matchedQuestIDs[i] < matchedQuestIDs[j] })

	owner, err := dnfachievement.NewOwner(repos, currentAchievementRewardResolver{service: s})
	if err != nil {
		return
	}
	for _, questID := range matchedQuestIDs {
		result, triggerErr := owner.Trigger(ctx, dnfachievement.Command{
			SelectedCharacterID: session.selectedCharacterID,
			QuestID:             questID,
			Delta1:              1,
		})
		if triggerErr != nil {
			s.logGameEvent(session, "game-upgrade-achievement-trigger-failed",
				"char_id", session.selectedCharacterID,
				"quest_id", questID,
				"reason", triggerErr)
			continue
		}
		if result.AlreadyCompleted {
			continue
		}
		s.logGameEvent(session, "game-upgrade-achievement-trigger",
			"char_id", result.CharacterID,
			"quest_id", result.QuestID,
			"mode", outcome.Mode,
			"item_id", outcome.ItemID,
			"new_level", outcome.NewLevel,
			"destroyed", outcome.Destroyed,
			"remain1", result.Remain1,
			"completed", result.Completed)

		var w packetWriter
		w.writeInt32(int(result.QuestID))
		w.writeUint16(result.Remain1)
		w.writeUint16(result.Remain2)
		w.writeUint16(result.Remain3)
		if err := s.sendGameUpperSuccess(session, currentAchievementTriggerMsgID, w.bytes()); err != nil {
			return
		}
		if result.Completed && result.TitleGranted {
			s.logGameEvent(session, "game-achievement-title-granted",
				"char_id", result.CharacterID,
				"quest_id", result.QuestID,
				"title_item_id", result.TitleItemID,
				"category", result.TitleCategory,
				"slot", result.TitleSlot)
			if err := s.sendCurrentTitleBookList(session, ctx, repos, result.CharacterID, result.TitleCategory); err != nil {
				return
			}
		}
	}
}

// matchesUpgradeTitleAchievement 按 PVF [type] `[amplify item]` 规则判定强化/增幅结果是否命中：
//   - [sub type] 0：强化/增幅成功（且等级提升）
//   - [sub type] 3：强化/增幅失败并摧毁装备（保护券保级不计）
//   - [int data][0]：最低目标等级（-1 不限）
//   - [int data][1]：最低稀有度（-1 不限；>=2 时按 PVF 规则排除 5=勇者装备）
func matchesUpgradeTitleAchievement(qdef dnfquest.Definition, outcome *alignedcmd.EquipmentUpgradeOutcome, rarity int64, charLevel int) bool {
	if outcome == nil {
		return false
	}
	qtype := strings.ToLower(strings.Trim(strings.TrimSpace(qdef.Type), "`"))
	if qtype != "[amplify item]" && qtype != "amplify item" {
		return false
	}
	if qdef.HasLevel && charLevel > 0 {
		if qdef.LevelMin > 0 && charLevel < qdef.LevelMin {
			return false
		}
		if qdef.LevelMax > 0 && charLevel > qdef.LevelMax {
			return false
		}
	}
	switch qdef.SubType {
	case 0:
		if !outcome.Succeeded || outcome.NewLevel <= outcome.OldLevel {
			return false
		}
	case 3:
		if !outcome.Destroyed {
			return false
		}
	default:
		return false
	}
	if len(qdef.IntData) >= 1 && qdef.IntData[0] >= 0 {
		if int64(outcome.NewLevel) < qdef.IntData[0] {
			return false
		}
	}
	if len(qdef.IntData) >= 2 && qdef.IntData[1] >= 0 {
		if rarity < qdef.IntData[1] {
			return false
		}
		if qdef.IntData[1] >= 2 && rarity == upgradeTitleAchievementChronicleRarity {
			return false
		}
	}
	return true
}
