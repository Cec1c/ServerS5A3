package quest

import (
	"context"
	"longheng.io/server/internal/modules/dnf/achievement"
	"testing"
)

func TestTitleQuestSettlementAndReplay(t *testing.T) {
	ctx := context.Background()
	repos := finishOwnerSeed(t, ctx)
	owner, err := NewOwner(repos)
	if err != nil {
		t.Fatal(err)
	}
	catalog := finishOwnerCatalog()
	task := catalog.byID[3145]
	task.RewardType = "[title]"
	task.RewardIntData = []int64{26596, 1}
	task.RewardItems = nil
	catalog.byID[3145] = task
	input := finishOwnerInput(finishOwnerProgression(t), finishOwnerAllocator(nil))
	if _, err := owner.ApplyFinishSettlement(ctx, catalog, input); err == nil {
		t.Fatal("missing mapping must roll back")
	}
	input.TitleDefinition = &achievement.Definition{QuestID: 6501, ClearQuest: 3145, Reward: achievement.TitleReward{ItemID: 26596}}
	for _, replay := range []bool{false, true} {
		result, err := owner.ApplyFinishSettlement(ctx, catalog, input)
		if err != nil || result.Replayed != replay {
			t.Fatalf("replay=%t: %v %+v", replay, err, result)
		}
	}
	inventory, _, err := repos.Inventory.Load(ctx, "19")
	if err != nil || len(inventory.Slots) != 1 || inventory.Slots["100:0"].ItemID != 26596 {
		t.Fatalf("book: %v %+v", err, inventory)
	}
	record, _, err := repos.Quest.Load(ctx, "19")
	if err != nil || record.States[3145].Status != "completed" || record.Progress[6501].Status != "title_book_completed" {
		t.Fatalf("quests: %v %+v", err, record)
	}
}

func TestTitleHuntSelectors(t *testing.T) {
	for selector, rank := range map[int64]WorldMapHuntMonsterKind{-1: WorldMapHuntMonsterOrdinary, -2: 3, -3: WorldMapHuntMonsterBoss} {
		values := []int64{315, -1, selector, 3}
		catalog := Catalog{byID: map[int64]Definition{2887: {Type: "[hunt monster]", IntData: values}}}
		if !catalog.DungeonKillWork([]int64{2887}, HuntEnemyKillInput{DungeonID: 315, EnemyCode: 555}).HuntMonster {
			t.Errorf("prefilter dropped %d", selector)
		}
		for _, kind := range []WorldMapHuntMonsterKind{0, 1, 2, 3} {
			_, ok := huntMonsterMatchedChannel(values, HuntMonsterKillInput{DungeonID: 315, MonsterCode: 555, MonsterKind: kind})
			if ok != (rank == kind) {
				t.Errorf("selector %d kind %d: %t", selector, kind, ok)
			}
		}
	}
	for _, enemy := range []int64{1, 2, 3} {
		_, ok := huntEnemyMatchedChannel([]int64{2013, -1, -1, 2, 3}, HuntEnemyKillInput{DungeonID: 2013, EnemyCode: 555, EnemyType: enemy})
		if ok != (enemy == 2) {
			t.Errorf("APC type=%d", enemy)
		}
	}
}
