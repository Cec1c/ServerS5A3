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
	bastetOrdealTownID = 112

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

func (s *Service) validateCurrentBastetOrdealEntry(
	ctx context.Context,
	session *gameSession,
	dungeon worldmap.Dungeon,
) error {
	if !dnfdungeon.IsBastetOrdealDungeonID(dungeon.ID) {
		return nil
	}
	state, ok, err := s.loadCurrentBastetOrdealState(ctx, session)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	return dnfdungeon.ValidateBastetOrdealEntry(state, dungeon.ID, s.gameplayNow(), currentBastetOrdealPolicy())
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

func formatBastetOrdealEntryBlockedNotice(err error) string {
	var entryErr *dnfdungeon.BastetOrdealEntryError
	if !errors.As(err, &entryErr) || entryErr == nil {
		return ""
	}
	switch entryErr.Kind {
	case dnfdungeon.BastetOrdealBlockTutorialLocked:
		nextName := dnfdungeon.BastetOrdealDungeonDisplayName(entryErr.NextTutorialDungeonID)
		return fmt.Sprintf("【巴斯泰托的试炼】请先按顺序通关引导地下城（当前进度：%d/%d），下一层：%s。",
			entryErr.HighestTutorialCleared, dnfdungeon.BastetOrdealTutorialCount, nextName)
	case dnfdungeon.BastetOrdealBlockTutorialAlreadyCleared:
		if entryErr.HighestTutorialCleared >= dnfdungeon.BastetOrdealTutorialCount {
			return "【巴斯泰托的试炼】7层引导地下城已全部通关，请进入反复地下城「王室陵墓」或「巴斯泰托的试炼」。"
		}
		nextName := dnfdungeon.BastetOrdealDungeonDisplayName(entryErr.NextTutorialDungeonID)
		return fmt.Sprintf("【巴斯泰托的试炼】该引导层已通关（当前进度：%d/%d），请挑战下一层：%s。",
			entryErr.HighestTutorialCleared, dnfdungeon.BastetOrdealTutorialCount, nextName)
	case dnfdungeon.BastetOrdealBlockTutorialDailyLimit:
		return fmt.Sprintf("【巴斯泰托的试炼】今日引导地下城通关次数已达上限（%d/%d），明日 06:00 重置。",
			entryErr.UsedToday, entryErr.DailyLimit)
	case dnfdungeon.BastetOrdealBlockRepeatLocked:
		nextName := dnfdungeon.BastetOrdealDungeonDisplayName(entryErr.NextTutorialDungeonID)
		return fmt.Sprintf("【巴斯泰托的试炼】请先通关全部 7 层引导地下城（当前进度：%d/%d，下一层：%s）后再挑战反复地下城。",
			entryErr.HighestTutorialCleared, dnfdungeon.BastetOrdealTutorialCount, nextName)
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
		if res.UnlockedRepeatable {
			return fmt.Sprintf("【巴斯泰托的试炼】已通关「%s」（引导 7/7 全部完成）！已解锁反复地下城「王室陵墓」与「巴斯泰托的试炼」！", name)
		}
		if res.HighestTutorialCleared < dnfdungeon.BastetOrdealTutorialCount {
			nextName := dnfdungeon.BastetOrdealDungeonDisplayName(dnfdungeon.BastetOrdealTutorialDungeonIDForFloor(res.HighestTutorialCleared + 1))
			return fmt.Sprintf("【巴斯泰托的试炼】已通关「%s」（引导进度 %d/%d），已解锁下一层：%s！",
				name, res.HighestTutorialCleared, dnfdungeon.BastetOrdealTutorialCount, nextName)
		}
		return fmt.Sprintf("【巴斯泰托的试炼】已通关「%s」。", name)
	}
	if policy.RepeatDailyLimit > 0 {
		return fmt.Sprintf("【巴斯泰托的试炼】已通关「%s」！今日反复地下城奖励进度：%d/%d（明日 06:00 重置）。",
			name, res.RepeatClearsToday, policy.RepeatDailyLimit)
	}
	return fmt.Sprintf("【巴斯泰托的试炼】已通关「%s」！", name)
}

func formatBastetOrdealSelectDungeonStatusNotice(state dnfdungeon.BastetOrdealState, now time.Time, policy dnfdungeon.BastetOrdealPolicy) string {
	if !policy.SequentialTutorial {
		if policy.RepeatDailyLimit > 0 {
			used := state.RepeatClearsOn(now)
			rem := max(0, policy.RepeatDailyLimit-used)
			return fmt.Sprintf("【巴斯泰托的试炼】当前为自由选图模式；今日反复地下城奖励剩余 %d/%d 次。", rem, policy.RepeatDailyLimit)
		}
		return "【巴斯泰托的试炼】当前为自由选图模式，全部 9 个地下城均可直接进入。"
	}
	if state.HighestTutorialCleared < dnfdungeon.BastetOrdealTutorialCount {
		nextName := dnfdungeon.BastetOrdealDungeonDisplayName(dnfdungeon.BastetOrdealTutorialDungeonIDForFloor(state.HighestTutorialCleared + 1))
		return fmt.Sprintf("【巴斯泰托的试炼】引导进度 %d/%d，当前可挑战：%s。",
			state.HighestTutorialCleared, dnfdungeon.BastetOrdealTutorialCount, nextName)
	}
	if policy.RepeatDailyLimit > 0 {
		used := state.RepeatClearsOn(now)
		rem := max(0, policy.RepeatDailyLimit-used)
		return fmt.Sprintf("【巴斯泰托的试炼】7层引导已全部完成！可挑战「王室陵墓」或「巴斯泰托的试炼」（今日反复奖励剩余 %d/%d 次）。",
			rem, policy.RepeatDailyLimit)
	}
	return "【巴斯泰托的试炼】7层引导已全部完成！可挑战「王室陵墓」或「巴斯泰托的试炼」。"
}

func (s *Service) sendCurrentBastetSelectDungeonStatusNotice(session *gameSession, character dnfrepo.CharacterRecord) {
	if s == nil || session == nil || character.Location.TownID != bastetOrdealTownID {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	state, ok, err := s.loadCurrentBastetOrdealState(ctx, session)
	if err != nil || !ok {
		return
	}
	msg := formatBastetOrdealSelectDungeonStatusNotice(state, s.gameplayNow(), currentBastetOrdealPolicy())
	s.sendCurrentBastetSystemNotice(session, msg)
}
