package dnfbridge

import (
	"context"
	"fmt"

	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/skillcmd"
)

// 频道决定技能数据来源；训练复制选择只决定是否作一次复制，不能永久关闭PK技能。
func (s *Service) currentChannelSkillRepositories(ctx context.Context, session *gameSession, character repo.CharacterRecord, base repo.Group) (repo.Group, error) {
	// 进城回放可能已持有 townMu。此处仅按频道判断，道场窗口由独立路径刷新。
	if session == nil || !isPVPChannel(session.channel) {
		return base, nil
	}
	if character.CharacterID != fmt.Sprint(session.selectedCharacterID) || character.AccountID != session.accountID {
		return repo.Group{}, fmt.Errorf("PK频道技能角色归属不符")
	}
	if _, err := skillcmd.PreparePVPSkills(ctx, base, character.AccountID, character.CharacterID); err != nil {
		return repo.Group{}, err
	}
	return skillcmd.PVPRepositories(base, character.AccountID, character.CharacterID), nil
}

// 任务或连招提交携带的是普通技能快照。PK/道场刷新必须同时换用该域的加点和指令。
func (s *Service) channelCommittedSkills(ctx context.Context, session *gameSession, character repo.CharacterRecord, record repo.SkillRecord) (repo.SkillRecord, skillcmd.SkillCommandsByTree, error) {
	repos, _ := s.repositoryGroup()
	dojo, err := s.currentPVPDojoSkillsActive(session)
	if err != nil {
		return repo.SkillRecord{}, nil, err
	}
	if dojo || session != nil && isPVPChannel(session.channel) {
		if character.CharacterID != fmt.Sprint(session.selectedCharacterID) || character.AccountID != session.accountID {
			return repo.SkillRecord{}, nil, fmt.Errorf("PK频道技能角色归属不符")
		}
		record, err = skillcmd.PreparePVPSkills(ctx, repos, character.AccountID, character.CharacterID)
		if err != nil {
			return repo.SkillRecord{}, nil, err
		}
		repos = skillcmd.PVPRepositories(repos, character.AccountID, character.CharacterID)
	}
	return record, s.loadSkillCommandProjection(ctx, repos, character.CharacterID), nil
}
