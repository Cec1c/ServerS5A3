package quest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
)

func swordmanAwakeningSource() catalogTestSource {
	source := catalogTestSource{DefaultList: "3356 `pre.qst`\n3367 `ordinary.qst`\n7102 `renewal.qst`\n",
		"n_quest/pre.qst":      questCatalogTestDefinition("[epic]", 49, 99, "[all]", ""),
		"n_quest/ordinary.qst": questCatalogTestDefinition("[epic]", 50, 99, "[swordman]", "[reward type]\n`[item]`\n"),
		"n_quest/renewal.qst": questCatalogTestDefinition("[epic]", 50, 99, "[swordman]",
			"[job change quest]\n2\n[grow type]\n5\n[pre required quest]\n3356\n[type]\n`[clear map]`\n[int data]\n53546\n[reward type]\n`[awakening type]`\n[reward int data]\n1\n[collision quest]\n3368\n"),
	}
	for id := 5153; id <= 5156; id++ {
		source[DefaultList] += fmt.Sprintf("%d `old_%d.qst`\n", id, id)
		pre := id - 1
		if id == 5153 {
			pre = 3427
		}
		reward := "[reward type]\n`[item]`\n[reward int data]\n0 0\n"
		if id == 5156 {
			reward = "[reward type]\n`[awakening type]`\n[reward int data]\n1\n"
		}
		source[fmt.Sprintf("n_quest/old_%d.qst", id)] = questCatalogTestDefinition("[achievement]", 50, 99, "[swordman]",
			fmt.Sprintf("[job change quest]\n2\n[target character]\n`[swordman]` 5 0\n[pre required quest]\n%d\n%s", pre, reward))
	}
	return source
}

func swordmanAwakeningRecord() dnfrepo.QuestRecord {
	return dnfrepo.QuestRecord{CharacterID: "18", States: map[int64]dnfrepo.QuestState{
		3356: {Status: "completed"}, 3367: {Status: "completed"}, 3427: {Status: "completed"},
	}}
}

func TestSwordmanAwakeningEntryOffersRenewalAndRejectsOldWithoutWrites(t *testing.T) {
	c := loadSwordmanForest3155(t, swordmanAwakeningSource())
	ch := CharacterEligibility{Level: 90, Job: 0, GrowType: 5}
	r := swordmanAwakeningRecord()
	if decision, err := c.DecideAccept(ch, r, 7102); err != nil || decision != AcceptNew || !questListed(c, ch, r, 7102) || !questAcceptable(c, ch, r, 7102) {
		t.Fatalf("新版一觉未在两个列表及接取入口一致开放：%v %v", decision, err)
	}
	ctx := context.Background()
	repos := dnfrepomemory.NewMemoryGroup()
	character := dnfrepo.CharacterRecord{AccountID: "acc", CharacterID: "18", Job: "0", Level: 90, Stats: map[string]int64{"grow_type": 5}}
	if err := repos.Character.Save(ctx, character); err != nil {
		t.Fatal(err)
	}
	if err := repos.Quest.Save(ctx, r); err != nil {
		t.Fatal(err)
	}
	before, _, _ := repos.Quest.Load(ctx, "18")
	owner, err := NewOwner(repos)
	if err != nil {
		t.Fatal(err)
	}
	_, err = owner.ApplyAccept(ctx, c, ch, NewQuestIDCommand(alignedRequest("acc", 18), "accept_quest", QuestIDRequest{QuestID: 5153}))
	if !errors.Is(err, ErrQuestNotAcceptable) || questListed(c, ch, r, 5153) || questAcceptable(c, ch, r, 5153) {
		t.Fatalf("旧材料入口未一致拒绝：%v", err)
	}
	after, _, _ := repos.Quest.Load(ctx, "18")
	storedCharacter, _, _ := repos.Character.Load(ctx, "18")
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(character, storedCharacter) {
		t.Fatal("拒绝旧入口改写了角色或任务账")
	}
	result, err := owner.ApplyAccept(ctx, c, ch, NewQuestIDCommand(alignedRequest("acc", 18), "accept_quest", QuestIDRequest{QuestID: 7102}))
	if err != nil || result.Idempotent {
		t.Fatalf("新版不能正常接取：%+v %v", result, err)
	}
	after, _, _ = repos.Quest.Load(ctx, "18")
	if !reflect.DeepEqual(after.States[3367], before.States[3367]) || !isActiveQuestStatus(after.States[7102].Status) {
		t.Fatal("接取新版丢失历史记录或未激活")
	}
}

func TestSwordmanAwakeningEntryKeepsActiveLegacyAndActiveRenewal(t *testing.T) {
	c := loadSwordmanForest3155(t, swordmanAwakeningSource())
	ch := CharacterEligibility{Level: 90, Job: 0, GrowType: 5}
	for _, progress := range []bool{false, true} {
		for held := int64(5153); held <= 5156; held++ {
			r := swordmanAwakeningRecord()
			for id := int64(5153); id < held; id++ {
				r.States[id] = dnfrepo.QuestState{Status: "completed"}
			}
			if progress {
				r.Progress = map[int64]dnfrepo.QuestState{held: {Status: "active"}}
			} else {
				r.States[held] = dnfrepo.QuestState{Status: "active"}
			}
			if decision, err := c.DecideAccept(ch, r, held); err != nil || decision != AcceptIdempotent || !questListed(c, ch, r, held) {
				t.Fatalf("已接旧任务丢失：%d %v %v", held, decision, err)
			}
			if decision, err := c.DecideAccept(ch, r, 7102); !errors.Is(err, ErrQuestNotAcceptable) || decision != AcceptRejected {
				t.Fatalf("旧链未结束又开启新版：%v %v", decision, err)
			}
		}
	}
	r := swordmanAwakeningRecord()
	r.States[7102] = dnfrepo.QuestState{Status: "active"}
	if !questListed(c, ch, r, 7102) || questListed(c, ch, r, 5153) {
		t.Fatal("已接新版未保留或又提供旧入口")
	}
}

func TestSwordmanAwakeningEntrySwitchesAfterGiveUpWithoutLosingPastSteps(t *testing.T) {
	ctx := context.Background()
	c := loadSwordmanForest3155(t, swordmanAwakeningSource())
	ch := CharacterEligibility{Level: 90, Job: 0, GrowType: 5}
	record := swordmanAwakeningRecord()
	for id := int64(5153); id <= 5155; id++ {
		record.States[id] = dnfrepo.QuestState{Status: "completed"}
	}
	record.Progress = map[int64]dnfrepo.QuestState{5156: {Status: "active"}}
	repos := dnfrepomemory.NewMemoryGroup()
	character := dnfrepo.CharacterRecord{AccountID: "acc", CharacterID: "18", Job: "0", Level: 90, Stats: map[string]int64{"grow_type": 5}}
	if err := repos.Character.Save(ctx, character); err != nil {
		t.Fatal(err)
	}
	if err := repos.Quest.Save(ctx, record); err != nil {
		t.Fatal(err)
	}
	owner, err := NewOwner(repos)
	if err != nil {
		t.Fatal(err)
	}
	assertForestChoiceRejected(t, c, ch, record, 7102)
	command := NewQuestIDCommand(alignedRequest("acc", 18), "giveup_quest", QuestIDRequest{QuestID: 5156})
	if _, err := owner.ApplyGiveUp(ctx, c, command); err != nil {
		t.Fatal(err)
	}
	stored, found, err := repos.Quest.Load(ctx, "18")
	if err != nil || !found || !reflect.DeepEqual(stored.States, record.States) {
		t.Fatalf("放弃末步后没有保留已完成任务：%+v %v", stored, err)
	}
	assertForestChoiceRejected(t, c, ch, stored, 5156)
	if decision, err := c.DecideAccept(ch, stored, 7102); err != nil || decision != AcceptNew ||
		!questListed(c, ch, stored, 7102) || !questAcceptable(c, ch, stored, 7102) {
		t.Fatalf("放弃末步后新版一觉未开放：%v %v", decision, err)
	}
	// 前置未满足时能重新接旧链，已有步骤仍可用于接续。
	delete(stored.States, 3356)
	if decision, err := c.DecideAccept(ch, stored, 5156); err != nil || decision != AcceptNew {
		t.Fatalf("新版不可用时旧链末步不可接：%v %v", decision, err)
	}
	stored.States[3356] = dnfrepo.QuestState{Status: "completed"}
	stored.States[5156] = dnfrepo.QuestState{Status: "completed"}
	assertForestChoiceRejected(t, c, ch, stored, 7102)
}

func TestSwordmanAwakeningEntryPreservesPrerequisitesStageAndFallback(t *testing.T) {
	for _, scenario := range []string{"missing", "wrong-reward", "unpaired-pvf", "missing-pre", "collision"} {
		t.Run(scenario, func(t *testing.T) {
			source := swordmanAwakeningSource()
			c := loadSwordmanForest3155(t, source)
			r := swordmanAwakeningRecord()
			switch scenario {
			case "missing":
				delete(c.byID, 7102)
			case "wrong-reward":
				d := c.byID[7102]
				d.RewardIntData = []int64{2}
				c.byID[7102] = d
			case "unpaired-pvf":
				d := c.byID[7102]
				d.CollisionQuests = append(d.CollisionQuests, 3367)
				c.byID[7102] = d
			case "missing-pre":
				delete(r.States, 3356)
			case "collision":
				r.States[3368] = dnfrepo.QuestState{Status: "completed"}
			}
			ch := CharacterEligibility{Level: 90, Job: 0, GrowType: 5}
			if decision, err := c.DecideAccept(ch, r, 5153); err != nil || decision != AcceptNew {
				t.Fatalf("新版不可用时误删旧入口：%v %v", decision, err)
			}
		})
	}
	c := loadSwordmanForest3155(t, swordmanAwakeningSource())
	for _, ch := range []CharacterEligibility{{Level: 49, Job: 0, GrowType: 5}, {Level: 90, Job: 0, GrowType: 0}, {Level: 90, Job: 0, GrowType: 4}, {Level: 90, Job: 0, GrowType: 0x15}, {Level: 90, Job: 0, GrowType: 0x25}, {Level: 90, Job: 1, GrowType: 5}} {
		if decision, err := c.DecideAccept(ch, swordmanAwakeningRecord(), 7102); err == nil || decision != AcceptRejected {
			t.Fatalf("错误职业、等级或阶段被放行：%+v %v %v", ch, decision, err)
		}
	}
}
