package quest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	dnfprofession "longheng.io/server/internal/modules/dnf/profession"
	"longheng.io/server/internal/modules/dnf/progression"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
	dnfskill "longheng.io/server/internal/modules/dnf/skill"
)

var forestDedupeOldIDs = []int64{7803, 7807, 7810, 7814, 5151}
var forestDedupeNewIDs = []int64{6931, 6932, 6933, 6934, 7104}

func swordmanForestDedupeSource() catalogTestSource {
	source := swordmanForest3155Source()
	for branch, id := range forestDedupeOldIDs {
		path := fmt.Sprintf("n_quest/legacy_%d.qst", branch+1)
		if id != 5151 {
			source[DefaultList] += fmt.Sprintf("%d `legacy_%d.qst`\n", id, branch+1)
		}
		source[path] = questCatalogTestDefinition("[common unique]", 15, 99, "[swordman]",
			fmt.Sprintf("[job change quest]\n1\n[pre required quest]\n3155\n[type]\n`[clear map]`\n[int data]\n76118\n"+
				"[reward type]\n`[grow type]`\n[reward int data]\n%d\n[attribute]\n`not give exp quest`\n", branch+1))
	}
	source[DefaultList] += "12757 `knight_legacy.qst`\n"
	source["n_quest/knight_legacy.qst"] = questCatalogTestDefinition("[common unique]", 15, 99, "[knight]",
		"[job change quest]\n1\n[pre required quest]\n3155\n[reward type]\n`[grow type]`\n[reward int data]\n1\n")
	return source
}

func TestSwordmanForestDedupeRejectsNewOldTransfersWithoutWrites(t *testing.T) {
	ctx := context.Background()
	c := loadSwordmanForest3155(t, swordmanForestDedupeSource())
	eligibility := CharacterEligibility{Level: 90, Job: 0}
	repos := dnfrepomemory.NewMemoryGroup()
	character := dnfrepo.CharacterRecord{CharacterID: "18", AccountID: "acc", Job: "0", Level: 90, Stats: map[string]int64{"grow_type": 0}}
	record := swordmanForest3155Record()
	if err := repos.Character.Save(ctx, character); err != nil {
		t.Fatal(err)
	}
	if err := repos.Quest.Save(ctx, record); err != nil {
		t.Fatal(err)
	}
	before, _, _ := repos.Quest.Load(ctx, "18")
	owner, err := NewOwner(repos)
	if err != nil {
		t.Fatal(err)
	}
	for branch, id := range forestDedupeOldIDs {
		assertForestChoiceRejected(t, c, eligibility, record, id)
		if _, err := owner.ApplyAccept(ctx, c, eligibility,
			NewQuestIDCommand(alignedRequest("acc", 18), "accept_quest", QuestIDRequest{QuestID: uint16(id)})); !errors.Is(err, ErrQuestNotAcceptable) {
			t.Fatalf("forged old accept %d err=%v", id, err)
		}
		reward, err := c.PlanFinishReward(eligibility, id, 0, false)
		if err != nil || !reward.HasProfession || int(reward.ProfessionRequest.GrowNumber) != branch+1 {
			t.Fatalf("hidden old quest %d lost its actual reward: %+v err=%v", id, reward, err)
		}
		newID := forestDedupeNewIDs[branch]
		if decision, err := c.DecideAccept(eligibility, record, newID); decision != AcceptNew || err != nil ||
			!questListed(c, eligibility, record, newID) {
			t.Fatalf("forest %d not offered: decision=%v err=%v", newID, decision, err)
		}
	}
	after, found, err := repos.Quest.Load(ctx, "18")
	if err != nil || !found || !reflect.DeepEqual(after, before) {
		t.Fatalf("rejected old accepts wrote quest state: %+v err=%v", after, err)
	}
	storedCharacter, _, err := repos.Character.Load(ctx, "18")
	if err != nil || !reflect.DeepEqual(storedCharacter, character) {
		t.Fatalf("rejected old accepts changed character: %+v err=%v", storedCharacter, err)
	}
}

func TestSwordmanForestDedupeKeepsOldActiveLifecycle(t *testing.T) {
	ctx := context.Background()
	c := loadSwordmanForest3155(t, swordmanForestDedupeSource())
	eligibility := CharacterEligibility{Level: 90, Job: 0}
	for _, held := range forestDedupeOldIDs {
		for _, progress := range []bool{false, true} {
			repos := dnfrepomemory.NewMemoryGroup()
			if err := repos.Character.Save(ctx, dnfrepo.CharacterRecord{CharacterID: "18", AccountID: "acc", Job: "0", Level: 90}); err != nil {
				t.Fatal(err)
			}
			record := swordmanForest3155Record()
			if progress {
				record.Progress = map[int64]dnfrepo.QuestState{held: {Status: "active"}}
			} else {
				record.States[held] = dnfrepo.QuestState{Status: "active"}
			}
			if err := repos.Quest.Save(ctx, record); err != nil {
				t.Fatal(err)
			}
			owner, err := NewOwner(repos)
			if err != nil {
				t.Fatal(err)
			}
			replayed, err := owner.ApplyAccept(ctx, c, eligibility,
				NewQuestIDCommand(alignedRequest("acc", 18), "accept_quest", QuestIDRequest{QuestID: uint16(held)}))
			if err != nil || !replayed.Idempotent || !questListed(c, eligibility, record, held) {
				t.Fatalf("active old=%d progress=%t hidden or not idempotent: %+v err=%v", held, progress, replayed, err)
			}
			for _, newID := range forestDedupeNewIDs {
				assertForestChoiceRejected(t, c, eligibility, record, newID)
			}
			if _, err := owner.ApplyGiveUp(ctx, c, Command{Operation: "giveup_quest", AccountID: "acc", SelectedCharacterID: 18, QuestID: uint16(held)}); err != nil {
				t.Fatalf("old=%d progress=%t cannot abandon: %v", held, progress, err)
			}
			after, _, err := repos.Quest.Load(ctx, "18")
			if err != nil || len(after.States) != 3 || len(after.Progress) != 0 {
				t.Fatalf("abandon retained old active or lost history: %+v err=%v", after, err)
			}
			if !reflect.DeepEqual(after.States, swordmanForest3155Record().States) {
				t.Fatalf("abandon rewrote completed quests: %+v", after.States)
			}
			if decision, err := c.DecideAccept(eligibility, after, 7104); err != nil || decision != AcceptNew {
				t.Fatalf("forest not restored after normal abandonment: decision=%v err=%v", decision, err)
			}
		}
	}
}

func TestSwordmanForestDedupeFallsBackWithoutMatchingForestDefinition(t *testing.T) {
	for _, tc := range []struct{ name, old, new string }{
		{"wrong reward", "[reward int data]\n5\n", "[reward int data]\n4\n"},
		{"wrong prerequisite", "[pre required quest]\n3153\n", "[pre required quest]\n3427\n"},
		{"wrong target", "`[swordman]` 0 -1", "`[swordman]` -1 -1"},
		{"wrong grade", "`[epic]`", "`[common unique]`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := swordmanForestDedupeSource()
			source["n_quest/forest_5.qst"] = strings.Replace(source["n_quest/forest_5.qst"], tc.old, tc.new, 1)
			c := loadSwordmanForest3155(t, source)
			if decision, err := c.DecideAccept(CharacterEligibility{Level: 90, Job: 0}, swordmanForest3155Record(), 5151); err != nil || decision != AcceptNew ||
				!questListed(c, CharacterEligibility{Level: 90, Job: 0}, swordmanForest3155Record(), 5151) {
				t.Fatalf("old entry lost without matching forest: decision=%v err=%v", decision, err)
			}
		})
	}
	source := swordmanForestDedupeSource()
	source[DefaultList] = strings.Replace(source[DefaultList], "7104 `forest_5.qst`\n", "", 1)
	c := loadSwordmanForest3155(t, source)
	if _, found := c.Find(7104); found {
		t.Fatal("missing counterpart fixture still contains7104")
	}
	if decision, err := c.DecideAccept(CharacterEligibility{Level: 90, Job: 0}, swordmanForest3155Record(), 5151); err != nil || decision != AcceptNew {
		t.Fatalf("missing counterpart removed old entry: decision=%v err=%v", decision, err)
	}
}

func TestSwordmanForestDedupeKeepsBooksOtherJobsAndPlaceholders(t *testing.T) {
	c := loadSwordmanForest3155(t, swordmanForestDedupeSource())
	record := swordmanForest3155Record()
	for branch, oldID := range forestDedupeOldIDs {
		ids := c.ProfessionProgressionQuestIDs(0, branch+1)
		found := false
		for _, id := range ids {
			found = found || id == oldID
		}
		if !found {
			t.Fatalf("profession book lost old task definition %d: %v", oldID, ids)
		}
		reset, err := c.PlanBranchChangeQuests(record, 0, branch+1, 90, false, time.Unix(200, 0))
		if err != nil || reset.States[oldID].Status != "completed" || reset.States[3155].Status != "completed" {
			t.Fatalf("book lost profession/history references: %+v err=%v", reset, err)
		}
		alreadyCompleted := dnfrepo.CloneQuest(record)
		alreadyCompleted.States[oldID] = dnfrepo.QuestState{Status: "completed"}
		_ = c.QuestList(CharacterEligibility{Level: 90, Job: 0}, alreadyCompleted)
		if alreadyCompleted.States[oldID].Status != "completed" {
			t.Fatal("list projection deleted completed history")
		}
	}
	if decision, err := c.DecideAccept(CharacterEligibility{Level: 90, Job: 12}, record, 12757); err != nil || decision != AcceptNew {
		t.Fatalf("other job's old entry changed: decision=%v err=%v", decision, err)
	}
	assertForestChoiceRejected(t, c, CharacterEligibility{Level: 90, Job: 0}, record, 6930)
	if decision, err := c.DecideAccept(CharacterEligibility{Level: 90, Job: 0}, record, 6929); err != nil || decision != AcceptNew {
		t.Fatalf("dummy's previous behavior changed: decision=%v err=%v", decision, err)
	}
}

func TestSwordmanForestDedupeStillSettlesAndReplaysOldActive(t *testing.T) {
	ctx := context.Background()
	source := swordmanForestDedupeSource()
	c := loadSwordmanForest3155(t, source)
	repos := finishOwnerSeed(t, ctx)
	character, _, _ := repos.Character.Load(ctx, "19")
	character.Job, character.Level = "0", 15
	if err := repos.Character.Save(ctx, character); err != nil {
		t.Fatal(err)
	}
	skill, _, _ := repos.Skill.Load(ctx, "19")
	skill.Points.SyncedLevel = 15
	if err := repos.Skill.Save(ctx, skill); err != nil {
		t.Fatal(err)
	}
	accepted := time.Unix(100, 0)
	record := swordmanForest3155Record()
	record.CharacterID = "19"
	record.States[5151] = dnfrepo.QuestState{Status: "active", UpdatedAt: accepted}
	if err := repos.Quest.Save(ctx, record); err != nil {
		t.Fatal(err)
	}
	profileSource := finishProgressionSource{
		dnfprofession.DefaultCharacterList: "0 `Swordman/Swordman.chr`\n",
		"character/Swordman/Swordman.chr":  "[initial value]\n[skill]\n1 1\n[/skill]\n[growtype 6]\n[skill]\n305 1 281 1 282 1 283 1\n[/skill]\n",
		dnfskill.DefaultList:               "0 `SwordmanSkill.lst`\n",
		"skill/SwordmanSkill.lst":          "1 `Swordman/a.skl` 281 `Swordman/b.skl`\n",
		"skill/Swordman/a.skl":             "[name]\n`a`\n[type]\n`[active]`\n",
		"skill/Swordman/b.skl":             "[name]\n`b`\n[type]\n`[passive]`\n",
	}
	index, err := dnfpvf.Build(ctx, profileSource, dnfpvf.BuildOptions{Lists: []string{dnfskill.DefaultList}})
	if err != nil {
		t.Fatal(err)
	}
	skills, err := dnfskill.Load(ctx, index, dnfskill.Options{})
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := dnfprofession.LoadProfiles(ctx, profileSource, skills)
	if err != nil {
		t.Fatal(err)
	}
	thresholds := ""
	for level := 1; level <= 20; level++ {
		thresholds += fmt.Sprintf("%d ", level*1000000)
	}
	tables, err := progression.Load(ctx, finishProgressionSource{
		progression.ExperienceTablePath: thresholds,
		progression.SkillPointTablePath: "[sp table]\n1 0\n15 0\n[/sp table]\n[tp table]\n50 1\n[/tp table]\n",
		progression.QuestParameterPath:  "[difficulty]\n`N` 100\n[/difficulty]\n[exp reward table]\n" + strings.Repeat("100 -1\n", 20) + "[/exp reward table]\n[gold reward table]\n" + strings.Repeat("10\n", 20) + "[/gold reward table]\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := NewOwner(repos)
	if err != nil {
		t.Fatal(err)
	}
	input := FinishCommitInput{AccountID: "acc", CharacterID: "19", QuestID: 5151, Multiplier: 1,
		CommittedAt: time.Unix(200, 0), Progression: tables, ProfessionProfiles: profiles, SkillCatalog: skills}
	first, err := owner.ApplyFinishSettlement(ctx, c, input)
	if err != nil || !first.AtomicCommitted || !first.HasProfession || first.Profession.NewGrowType != 5 {
		t.Fatalf("old active cannot settle original reward: %+v err=%v", first, err)
	}
	second, err := owner.ApplyFinishSettlement(ctx, c, input)
	if err != nil || !second.Replayed || second.Profession != first.Profession {
		t.Fatalf("old active settlement replay changed: %+v err=%v", second, err)
	}
	after, _, _ := repos.Quest.Load(ctx, "19")
	if after.States[5151].Status != "completed" || after.States[3155].Status != "completed" {
		t.Fatalf("old active completion/history lost: %+v", after.States)
	}
}
