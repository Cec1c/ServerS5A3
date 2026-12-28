package dnfbridge

import (
	"context"
	"fmt"

	pvp "longheng.io/server/internal/modules/dnf/pvp"
	"longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/skillcmd"
)

// 任务奖励的普通技能快照不能覆盖仍在使用的道场技能。2674的原生领奖
// 会清理训练状态，因此在玩家作出复制/还原选择前恢复已持久化的模式0。
// 本角色训练全部完成后沿用1266选择，PK频道仍投影PK两页。
func (s *Service) sendCurrentPVPDojoQuestSkillRefresh(session *gameSession, result quest.FinishCommitResult) (bool, error) {
	character := result.PostCommitCharacter
	dojo := currentPVPDojoScene(session) && pvp.EffectiveDojoSkillMode(character, result.PostCommitQuest) == 0
	if !dojo && (session == nil || !isPVPChannel(session.channel)) {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	repos, ok := s.repositoryGroup()
	if !ok || character.AccountID != session.accountID {
		return true, fmt.Errorf("道场领奖技能仓储或归属不符")
	}
	record, err := skillcmd.PrepareDojoSkills(ctx, repos, session.accountID, character.CharacterID)
	if err != nil {
		return true, err
	}
	// 原生 C1/34 (0x01fe32e1..0x01fe32fc) 仅在完成 2674 / 2678 时调用 0x012ee8c0
	// 卸下道场技能表并恢复普通技能表。其余任务（如 2676 决斗场上的风云儿 2/4）完成时，
	// 角色仍直接持有道场技能表指针 [0x566a0e8+4]；此时发送 C0/1230 会触发 0x012ed5e0
	// delete 旧技能表而不更新角色指针，造成客户端立即悬空指针闪退。
	dojoDetached := result.QuestID == 2674 || result.QuestID == 2678
	stateOnly := dojo && !dojoDetached &&
		result.NewLevel == result.PreviousLevel && result.SPDelta == 0 && result.TPDelta == 0 && !result.HasExpertJob
	var backup, body []byte
	if !stateOnly {
		repos = skillcmd.DojoRepositories(repos, session.accountID, character.CharacterID)
		record, _, err = s.syncCurrentSceneSkillPointLedger(ctx, repos, character, record)
		if err != nil {
			return true, err
		}
		if dojo && dojoDetached {
			backup, err = buildCurrentPVPDojoSkills(record)
			if err != nil {
				return true, err
			}
		}
		commands := s.loadSkillCommandProjection(ctx, repos, character.CharacterID)
		body, _, err = buildCurrentSceneSkillInfoBody(record, record.Layouts[repo.ActiveSkillTree(record)], commands)
		if err != nil {
			return true, err
		}
	}
	state := buildCurrentFinishLoadingCharacterStateBody(character, record.Points)
	if len(state) != currentFinishLoadingCharacterStateBodySize {
		return true, errCurrentFinishQuestAckShape
	}
	if err := s.sendGameUpperRawClass(session, currentDungeonCharacterStateMsgID, state, 0); err != nil {
		return true, err
	}
	if stateOnly {
		return true, nil
	}
	if dojo && dojoDetached {
		if err := s.sendGameUpperRawClass(session, currentPVPDojoSkillStateMsgID, []byte{0}, 0); err != nil {
			return true, err
		}
		if err := s.sendGameUpperRawClass(session, 1230, backup, 0); err != nil {
			return true, err
		}
	}
	s.logGameEvent(session, "道场领奖技能刷新", "char_id", session.selectedCharacterID,
		"技能来源", "已保存的道场两页", "总TP", record.Points.TotalTP, "剩余TP", record.Points.RemainingTP,
		"活动页", repo.ActiveSkillTree(record))
	return true, s.sendGameUpperRawClass(session, currentSkillInfoMsgID, body, 0)
}
