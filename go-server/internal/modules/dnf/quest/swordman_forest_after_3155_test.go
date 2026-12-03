package quest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
)

// Fixtures reproduce both transfer families; behavior assertions do not call
// the production exception helper to decide which choices should be visible.
func swordmanForest3155Source() catalogTestSource {
	source := catalogTestSource{
		DefaultList: "3153 `advice.qst`\n3155 `decision.qst`\n3156 `story.qst`\n" +
			"6929 `dummy.qst`\n6930 `forest_item.qst`\n" +
			"6931 `forest_1.qst`\n6932 `forest_2.qst`\n6933 `forest_3.qst`\n6934 `forest_4.qst`\n7104 `forest_5.qst`\n" +
			"5151 `legacy_5.qst`\n6986 `knight_item.qst`\n",
		"n_quest/advice.qst": questCatalogTestDefinition("[epic]", 15, 99, "[all]", ""),
		"n_quest/decision.qst": questCatalogTestDefinition("[epic]", 15, 99, "[all]",
			"[pre required quest]\n6930\n[pre required quest]\n6931\n[pre required quest]\n6932\n"+
				"[pre required quest]\n6933\n[pre required quest]\n6934\n[pre required quest]\n7104\n[pre required quest]\n6986\n"),
		"n_quest/story.qst": questCatalogTestDefinition("[epic]", 15, 99, "[all]", "[pre required quest]\n3155\n"),
		"n_quest/dummy.qst": questCatalogTestDefinition("[epic]", 15, 99, "[all]",
			"[job change quest]\n1\n[pre required quest]\n3153\n[type]\n`[meet npc]`\n[int data]\n1\n[reward type]\n`[item]`\n"),
		"n_quest/forest_item.qst": questCatalogTestDefinition("[epic]", 15, 99, "[all]",
			"[job change quest]\n1\n[pre required quest]\n3153\n[target character]\n`[swordman]` -1 -1\n"+
				"[type]\n`[clear map]`\n[int data]\n76196\n[reward type]\n`[item]`\n[reward int data]\n0 0\n"),
		"n_quest/legacy_5.qst": questCatalogTestDefinition("[common unique]", 15, 99, "[swordman]",
			"[job change quest]\n1\n[pre required quest]\n3155\n[reward type]\n`[grow type]`\n[reward int data]\n5\n"),
		"n_quest/knight_item.qst": questCatalogTestDefinition("[epic]", 15, 99, "[all]",
			"[job change quest]\n1\n[pre required quest]\n3153\n[target character]\n`[knight]` -1 -1\n"+
				"[reward type]\n`[item]`\n[reward int data]\n0 0\n"),
	}
	ids := []int64{6931, 6932, 6933, 6934, 7104}
	for branch, id := range ids {
		collisions := ""
		for _, other := range ids {
			if other != id {
				collisions += fmt.Sprintf("%d ", other)
			}
		}
		source[fmt.Sprintf("n_quest/forest_%d.qst", branch+1)] = questCatalogTestDefinition("[epic]", 15, 99, "[all]",
			fmt.Sprintf("[job change quest]\n1\n[pre required quest]\n3153\n[target character]\n`[swordman]` 0 -1\n"+
				"[type]\n`[clear map]`\n[int data]\n76196\n[dungeon info]\n1000 -1\n"+
				"[reward type]\n`[grow type]`\n[reward int data]\n%d\n[collision quest]\n%s\n", branch+1, collisions))
	}
	return source
}

func loadSwordmanForest3155(t *testing.T, source catalogTestSource) *Catalog {
	t.Helper()
	// This fixture represents a package with the optional CHR branch.
	source[dnfpvf.CharacterList] = "0 `swordman.chr`\n"
	source["character/swordman.chr"] = "[growtype 6]\n[skill]\n305 1 281 1 282 1 283 1\n[/skill]\n[/growtype 6]\n"
	index, err := dnfpvf.Build(context.Background(), source, dnfpvf.BuildOptions{Lists: []string{DefaultList, dnfpvf.CharacterList}})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := Load(context.Background(), index)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func swordmanForest3155Record() dnfrepo.QuestRecord {
	return dnfrepo.QuestRecord{CharacterID: "18", States: map[int64]dnfrepo.QuestState{
		3153: {Status: "completed"}, 3155: {Status: "completed"}, 3427: {Status: "completed"},
	}}
}

func assertForestChoiceRejected(t *testing.T, c *Catalog, character CharacterEligibility, record dnfrepo.QuestRecord, id int64) {
	t.Helper()
	if decision, err := c.DecideAccept(character, record, id); decision != AcceptRejected || !errors.Is(err, ErrQuestNotAcceptable) {
		t.Fatalf("quest %d decision=%v err=%v, want rejected", id, decision, err)
	}
	if questListed(c, character, record, id) || questAcceptable(c, character, record, id) {
		t.Fatalf("rejected quest %d was offered in a client list", id)
	}
}

func TestSwordmanForestAfter3155OffersFiveRealTransfers(t *testing.T) {
	c := loadSwordmanForest3155(t, swordmanForest3155Source())
	for _, level := range []int{15, 90} {
		character := CharacterEligibility{Level: level, Job: 0, GrowType: 0}
		record := swordmanForest3155Record()
		for branch, id := range []int64{6931, 6932, 6933, 6934, 7104} {
			if decision, err := c.DecideAccept(character, record, id); err != nil || decision != AcceptNew {
				t.Fatalf("level=%d quest=%d decision=%v err=%v", level, id, decision, err)
			}
			if !questListed(c, character, record, id) || !questAcceptable(c, character, record, id) {
				t.Fatalf("level=%d missing real forest transfer %d", level, id)
			}
			reward, err := c.PlanFinishReward(character, id, 0, false)
			if err != nil || !reward.HasProfession || int(reward.ProfessionRequest.GrowNumber) != branch+1 {
				t.Fatalf("quest %d lost its actual profession reward: %+v err=%v", id, reward, err)
			}
		}
		assertForestChoiceRejected(t, c, character, record, 6930)
		// 6929 is not named by 3155: preserve its previous dummy behavior.
		before := dnfrepo.QuestRecord{States: map[int64]dnfrepo.QuestState{3153: {Status: "completed"}}}
		for _, oldRecord := range []dnfrepo.QuestRecord{before, record} {
			if a, e := c.DecideAccept(character, oldRecord, 6929); a != AcceptNew || e != nil {
				t.Fatalf("dummy behavior changed: decision=%v err=%v", a, e)
			}
		}
		for _, id := range []int64{6929, 6930} {
			reward, err := c.PlanFinishReward(character, id, 0, false)
			if err != nil || reward.HasProfession {
				t.Fatalf("placeholder %d gained a profession reward: %+v err=%v", id, reward, err)
			}
		}
	}
}

func TestSwordmanForestAfter3155KeepsStagePrerequisiteAndCollisions(t *testing.T) {
	c := loadSwordmanForest3155(t, swordmanForest3155Source())
	character := CharacterEligibility{Level: 90, Job: 0}
	for _, grow := range []int{1, 2, 3, 4, 5, 0x11, 0x15, 0x25, 0x10} {
		changed := character
		changed.GrowType = grow
		for _, id := range []int64{6931, 6932, 6933, 6934, 7104} {
			assertForestChoiceRejected(t, c, changed, swordmanForest3155Record(), id)
		}
	}
	for _, level := range []int{14, 100} {
		wrongLevel := character
		wrongLevel.Level = level
		assertForestChoiceRejected(t, c, wrongLevel, swordmanForest3155Record(), 7104)
	}
	missing := swordmanForest3155Record()
	delete(missing.States, 3153)
	assertForestChoiceRejected(t, c, character, missing, 7104)
	for _, completed := range []int64{6931, 6932, 6933, 6934, 7104} {
		record := swordmanForest3155Record()
		record.States[completed] = dnfrepo.QuestState{Status: "completed"}
		for _, id := range []int64{6931, 6932, 6933, 6934, 7104} {
			assertForestChoiceRejected(t, c, character, record, id)
		}
	}
	// Only 3155 is exempted; another actual completed successor still wins.
	source := swordmanForest3155Source()
	source[DefaultList] += "9900 `later.qst`\n"
	source["n_quest/later.qst"] = questCatalogTestDefinition("[epic]", 15, 99, "[all]", "[pre required quest]\n7104\n")
	later := loadSwordmanForest3155(t, source)
	record := swordmanForest3155Record()
	record.States[9900] = dnfrepo.QuestState{Status: "completed"}
	assertForestChoiceRejected(t, later, character, record, 7104)
	assertForestChoiceRejected(t, c, CharacterEligibility{Level: 90, Job: 12}, swordmanForest3155Record(), 6986)
}

func TestSwordmanForestAfter3155KeepsActiveExclusionAndAbandon(t *testing.T) {
	c := loadSwordmanForest3155(t, swordmanForest3155Source())
	character := CharacterEligibility{Level: 90, Job: 0}
	for _, held := range []int64{6930, 6931, 7104, 5151} {
		for _, progress := range []bool{false, true} {
			record := swordmanForest3155Record()
			if progress {
				record.Progress = map[int64]dnfrepo.QuestState{held: {Status: "active"}}
			} else {
				record.States[held] = dnfrepo.QuestState{Status: "active"}
			}
			for _, id := range []int64{6931, 6932, 6933, 6934, 7104, 5151} {
				if id == held {
					if decision, err := c.DecideAccept(character, record, held); err != nil || decision != AcceptIdempotent ||
						!questListed(c, character, record, held) {
						t.Fatalf("held=%d progress=%t cannot finish/abandon: decision=%v err=%v", held, progress, decision, err)
					}
					continue
				}
				assertForestChoiceRejected(t, c, character, record, id)
			}
		}
	}
	ctx := context.Background()
	repos := dnfrepomemory.NewMemoryGroup()
	char := dnfrepo.CharacterRecord{CharacterID: "18", AccountID: "acc", Job: "0", Level: 90, Stats: map[string]int64{"grow_type": 0}}
	record := swordmanForest3155Record()
	if err := repos.Character.Save(ctx, char); err != nil {
		t.Fatal(err)
	}
	if err := repos.Quest.Save(ctx, record); err != nil {
		t.Fatal(err)
	}
	owner, err := NewOwner(repos)
	if err != nil {
		t.Fatal(err)
	}
	request := NewQuestIDCommand(alignedRequest("acc", 18), "accept_quest", QuestIDRequest{QuestID: 7104})
	if _, err := owner.ApplyAccept(ctx, c, character, request); err != nil {
		t.Fatalf("actual accept entry rejected forest transfer: %v", err)
	}
	after, found, err := repos.Quest.Load(ctx, "18")
	if err != nil || !found || len(after.States) != len(record.States)+1 || !isActiveQuestStatus(after.States[7104].Status) {
		t.Fatalf("accepted record=%+v found=%t err=%v", after, found, err)
	}
	for id, state := range record.States {
		if !reflect.DeepEqual(after.States[id], state) {
			t.Fatalf("accept rewrote historical quest %d", id)
		}
	}
	for _, id := range []uint16{6931, 5151} {
		_, err := owner.ApplyAccept(ctx, c, character, NewQuestIDCommand(alignedRequest("acc", 18), "accept_quest", QuestIDRequest{QuestID: id}))
		if !errors.Is(err, ErrQuestNotAcceptable) {
			t.Fatalf("second initial transfer %d was not refused: %v", id, err)
		}
	}
	if _, err := owner.ApplyAccept(ctx, c, character, request); err != nil {
		t.Fatalf("held forest transfer no longer idempotent: %v", err)
	}
	if _, err := owner.ApplyGiveUp(ctx, c, Command{Operation: "giveup_quest", AccountID: "acc", SelectedCharacterID: 18, QuestID: 7104}); err != nil {
		t.Fatalf("held forest transfer cannot be abandoned: %v", err)
	}
	final, found, err := repos.Quest.Load(ctx, "18")
	if err != nil || !found || !reflect.DeepEqual(final.States, record.States) {
		t.Fatalf("abandon changed other quest records: %+v err=%v", final, err)
	}
	storedChar, found, err := repos.Character.Load(ctx, "18")
	if err != nil || !found || !reflect.DeepEqual(storedChar, char) {
		t.Fatalf("accept/abandon changed profession: %+v err=%v", storedChar, err)
	}
}

func TestSwordmanForestAfter3155RejectsChangedTerminalDefinitions(t *testing.T) {
	for _, tc := range []struct {
		name string
		old  string
		new  string
	}{
		{"item reward", "`[grow type]`", "`[item]`"},
		{"wrong branch", "[reward int data]\n5\n", "[reward int data]\n4\n"},
		{"malformed reward", "[reward int data]\n5\n", "[reward int data]\n0\n"},
		{"other grade", "`[epic]`", "`[common unique]`"},
		{"other prerequisite", "[pre required quest]\n3153\n", "[pre required quest]\n3155\n"},
		{"extra OR prerequisite", "[pre required quest]\n3153\n", "[pre required quest]\n3153\n[pre required quest]\n3427\n"},
		{"unrestricted target", "`[swordman]` 0 -1", "`[swordman]` -1 -1"},
		{"extra target", "`[swordman]` 0 -1", "`[swordman]` 0 -1 `[knight]` 0 -1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := swordmanForest3155Source()
			source["n_quest/forest_5.qst"] = strings.Replace(source["n_quest/forest_5.qst"], tc.old, tc.new, 1)
			c := loadSwordmanForest3155(t, source)
			assertForestChoiceRejected(t, c, CharacterEligibility{Level: 90, Job: 0}, swordmanForest3155Record(), 7104)
		})
	}
	// A copied definition under an unrelated ID cannot inherit the exception.
	source := swordmanForest3155Source()
	source[DefaultList] += "9901 `copy.qst`\n"
	source["n_quest/copy.qst"] = source["n_quest/forest_5.qst"]
	source["n_quest/decision.qst"] += "[pre required quest]\n9901\n"
	c := loadSwordmanForest3155(t, source)
	assertForestChoiceRejected(t, c, CharacterEligibility{Level: 90, Job: 0}, swordmanForest3155Record(), 9901)
}
