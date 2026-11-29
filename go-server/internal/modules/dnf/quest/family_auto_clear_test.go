package quest

import (
	"context"
	"testing"
	"time"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func familyAutoClearCatalog(t *testing.T, list string, files map[string]string) *Catalog {
	t.Helper()
	source := catalogTestSource{DefaultList: list}
	for path, text := range files {
		source[path] = text
	}
	index, err := dnfpvf.Build(context.Background(), source, dnfpvf.BuildOptions{Lists: []string{DefaultList}})
	if err != nil {
		t.Fatalf("build synthetic quest PVF: %v", err)
	}
	catalog, err := Load(context.Background(), index)
	if err != nil {
		t.Fatalf("load synthetic quest catalog: %v", err)
	}
	return catalog
}

func familyAutoClearCharacter() *dnfrepo.CharacterRecord {
	return &dnfrepo.CharacterRecord{
		CharacterID: "77", AccountID: "acc", Job: "0", Level: 90,
		Stats: map[string]int64{"grow_type": 0, "delete_flag": 0},
	}
}

func familyAutoClearRequest(now time.Time, families QuestFamilies) QuestFamilyAutoClearRequest {
	return QuestFamilyAutoClearRequest{CutoffLevel: 89, Families: families, Now: now}
}

func familyClearedQuestID(ids []int64, want int64) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

// 耳环链：2635「穿戴耳环 (1/2)」没有 [reward type]，只有 2636 有 [slot expansion] 2。
// 只看奖励类型会让整条链一条都完不成，所以选任务必须带 [pre required quest] 闭包。
func TestPlanQuestFamilyAutoClearOpensEarringChain(t *testing.T) {
	catalog := familyAutoClearCatalog(t,
		"2635 `e1.qst`\n2636 `e2.qst`\n",
		map[string]string{
			"n_quest/e1.qst": questCatalogTestDefinition("[side]", 90, 90, "[all]", "[type]\n`[hunt monster]`\n"),
			"n_quest/e2.qst": questCatalogTestDefinition("[side]", 90, 90, "[all]",
				"[type]\n`[seeking]`\n[pre required quest]\n2635\n[reward type]\n`[slot expansion]`\n[reward int data]\n2\n"),
		})
	character := familyAutoClearCharacter()
	now := time.Unix(1700000000, 0).UTC()
	result, err := catalog.PlanQuestFamilyAutoClear(dnfrepo.QuestRecord{CharacterID: "77"}, character,
		familyAutoClearRequest(now, QuestFamilies{SlotExpansion: true}))
	if err != nil {
		t.Fatalf("plan earring chain: %v", err)
	}
	if !familyClearedQuestID(result.ChangedQuestIDs, 2635) || !familyClearedQuestID(result.ChangedQuestIDs, 2636) {
		t.Fatalf("earring chain not fully archived: %v", result.ChangedQuestIDs)
	}
	if !result.SlotsExpanded || result.SlotExpansionBits != ExEquipSlotEarring {
		t.Fatalf("earring bit = %#x expanded=%v", result.SlotExpansionBits, result.SlotsExpanded)
	}
	if character.Stats["ex_equip_slot_stat"] != int64(ExEquipSlotEarring) {
		t.Fatalf("ex_equip_slot_stat = %d", character.Stats["ex_equip_slot_stat"])
	}
	for _, id := range []int64{2635, 2636} {
		state := result.Record.States[id]
		if !isCompletedQuestStatus(state.Status) {
			t.Fatalf("quest %d status = %q", id, state.Status)
		}
		if state.Extra["auto_complete_reason"] != "quest_family_auto_clear" {
			t.Fatalf("quest %d reason = %q", id, state.Extra["auto_complete_reason"])
		}
	}
	// 再跑一次必须是零改动（幂等），且不会重复置位。
	again, err := catalog.PlanQuestFamilyAutoClear(result.Record, character, familyAutoClearRequest(now, QuestFamilies{SlotExpansion: true}))
	if err != nil {
		t.Fatalf("replan earring chain: %v", err)
	}
	if len(again.ChangedQuestIDs) != 0 || again.SlotsExpanded {
		t.Fatalf("second run not idempotent: ids=%v expanded=%v", again.ChangedQuestIDs, again.SlotsExpanded)
	}
}

// 左右槽同时开：0=辅助装备、1=魔法石，位要 OR 在一起。
func TestPlanQuestFamilyAutoClearOpensSupportAndMagicStone(t *testing.T) {
	catalog := familyAutoClearCatalog(t,
		"649 `support.qst`\n650 `magic.qst`\n",
		map[string]string{
			"n_quest/support.qst": questCatalogTestDefinition("[side]", 60, 90, "[all]",
				"[type]\n`[seeking]`\n[reward type]\n`[slot expansion]`\n[reward int data]\n0\n"),
			"n_quest/magic.qst": questCatalogTestDefinition("[side]", 65, 90, "[all]",
				"[type]\n`[seeking]`\n[reward type]\n`[slot expansion]`\n[reward int data]\n1\n"),
		})
	character := familyAutoClearCharacter()
	result, err := catalog.PlanQuestFamilyAutoClear(dnfrepo.QuestRecord{CharacterID: "77"}, character,
		familyAutoClearRequest(time.Unix(1700000000, 0).UTC(), QuestFamilies{SlotExpansion: true}))
	if err != nil {
		t.Fatalf("plan slot chain: %v", err)
	}
	want := byte(ExEquipSlotSupport | ExEquipSlotMagicStone)
	if result.SlotExpansionBits != want || character.Stats["ex_equip_slot_stat"] != int64(want) {
		t.Fatalf("bits = %#x stat = %d want %#x", result.SlotExpansionBits, character.Stats["ex_equip_slot_stat"], want)
	}
	// 已有位不能被清掉：先给一个耳环位，OR 后三者都在。
	character2 := familyAutoClearCharacter()
	character2.Stats["ex_equip_slot_stat"] = int64(ExEquipSlotEarring)
	if _, err := catalog.PlanQuestFamilyAutoClear(dnfrepo.QuestRecord{CharacterID: "77"}, character2,
		familyAutoClearRequest(time.Unix(1700000000, 0).UTC(), QuestFamilies{SlotExpansion: true})); err != nil {
		t.Fatalf("plan with existing bit: %v", err)
	}
	if character2.Stats["ex_equip_slot_stat"] != int64(ExEquipSlotAll) {
		t.Fatalf("existing bit lost: %d", character2.Stats["ex_equip_slot_stat"])
	}
}

// 深渊派对：只归档 [hell challenge] 任务，不发任何道具/金币/计数。
func TestPlanQuestFamilyAutoClearArchivesAbyssParty(t *testing.T) {
	catalog := familyAutoClearCatalog(t,
		"9001 `hell1.qst`\n9002 `hell2.qst`\n",
		map[string]string{
			"n_quest/hell1.qst": questCatalogTestDefinition("[achievement]", 60, 90, "[all]",
				"[type]\n`[hunt enemy]`\n[reward type]\n`[hell challenge]`\n[reward int data]\n1\n"),
			"n_quest/hell2.qst": questCatalogTestDefinition("[achievement]", 60, 90, "[all]",
				"[type]\n`[hunt enemy]`\n[pre required quest]\n9001\n[reward type]\n`[hell challenge]`\n[reward int data]\n2\n"),
		})
	character := familyAutoClearCharacter()
	result, err := catalog.PlanQuestFamilyAutoClear(dnfrepo.QuestRecord{CharacterID: "77"}, character,
		familyAutoClearRequest(time.Unix(1700000000, 0).UTC(), QuestFamilies{AbyssParty: true}))
	if err != nil {
		t.Fatalf("plan abyss party: %v", err)
	}
	if len(result.AbyssQuestIDs) != 2 || !familyClearedQuestID(result.AbyssQuestIDs, 9001) || !familyClearedQuestID(result.AbyssQuestIDs, 9002) {
		t.Fatalf("abyss quests = %v", result.AbyssQuestIDs)
	}
	if result.SlotsExpanded || result.SlotQuestIDs != nil {
		t.Fatalf("abyss family touched slots: %+v", result)
	}
	// 深渊派对没有运行时：不应写任何槽位/背包/货币状态。
	if _, exists := character.Stats["ex_equip_slot_stat"]; exists {
		t.Fatalf("abyss family wrote slot stat")
	}
}

// 门槛：转职任务、Question 类、事件任务一律不归档。
func TestPlanQuestFamilyAutoClearRespectsQuestGates(t *testing.T) {
	catalog := familyAutoClearCatalog(t,
		"9101 `job.qst`\n9102 `question.qst`\n9103 `event.qst`\n9104 `ok.qst`\n",
		map[string]string{
			"n_quest/job.qst": questCatalogTestDefinition("[side]", 1, 90, "[all]",
				"[job change quest]\n1\n[reward type]\n`[slot expansion]`\n[reward int data]\n0\n"),
			"n_quest/question.qst": questCatalogTestDefinition("[side]", 1, 90, "[all]",
				"[type]\n`[question]`\n[reward type]\n`[hell challenge]`\n[reward int data]\n1\n"),
			"n_quest/event.qst": questCatalogTestDefinition("[side]", 1, 90, "[all]",
				"[event]\n1\n[reward type]\n`[hell challenge]`\n[reward int data]\n1\n"),
			"n_quest/ok.qst": questCatalogTestDefinition("[side]", 1, 90, "[all]",
				"[type]\n`[seeking]`\n[reward type]\n`[hell challenge]`\n[reward int data]\n1\n"),
		})
	result, err := catalog.PlanQuestFamilyAutoClear(dnfrepo.QuestRecord{CharacterID: "77"}, familyAutoClearCharacter(),
		familyAutoClearRequest(time.Unix(1700000000, 0).UTC(), QuestFamilies{AbyssParty: true, SlotExpansion: true}))
	if err != nil {
		t.Fatalf("plan gated quests: %v", err)
	}
	for _, id := range []int64{9101, 9102, 9103} {
		if familyClearedQuestID(result.ChangedQuestIDs, id) {
			t.Fatalf("gated quest %d was archived", id)
		}
	}
	if !familyClearedQuestID(result.ChangedQuestIDs, 9104) {
		t.Fatalf("ordinary quest was not archived: %v", result.ChangedQuestIDs)
	}
}

// 全量归档（CompleteAll）：不再要求前置已完成，转职/觉醒任务也归档，并交出觉醒段；
// 专家职业线（marker 20）仍然不动。
func TestPlanQuestFamilyAutoClearCompleteAll(t *testing.T) {
	catalog := familyAutoClearCatalog(t,
		"6001 `a.qst`\n6002 `b.qst`\n6003 `c.qst`\n6004 `awk.qst`\n6005 `expert.qst`\n",
		map[string]string{
			"n_quest/a.qst": questCatalogTestDefinition("[epic]", 5, 90, "[all]", "[type]\n`[seeking]`\n"),
			"n_quest/b.qst": questCatalogTestDefinition("[epic]", 10, 90, "[all]",
				"[type]\n`[seeking]`\n[pre required quest]\n6001\n"),
			// 前置指向一个永远完不成的任务：保守路径会挡住，全量归档不该挡。
			"n_quest/c.qst": questCatalogTestDefinition("[epic]", 20, 90, "[all]",
				"[type]\n`[seeking]`\n[pre required quest]\n5999\n"),
			"n_quest/awk.qst": questCatalogTestDefinition("[epic]", 50, 90, "[all]",
				"[type]\n`[seeking]`\n[job change quest]\n2\n[reward type]\n`[awakening type]`\n[reward int data]\n1\n"),
			"n_quest/expert.qst": questCatalogTestDefinition("[epic]", 60, 90, "[all]",
				"[type]\n`[seeking]`\n[job change quest]\n20\n[reward type]\n`[item]`\n"),
		})
	now := time.Unix(1700000000, 0).UTC()
	result, err := catalog.PlanQuestFamilyAutoClear(dnfrepo.QuestRecord{CharacterID: "77"}, familyAutoClearCharacter(),
		QuestFamilyAutoClearRequest{CutoffLevel: 89, Families: QuestFamilies{MainStory: true}, CompleteAll: true, IncludeProfessionQuests: true, Now: now})
	if err != nil {
		t.Fatalf("plan complete-all: %v", err)
	}
	for _, id := range []int64{6001, 6002, 6003, 6004} {
		if !familyClearedQuestID(result.ChangedQuestIDs, id) {
			t.Fatalf("quest %d not archived under complete-all: %v", id, result.ChangedQuestIDs)
		}
	}
	if familyClearedQuestID(result.ChangedQuestIDs, 6005) {
		t.Fatalf("expert job quest must stay untouched")
	}
	if len(result.AwakeningStages) != 1 || result.AwakeningStages[0] != 1 {
		t.Fatalf("awakening stages = %v", result.AwakeningStages)
	}
	// 保守路径仍然要求前置：同一份目录下 6003 不能完成。
	conservative, err := catalog.PlanQuestFamilyAutoClear(dnfrepo.QuestRecord{CharacterID: "77"}, familyAutoClearCharacter(),
		QuestFamilyAutoClearRequest{CutoffLevel: 89, Families: QuestFamilies{MainStory: true}, Now: now})
	if err != nil {
		t.Fatalf("plan conservative: %v", err)
	}
	if familyClearedQuestID(conservative.ChangedQuestIDs, 6003) {
		t.Fatalf("conservative plan must respect prerequisites")
	}
}

// 转职/觉醒任务只有在「同一次结算里真的落地了成长段」时才允许归档。
// 满级胶囊（op418）不改 grow_type，归档转职任务会把玩家的转职路堵死。
func TestPlanQuestFamilyAutoClearProtectsProfessionQuests(t *testing.T) {
	catalog := familyAutoClearCatalog(t,
		"6101 `job.qst`\n6102 `awk.qst`\n6103 `plain.qst`\n",
		map[string]string{
			"n_quest/job.qst": questCatalogTestDefinition("[epic]", 15, 90, "[all]",
				"[type]\n`[seeking]`\n[job change quest]\n1\n[reward type]\n`[grow type]`\n[reward int data]\n3\n"),
			"n_quest/awk.qst": questCatalogTestDefinition("[epic]", 50, 90, "[all]",
				"[type]\n`[seeking]`\n[job change quest]\n2\n[reward type]\n`[awakening type]`\n[reward int data]\n1\n"),
			"n_quest/plain.qst": questCatalogTestDefinition("[epic]", 20, 90, "[all]", "[type]\n`[seeking]`\n"),
		})
	now := time.Unix(1700000000, 0).UTC()
	without, err := catalog.PlanQuestFamilyAutoClear(dnfrepo.QuestRecord{CharacterID: "77"}, familyAutoClearCharacter(),
		QuestFamilyAutoClearRequest{CutoffLevel: 89, Families: GoldenGrowthQuestFamilies(), CompleteAll: true, Now: now})
	if err != nil {
		t.Fatalf("plan without profession: %v", err)
	}
	for _, id := range []int64{6101, 6102} {
		if familyClearedQuestID(without.ChangedQuestIDs, id) {
			t.Fatalf("profession quest %d must stay available when growth was not applied", id)
		}
	}
	if !familyClearedQuestID(without.ChangedQuestIDs, 6103) {
		t.Fatalf("ordinary main quest was not archived: %v", without.ChangedQuestIDs)
	}
	with, err := catalog.PlanQuestFamilyAutoClear(dnfrepo.QuestRecord{CharacterID: "77"}, familyAutoClearCharacter(),
		QuestFamilyAutoClearRequest{CutoffLevel: 89, Families: GoldenGrowthQuestFamilies(), CompleteAll: true, IncludeProfessionQuests: true, Now: now})
	if err != nil {
		t.Fatalf("plan with profession: %v", err)
	}
	for _, id := range []int64{6101, 6102} {
		if !familyClearedQuestID(with.ChangedQuestIDs, id) {
			t.Fatalf("profession quest %d not archived when growth applied: %v", id, with.ChangedQuestIDs)
		}
	}
}

// 主线按截止等级扫描：cutoff=89 只归档 89 级及以下的普通主线，90 级那条保留。
func TestPlanQuestFamilyAutoClearMainStoryHonoursCutoff(t *testing.T) {
	catalog := familyAutoClearCatalog(t,
		"8001 `low.qst`\n8002 `high.qst`\n",
		map[string]string{
			"n_quest/low.qst": questCatalogTestDefinition("[epic]", 5, 90, "[all]",
				"[type]\n`[seeking]`\n"),
			"n_quest/high.qst": questCatalogTestDefinition("[epic]", 90, 90, "[all]",
				"[type]\n`[seeking]`\n"),
		})
	character := familyAutoClearCharacter()
	result, err := catalog.PlanQuestFamilyAutoClear(dnfrepo.QuestRecord{CharacterID: "77"}, character,
		familyAutoClearRequest(time.Unix(1700000000, 0).UTC(), QuestFamilies{MainStory: true}))
	if err != nil {
		t.Fatalf("plan main story: %v", err)
	}
	if !familyClearedQuestID(result.ChangedQuestIDs, 8001) {
		t.Fatalf("level-5 main quest not archived: %v", result.ChangedQuestIDs)
	}
	if familyClearedQuestID(result.ChangedQuestIDs, 8002) {
		t.Fatalf("level-90 main quest must stay available: %v", result.ChangedQuestIDs)
	}
}
