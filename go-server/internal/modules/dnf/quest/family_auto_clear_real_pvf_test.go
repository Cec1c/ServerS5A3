package quest

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

// 真档任务等级窗口：转职/一觉/二觉任务允许多大等级，用来判断「用满级胶囊冲到 90 之后
// 还能不能补做转职」。DNFBRIDGE_REAL_PVF_SMOKE=<Script.pvf>。
func TestRealPVFQuestLevelWindows(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("set DNFBRIDGE_REAL_PVF_SMOKE to the matching PVF")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatalf("open pvf: %v", err)
	}
	ctx := context.Background()
	index, err := dnfpvf.Build(ctx, archive, dnfpvf.BuildOptions{Lists: []string{DefaultList}})
	if err != nil {
		t.Fatalf("build quest index: %v", err)
	}
	catalog, err := Load(ctx, index)
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	byMarker := map[int]int{}
	blockedAt90 := map[int]int{}
	for _, definition := range catalog.ordered {
		if definition.JobChangeQuest == 0 {
			continue
		}
		byMarker[definition.JobChangeQuest]++
		if definition.LevelMax > 0 && definition.LevelMax < 90 {
			blockedAt90[definition.JobChangeQuest]++
		}
	}
	for marker := 1; marker <= 3; marker++ {
		t.Logf("job_change marker=%d quests=%d blocked_because_levelmax_below_90=%d", marker, byMarker[marker], blockedAt90[marker])
	}
	printed := map[int]int{}
	for _, definition := range catalog.ordered {
		marker := definition.JobChangeQuest
		if marker != 1 && marker != 2 && marker != 3 {
			continue
		}
		if printed[marker] >= 6 {
			continue
		}
		printed[marker]++
		t.Logf("marker=%d id=%d level=%d..%d job=%q reward=%q intdata=%v name=%q",
			marker, definition.ID, definition.LevelMin, definition.LevelMax,
			definition.Job, normalizeQuestTag(definition.RewardType), definition.RewardIntData, definition.Name)
	}
}

// 二觉为什么没被收进计划：按指定 job/grow 打印全部 JobChangeQuest 2/3 任务的
// 分支/觉醒字段与匹配结果。DNFBRIDGE_REAL_PVF_GROW=0x13 DNFBRIDGE_REAL_PVF_JOB=0
func TestRealPVFAwakeningQuestMatching(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("set DNFBRIDGE_REAL_PVF_SMOKE to the matching PVF")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatalf("open pvf: %v", err)
	}
	ctx := context.Background()
	index, err := dnfpvf.Build(ctx, archive, dnfpvf.BuildOptions{Lists: []string{DefaultList}})
	if err != nil {
		t.Fatalf("build quest index: %v", err)
	}
	catalog, err := Load(ctx, index)
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	job := 0
	grow := 0x13
	if raw := os.Getenv("DNFBRIDGE_REAL_PVF_JOB"); raw != "" {
		if v, convErr := strconv.Atoi(raw); convErr == nil {
			job = v
		}
	}
	if raw := os.Getenv("DNFBRIDGE_REAL_PVF_GROW"); raw != "" {
		if v, convErr := strconv.ParseInt(raw, 0, 64); convErr == nil {
			grow = int(v)
		}
	}
	ch := CharacterEligibility{Level: 90, Job: job, GrowType: grow}
	matched, unmatched := 0, 0
	for _, definition := range catalog.ordered {
		if definition.JobChangeQuest != 2 && definition.JobChangeQuest != 3 {
			continue
		}
		ok := definitionMatchesCharacter(definition, ch)
		if ok {
			matched++
		} else {
			unmatched++
		}
		if int(definition.GrowType) != grow&0x0f {
			continue
		}
		if !ok || definition.JobChangeQuest == 3 {
			t.Logf("marker=%d id=%d job=%q hasGrow=%v growType=%d level=%d..%d reward=%q int=%v match=%v name=%q",
				definition.JobChangeQuest, definition.ID, definition.Job, definition.HasGrowType,
				definition.GrowType, definition.LevelMin, definition.LevelMax,
				normalizeQuestTag(definition.RewardType), definition.RewardIntData, ok, definition.Name)
		}
	}
	t.Logf("job=%d grow=%#x matched=%d unmatched=%d", job, grow, matched, unmatched)
}

// 「主线 / 深渊派对 / 左右槽与耳环」三族自动完成，并统计没有归档的主线任务
// 各自被哪一条门槛挡住。用来核对「主线任务是否真的全部完成」。
//
//	DNFBRIDGE_REAL_PVF_SMOKE=<Script.pvf> go test ./internal/modules/dnf/quest/ -run TestRealPVFQuestFamilyCoverage -v
func TestRealPVFQuestFamilyCoverage(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("set DNFBRIDGE_REAL_PVF_SMOKE to the matching PVF")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatalf("open pvf: %v", err)
	}
	ctx := context.Background()
	index, err := dnfpvf.Build(ctx, archive, dnfpvf.BuildOptions{Lists: []string{DefaultList}})
	if err != nil {
		t.Fatalf("build quest index: %v", err)
	}
	catalog, err := Load(ctx, index)
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	character := &dnfrepo.CharacterRecord{
		CharacterID: "77", AccountID: "acc", Job: "0", Level: 90,
		Stats: map[string]int64{"grow_type": 0, "delete_flag": 0},
	}
	// DNFBRIDGE_REAL_PVF_GROW 可指定打包成长段（低四位分支、高四位觉醒），用于核对
	// 「带分支的角色」能收进本职业的转职/觉醒任务。
	if raw := os.Getenv("DNFBRIDGE_REAL_PVF_GROW"); raw != "" {
		if value, convErr := strconv.ParseInt(raw, 0, 64); convErr == nil {
			character.Stats["grow_type"] = value
		}
	}
	if raw := os.Getenv("DNFBRIDGE_REAL_PVF_JOB"); raw != "" {
		character.Job = raw
	}
	now := time.Unix(1700000000, 0).UTC()
	result, err := catalog.PlanQuestFamilyAutoClear(dnfrepo.QuestRecord{CharacterID: "77"}, character,
		QuestFamilyAutoClearRequest{CutoffLevel: 89, Families: GoldenGrowthQuestFamilies(), CompleteAll: true,
			IncludeProfessionQuests: int(character.Stats["grow_type"])&0x0f != 0, Now: now})
	if err != nil {
		t.Fatalf("plan families: %v", err)
	}
	// 实验：把主线扫描迭代到不动点，看「前置挡住」是不是因为只扫了一遍。
	record := dnfrepo.QuestRecord{CharacterID: "77"}
	total := 0
	for pass := 0; pass < 64; pass++ {
		plan, err := catalog.PlanLevelUpTicketQuestClear(record, CharacterEligibility{Level: 89, Job: 0, GrowType: 0}, now)
		if err != nil {
			t.Fatalf("sweep pass %d: %v", pass, err)
		}
		if len(plan.ChangedQuestIDs) == 0 {
			t.Logf("fixpoint after %d passes, cleared so far=%d", pass, total)
			break
		}
		total += len(plan.ChangedQuestIDs)
		t.Logf("pass %d cleared=%d (cumulative=%d)", pass, len(plan.ChangedQuestIDs), total)
		record = plan.Record
	}
	t.Logf("iterated main-story sweep cleared=%d", total)

	// 按奖励类型 / 转职标记给主线候选做一次分布统计，判断「全部完成」能覆盖多少、
	// 以及哪些任务带真实成长效果（不能只标完成）。
	rewardCounts := map[string]int{}
	markerCounts := map[int]int{}
	for _, definition := range catalog.ordered {
		grade := normalizeQuestTag(definition.Grade)
		if grade != "epic" && grade != "normal" && grade != "" {
			continue
		}
		if definition.LevelMin > 89 {
			continue
		}
		rewardCounts[normalizeQuestTag(definition.RewardType)]++
		markerCounts[definition.JobChangeQuest]++
	}
	for reward, count := range rewardCounts {
		t.Logf("main-story reward=%-20q count=%d", reward, count)
	}
	for marker, count := range markerCounts {
		t.Logf("main-story job_change_marker=%d count=%d", marker, count)
	}
	t.Logf("awakeningStages=%v", result.AwakeningStages)
	for _, probe := range []int64{2635, 2636, 2711, 649, 650, 4937, 5301} {
		if familyClearedQuestID(result.ChangedQuestIDs, probe) {
			t.Logf("cleared quest %d", probe)
		} else {
			t.Logf("NOT cleared quest %d", probe)
		}
	}
	t.Logf("total quests=%d auto-cleared=%d abyss=%d slot=%d slotsExpanded=%v bits=%#x",
		len(catalog.ordered), len(result.ChangedQuestIDs), len(result.AbyssQuestIDs),
		len(result.SlotQuestIDs), result.SlotsExpanded, result.SlotExpansionBits)

	// 统计「应该算主线但没归档」的任务，以及各自被哪条门槛挡住。
	reasons := map[string]int{}
	samples := map[string][]int64{}
	completed := map[int64]struct{}{}
	for _, id := range result.ChangedQuestIDs {
		completed[id] = struct{}{}
	}
	epicUnderCutoff := 0
	for _, definition := range catalog.ordered {
		grade := normalizeQuestTag(definition.Grade)
		if grade != "epic" && grade != "normal" && grade != "" {
			continue
		}
		if definition.LevelMin > 89 {
			continue
		}
		epicUnderCutoff++
		if _, ok := completed[definition.ID]; ok {
			continue
		}
		reason := familyCoverageBlockReason(catalog, definition, result.Record, CharacterEligibility{Level: 90, Job: 0, GrowType: int(character.Stats["grow_type"])})
		reasons[reason]++
		if len(samples[reason]) < 8 {
			samples[reason] = append(samples[reason], definition.ID)
		}
	}
	t.Logf("main-story candidates=%d cleared=%d", epicUnderCutoff, len(completed))
	for reason, count := range reasons {
		t.Logf("blocked %-28s count=%d samples=%v", reason, count, samples[reason])
	}
}

func familyCoverageBlockReason(catalog *Catalog, definition Definition, record dnfrepo.QuestRecord, ch CharacterEligibility) string {
	if definition.JobChangeQuest != 0 {
		return "job_change_quest"
	}
	if normalizeQuestTag(definition.Type) == "question" {
		return "question_type"
	}
	if definition.IsEvent {
		return "event"
	}
	if definition.HasCreatureRequirement {
		return "creature_requirement"
	}
	if definition.HasExpertRequirement {
		return "expert_requirement"
	}
	if definition.DisableQuestClear {
		return "disable_quest_clear"
	}
	if !definitionMatchesCharacter(definition, ch) {
		return "character_mismatch"
	}
	if definition.ExposedByNPC == 0 {
		return "not_exposed_by_npc"
	}
	if !levelUpTicketQuestRewardOrdinary(definition) {
		return "special_reward"
	}
	completed, active, _ := catalog.storySweepEvidence(record)
	if !catalog.storySweepDependencies(definition, record, completed, active) {
		return "prerequisite_blocked"
	}
	return "ordinary_not_selected"
}
