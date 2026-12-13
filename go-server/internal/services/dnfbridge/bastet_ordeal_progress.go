package dnfbridge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
	dnfdungeon "longheng.io/server/internal/modules/dnf/dungeon"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

const (
	envBastetOrdealUnlockAll          = "DNFBRIDGE_BASTET_UNLOCK_ALL"
	envBastetOrdealTutorialDailyLimit = "DNFBRIDGE_BASTET_TUTORIAL_DAILY_LIMIT"
	envBastetOrdealRepeatDailyLimit   = "DNFBRIDGE_BASTET_REPEAT_DAILY_LIMIT"
)

// currentBastetOrdealPolicy resolves runtime progression & daily clear policy
// with optional environment overrides for admin/testing flexibility.
func currentBastetOrdealPolicy() dnfdungeon.BastetOrdealPolicy {
	policy := dnfdungeon.DefaultBastetOrdealPolicy()
	if raw := strings.TrimSpace(os.Getenv(envBastetOrdealUnlockAll)); raw != "" {
		if raw == "1" || strings.EqualFold(raw, "true") || strings.EqualFold(raw, "yes") {
			policy.SequentialTutorial = false
		}
	}
	if raw := strings.TrimSpace(os.Getenv(envBastetOrdealTutorialDailyLimit)); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			policy.TutorialDailyLimit = v
		}
	}
	if raw := strings.TrimSpace(os.Getenv(envBastetOrdealRepeatDailyLimit)); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			policy.RepeatDailyLimit = v
		}
	}
	return policy
}

func (s *Service) loadCurrentBastetOrdealState(ctx context.Context, session *gameSession) (dnfdungeon.BastetOrdealState, bool, error) {
	if s == nil || session == nil {
		return dnfdungeon.BastetOrdealState{}, false, nil
	}
	g, ok := s.repositoryGroup()
	if !ok || g.Account == nil {
		return dnfdungeon.BastetOrdealState{}, false, nil
	}
	accountID := strings.TrimSpace(s.accountIDForSession(session))
	if accountID == "" {
		return dnfdungeon.BastetOrdealState{}, false, nil
	}
	account, found, err := loadReadOnlyOwnedAccountMetadata(ctx, g.Account, accountID, dnfdungeon.BastetOrdealAccountMetadataKey)
	if err != nil {
		return dnfdungeon.BastetOrdealState{}, false, err
	}
	if !found {
		return dnfdungeon.BastetOrdealState{}, false, nil
	}
	state, err := dnfdungeon.LoadBastetOrdealState(account)
	if err != nil {
		return dnfdungeon.BastetOrdealState{}, false, err
	}
	return state, true, nil
}

func (s *Service) loadCurrentBastetOrdealQuestProgress(ctx context.Context, session *gameSession) (dnfdungeon.BastetOrdealQuestProgress, error) {
	record, _, err := s.dungeonQuestRecord(ctx, session.selectedCharacterID)
	if err != nil {
		return dnfdungeon.BastetOrdealQuestProgress{}, err
	}
	active, completed := dungeonQuestStateSets(record)
	progress := dnfdungeon.NewBastetOrdealQuestProgress(active, completed)
	for floor := 1; floor <= dnfdungeon.BastetOrdealTutorialCount; floor++ {
		progress.ObjectiveMet[floor] = progress.Active[floor] && !progress.Completed[floor] &&
			bastetOrdealClearMapObjectiveMet(record, dnfdungeon.BastetOrdealTutorialQuestID(floor))
	}
	return progress, nil
}

// bastetOrdealClearMapObjectiveMet reports an active clear-map quest whose
// trigger PlanClearMapCompletion has already driven to zero.
func bastetOrdealClearMapObjectiveMet(record dnfrepo.QuestRecord, questID int64) bool {
	for _, states := range []map[int64]dnfrepo.QuestState{record.States, record.Progress} {
		state, ok := states[questID]
		if !ok {
			continue
		}
		switch normalizeDungeonQuestStatus(state.Status) {
		case "active", "accepted", "inprogress", "progress":
			return state.ProgressValue == 0
		}
	}
	return false
}

func (s *Service) validateCurrentBastetOrdealEntry(
	ctx context.Context,
	session *gameSession,
	dungeon worldmap.Dungeon,
) error {
	if !dnfdungeon.IsBastetOrdealDungeonID(dungeon.ID) {
		return nil
	}
	if !s.currentBastetOrdealResourcesAvailable() {
		if strings.HasPrefix(strings.ToLower(dungeon.Path), "dungeon/gcontents/180918_bastetordeal/") {
			return dnfdungeon.ErrBastetOrdealEntryLocked
		}
		return nil
	}
	if !s.currentBastetOrdealActivityAvailable() {
		return dnfdungeon.ErrBastetOrdealEntryLocked
	}
	state, found, err := s.loadCurrentBastetOrdealState(ctx, session)
	if err != nil {
		return err
	}
	if !found {
		return dnfdungeon.ErrBastetOrdealEntryLocked
	}
	progress, err := s.loadCurrentBastetOrdealQuestProgress(ctx, session)
	if err != nil {
		return err
	}
	return dnfdungeon.ValidateBastetOrdealEntry(state, progress, dungeon.ID, s.gameplayNow(), currentBastetOrdealPolicy())
}

// currentBastetOrdealRetryRefusal applies the Bastet entry gate to a result
// page retry before the completed run is retired.
func (s *Service) currentBastetOrdealRetryRefusal(session *gameSession, dungeonID int64) error {
	if !dnfdungeon.IsBastetOrdealDungeonID(dungeonID) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	return s.validateCurrentBastetOrdealEntry(ctx, session, worldmap.Dungeon{ID: dungeonID})
}

func (s *Service) sendCurrentBastetSystemNotice(session *gameSession, text string) {
	if s == nil || session == nil || strings.TrimSpace(text) == "" {
		return
	}
	encoded, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(text))
	if err != nil {
		s.logGameEvent(session, "game-bastet-notice-encode-failed", "error", err)
		return
	}
	if err := s.sendGameUpperRawClass(session, currentAreaChatNotifyOpcode, buildBroadcastSystemNoticeBody(encoded), 0); err != nil {
		s.logGameEvent(session, "game-bastet-notice-send-failed", "error", err)
	}
}

func bastetOrdealTutorialQuestName(floor int) string {
	return "试炼引导：" + dnfdungeon.BastetOrdealDungeonDisplayName(dnfdungeon.BastetOrdealTutorialDungeonIDForFloor(floor))
}

func formatBastetOrdealNextStep(completedFloors int, nextQuestActive bool) string {
	if completedFloors >= dnfdungeon.BastetOrdealTutorialCount {
		return "7个试炼引导任务已全部完成，可挑战「王室陵墓」或「巴斯泰托的试炼」。"
	}
	next := completedFloors + 1
	nextName := dnfdungeon.BastetOrdealDungeonDisplayName(dnfdungeon.BastetOrdealTutorialDungeonIDForFloor(next))
	if nextQuestActive {
		return fmt.Sprintf("引导进度 %d/%d，当前任务对应「%s」。", completedFloors, dnfdungeon.BastetOrdealTutorialCount, nextName)
	}
	return fmt.Sprintf("引导进度 %d/%d，请找阿尔法接受任务「%s」，接受后选图界面会出现「%s」。",
		completedFloors, dnfdungeon.BastetOrdealTutorialCount, bastetOrdealTutorialQuestName(next), nextName)
}

func formatBastetOrdealEntryBlockedNotice(err error) string {
	var entryErr *dnfdungeon.BastetOrdealEntryError
	if !errors.As(err, &entryErr) || entryErr == nil {
		return ""
	}
	switch entryErr.Kind {
	case dnfdungeon.BastetOrdealBlockTutorialLocked:
		return "【巴斯泰托的试炼】该层尚未开放。" + formatBastetOrdealNextStep(entryErr.HighestTutorialCleared, entryErr.NextQuestActive)
	case dnfdungeon.BastetOrdealBlockTutorialPendingTurnIn:
		return fmt.Sprintf("【巴斯泰托的试炼】「%s」已通关，引导关不能重复挑战。请在任务窗口提交「%s」，再找阿尔法接取下一层任务。",
			dnfdungeon.BastetOrdealDungeonDisplayName(entryErr.DungeonID), bastetOrdealTutorialQuestName(entryErr.Floor))
	case dnfdungeon.BastetOrdealBlockTutorialAlreadyCleared:
		return "【巴斯泰托的试炼】该层任务已完成。" + formatBastetOrdealNextStep(entryErr.HighestTutorialCleared, entryErr.NextQuestActive)
	case dnfdungeon.BastetOrdealBlockTutorialDailyLimit:
		return fmt.Sprintf("【巴斯泰托的试炼】今日引导地下城通关次数已达上限（%d/%d），明日 06:00 重置。",
			entryErr.UsedToday, entryErr.DailyLimit)
	case dnfdungeon.BastetOrdealBlockRepeatLocked:
		return "【巴斯泰托的试炼】完成全部7个试炼引导任务后才能挑战反复地下城。" + formatBastetOrdealNextStep(entryErr.HighestTutorialCleared, entryErr.NextQuestActive)
	case dnfdungeon.BastetOrdealBlockRepeatDailyLimit:
		return fmt.Sprintf("【巴斯泰托的试炼】今日反复地下城奖励次数已用完（%d/%d），明日 06:00 重置。",
			entryErr.UsedToday, entryErr.DailyLimit)
	default:
		return ""
	}
}

func formatBastetOrdealClearNotice(res *dnfdungeon.BastetOrdealClearResult, policy dnfdungeon.BastetOrdealPolicy) string {
	if res == nil {
		return ""
	}
	name := dnfdungeon.BastetOrdealDungeonDisplayName(res.DungeonID)
	if res.TutorialFloor > 0 {
		if res.TutorialFloor >= dnfdungeon.BastetOrdealTutorialCount {
			return fmt.Sprintf("【巴斯泰托的试炼】已通关「%s」！请在任务窗口提交「%s」，提交后解锁反复地下城「王室陵墓」与「巴斯泰托的试炼」。",
				name, bastetOrdealTutorialQuestName(res.TutorialFloor))
		}
		return fmt.Sprintf("【巴斯泰托的试炼】已通关「%s」！请在任务窗口提交「%s」，然后找阿尔法接受下一层任务。",
			name, bastetOrdealTutorialQuestName(res.TutorialFloor))
	}
	if policy.RepeatDailyLimit > 0 {
		return fmt.Sprintf("【巴斯泰托的试炼】已通关「%s」！今日反复地下城奖励进度：%d/%d（明日 06:00 重置）。",
			name, res.RepeatClearsToday, policy.RepeatDailyLimit)
	}
	return fmt.Sprintf("【巴斯泰托的试炼】已通关「%s」！", name)
}

func formatBastetOrdealSelectDungeonStatusNotice(state dnfdungeon.BastetOrdealState, progress dnfdungeon.BastetOrdealQuestProgress, now time.Time, policy dnfdungeon.BastetOrdealPolicy) string {
	repeatRemaining := ""
	if policy.RepeatDailyLimit > 0 {
		rem := max(0, policy.RepeatDailyLimit-state.RepeatClearsOn(now))
		repeatRemaining = fmt.Sprintf("（今日反复奖励剩余 %d/%d 次）", rem, policy.RepeatDailyLimit)
	}
	if !policy.SequentialTutorial {
		return "【巴斯泰托的试炼】服务端未限制进度，选图界面仍按任务显示地下城" + repeatRemaining + "。"
	}
	completed := progress.CompletedFloors()
	if progress.RepeatUnlocked() {
		return "【巴斯泰托的试炼】7个试炼引导任务已全部完成，可挑战「王室陵墓」或「巴斯泰托的试炼」" + repeatRemaining + "。"
	}
	next := completed + 1
	return "【巴斯泰托的试炼】" + formatBastetOrdealNextStep(completed, progress.Active[next])
}

func (s *Service) sendCurrentBastetSelectDungeonStatusNotice(session *gameSession, character dnfrepo.CharacterRecord) {
	if session == nil || character.Location.TownID != currentBastetOrdealTownID || !s.currentBastetOrdealActivityAvailable() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	state, _, err := s.loadCurrentBastetOrdealState(ctx, session)
	if err != nil {
		return
	}
	progress, err := s.loadCurrentBastetOrdealQuestProgress(ctx, session)
	if err != nil {
		return
	}
	msg := formatBastetOrdealSelectDungeonStatusNotice(state, progress, s.gameplayNow(), currentBastetOrdealPolicy())
	s.sendCurrentBastetSystemNotice(session, msg)
}
