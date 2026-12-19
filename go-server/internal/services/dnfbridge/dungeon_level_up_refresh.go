package dnfbridge

import (
	"context"
	"errors"
	"os"
	"strings"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// DNFBRIDGE_DUNGEON_LEVEL_UP_REFRESH 控制打怪升级后是否补发场景角色刷新。
// 官方在等级变化时按“角色资料→本体→绝对经验(op37)→已提交技能(op19)”发布，
// 而经验胶囊/升级券路径（sendCurrentLevelUpTicketActorRefresh）已经实现了同一套
// 且经过实机验证；这里让地下城击杀经验复用该流程，避免客户端在新等级重建技能
// 状态后把施放型 buff 清掉。默认关闭，出问题时可在 server.env 一键关掉。
const dungeonLevelUpRefreshEnv = "DNFBRIDGE_DUNGEON_LEVEL_UP_REFRESH"

func dungeonLevelUpRefreshEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(dungeonLevelUpRefreshEnv))) {
	case "on", "1", "true", "yes":
		return true
	default:
		return false
	}
}

// sendCurrentDungeonLevelUpActorRefreshBeforeState 在 op37 之前刷新角色资料与本体，
// 与升级券/经验胶囊的顺序保持一致；完整 mode1 之后沿用既有同实例恢复
// （宠物、称号附魔由 mode1 重建，换装 buff 走 1368/1369 重放）。
func (s *Service) sendCurrentDungeonLevelUpActorRefreshBeforeState(session *gameSession, character dnfrepo.CharacterRecord, source string) error {
	if character.CharacterID == "" {
		return errors.New("等级变化刷新缺少角色")
	}
	identity, bound := s.boundGameSessionCharacterSnapshot(session)
	if !bound || identity.generation == 0 {
		return errors.New("等级变化刷新时角色绑定已失效")
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	owner := currentSelectedActorAppearanceOwnerContext(session)
	mode0, err := s.buildCurrentSceneObjectListBodyForSessionInContextStrict(ctx, session, identity.character,
		character.Name, character, true, owner)
	if err != nil {
		return err
	}
	var legacy dnfrepo.LegacyUserInfoRepository
	if repositories, ok := s.repositoryGroup(); ok {
		legacy = repositories.LegacyUserInfo
	}
	mode1 := s.buildCurrentSelectedUserInfoMode1BodyInContext(ctx, session, legacy, character, true, identity.character, owner)
	if len(mode1) <= currentMode1ObjectTailOffset {
		return errors.New("等级变化刷新本体属性正文缺失")
	}
	if !s.boundGameSessionCharacterCurrent(identity) {
		return errors.New("等级变化刷新构建期间角色绑定已变化")
	}
	for _, body := range [][]byte{mode0, mode1} {
		if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketSetUDPIPPort), body, 0); err != nil {
			return err
		}
	}
	return s.sendBuffSwapReapply(session, "dungeon_level_up_after_mode1:"+source)
}

// sendCurrentDungeonLevelUpSkillRefreshAfterState 在 op37 之后补一份已提交技能信息，
// 对应官方“37→19”的顺序。技能信息读当前场景角色，不重新选角或转场。
func (s *Service) sendCurrentDungeonLevelUpSkillRefreshAfterState(session *gameSession, source string) error {
	return s.sendSelectedActorCurrentSceneSkillInfoOnly(session, "dungeon_level_up_after_state:"+source)
}

// currentDungeonLevelUpRefresh 只在本服开关打开且本次提交跨过等级时执行；两步分开
// 是为了夹住 op37，单步失败只记录日志，不阻断经验已提交的结果。
func (s *Service) currentDungeonLevelUpRefreshBeforeState(session *gameSession, character dnfrepo.CharacterRecord, gained bool, source string) {
	if !gained || !dungeonLevelUpRefreshEnabled() {
		return
	}
	if err := s.sendCurrentDungeonLevelUpActorRefreshBeforeState(session, character, source); err != nil {
		s.logGameEvent(session, "dungeon-level-up-refresh-failed", "stage", "before_state", "source", source, "error", err.Error())
		return
	}
	s.logGameEvent(session, "dungeon-level-up-refresh-sent", "stage", "before_state", "source", source,
		"character_id", character.CharacterID, "level", character.Level)
}

func (s *Service) currentDungeonLevelUpRefreshAfterState(session *gameSession, gained bool, source string) {
	if !gained || !dungeonLevelUpRefreshEnabled() {
		return
	}
	if err := s.sendCurrentDungeonLevelUpSkillRefreshAfterState(session, source); err != nil {
		s.logGameEvent(session, "dungeon-level-up-refresh-failed", "stage", "after_state", "source", source, "error", err.Error())
		return
	}
	s.logGameEvent(session, "dungeon-level-up-refresh-sent", "stage", "after_state", "source", source)
}
