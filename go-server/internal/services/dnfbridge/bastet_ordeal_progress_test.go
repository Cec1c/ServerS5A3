package dnfbridge

import (
	"errors"
	"strings"
	"testing"
	"time"

	dnfdungeon "longheng.io/server/internal/modules/dnf/dungeon"
)

func bastetProgressForTest(activeFloor, completedFloors int) dnfdungeon.BastetOrdealQuestProgress {
	active := map[int64]struct{}{}
	completed := map[int64]struct{}{}
	for floor := 1; floor <= completedFloors; floor++ {
		completed[dnfdungeon.BastetOrdealTutorialQuestID(floor)] = struct{}{}
	}
	if activeFloor > 0 {
		active[dnfdungeon.BastetOrdealTutorialQuestID(activeFloor)] = struct{}{}
	}
	return dnfdungeon.NewBastetOrdealQuestProgress(active, completed)
}

func TestBastetOrdealEntryFailureReasonMapping(t *testing.T) {
	now := time.Date(2026, 12, 5, 18, 0, 0, 0, time.FixedZone("CST", 8*3600))
	policy := dnfdungeon.DefaultBastetOrdealPolicy()

	lockedErr := dnfdungeon.ValidateBastetOrdealEntry(dnfdungeon.BastetOrdealState{}, bastetProgressForTest(0, 0), dnfdungeon.BastetOrdealNormalDungeonID, now, policy)
	reason, class := currentSelectDungeonEntryFailureReason(lockedErr)
	if reason != currentSelectDungeonMissingPermissionReason || class != "entry_bastet_progression_locked" {
		t.Fatalf("locked mapping got=(%#x, %q)", reason, class)
	}
	if notice := formatBastetOrdealEntryBlockedNotice(lockedErr); !strings.Contains(notice, "试炼引导：王室陵墓 第1层") || !strings.Contains(notice, "阿尔法") {
		t.Fatalf("unexpected locked notice: %q", notice)
	}

	var doneState dnfdungeon.BastetOrdealState
	if _, err := dnfdungeon.ApplyBastetOrdealClear(&doneState, dnfdungeon.BastetOrdealNormalDungeonID, now); err != nil {
		t.Fatal(err)
	}
	limitErr := dnfdungeon.ValidateBastetOrdealEntry(doneState, bastetProgressForTest(0, 7), dnfdungeon.BastetOrdealHardDungeonID, now, policy)
	if !errors.Is(limitErr, dnfdungeon.ErrDailyEntryLimit) {
		t.Fatalf("expected ErrDailyEntryLimit, got %v", limitErr)
	}
	reason, class = currentSelectDungeonEntryFailureReason(limitErr)
	if reason != currentSelectDungeonMemberEntryLimitReason || class != "entry_daily_limit" {
		t.Fatalf("daily limit mapping got=(%#x, %q)", reason, class)
	}
	if notice := formatBastetOrdealEntryBlockedNotice(limitErr); !strings.Contains(notice, "1/1") {
		t.Fatalf("unexpected limit notice: %q", notice)
	}
}

func TestBastetOrdealNoticesFormatting(t *testing.T) {
	now := time.Date(2026, 12, 5, 18, 0, 0, 0, time.FixedZone("CST", 8*3600))
	policy := dnfdungeon.DefaultBastetOrdealPolicy()

	msg := formatBastetOrdealSelectDungeonStatusNotice(dnfdungeon.BastetOrdealState{}, bastetProgressForTest(0, 2), now, policy)
	if !strings.Contains(msg, "2/7") || !strings.Contains(msg, "试炼引导：巴斯泰托的试炼 第1层") {
		t.Fatalf("unexpected status notice: %q", msg)
	}
	msg = formatBastetOrdealSelectDungeonStatusNotice(dnfdungeon.BastetOrdealState{}, bastetProgressForTest(3, 2), now, policy)
	if !strings.Contains(msg, "当前任务对应「巴斯泰托的试炼 第1层」") {
		t.Fatalf("unexpected active status notice: %q", msg)
	}
	msg = formatBastetOrdealSelectDungeonStatusNotice(dnfdungeon.BastetOrdealState{}, bastetProgressForTest(0, 7), now, policy)
	if !strings.Contains(msg, "剩余 1/1") {
		t.Fatalf("unexpected repeat status notice: %q", msg)
	}

	unlockMsg := formatBastetOrdealClearNotice(&dnfdungeon.BastetOrdealClearResult{DungeonID: 4985, TutorialFloor: 7}, policy)
	if !strings.Contains(unlockMsg, "提交「试炼引导：巴斯泰托的试炼 第5层」") || !strings.Contains(unlockMsg, "王室陵墓") {
		t.Fatalf("unexpected unlock notice: %q", unlockMsg)
	}

	repMsg := formatBastetOrdealClearNotice(&dnfdungeon.BastetOrdealClearResult{
		DungeonID:         4986,
		Repeatable:        true,
		RepeatClearsToday: 1,
	}, policy)
	if !strings.Contains(repMsg, "1/1") {
		t.Fatalf("unexpected repeat clear notice: %q", repMsg)
	}
}
