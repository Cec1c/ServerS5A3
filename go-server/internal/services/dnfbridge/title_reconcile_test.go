package dnfbridge

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"testing"

	"longheng.io/server/internal/modules/dnf/achievement"
	"longheng.io/server/internal/modules/dnf/alignedcmd"
	dnfquest "longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	"longheng.io/server/internal/platform/pvf"
)

func TestTitleBookInventoryRealPVF(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("requires paired PVF")
	}
	archive, err := pvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	stores := memory.NewMemoryGroup()
	ctx := context.Background()
	service := &Service{options: options{currentClientVersion: "official-24.9", gameUpperHeader: gameUpperHeaderChannel13, gameUpperBodyCodec: gameUpperBodyCodecPlain}, initialEquipmentArchive: archive, repositoryProvider: func() (repo.Group, bool) { return stores, true }}
	if err := service.preloadQuestCatalog(ctx); err != nil {
		t.Fatal(err)
	}
	mapping := service.currentTitleBookMapping()
	total := 0
	for id, entry := range mapping {
		def, found := service.questCatalog.Find(int64(id))
		if !found || len(def.RewardIntData) != 2 || def.RewardIntData[0] != int64(entry.titleItemID) {
			t.Errorf("mapping %d: %+v %v", id, entry, def.RewardIntData)
			continue
		}
		if def.Type == "[clear quest]" {
			if service.finishTitleDefinition(ctx, service.questCatalog, def.IntData[0]) == nil {
				t.Errorf("%d unmapped source", id)
			}
			if os.Getenv("TITLEBOOK_CANDIDATE") == "1" {
				record := repo.QuestRecord{States: map[int64]repo.QuestState{}}
				source, _ := service.questCatalog.Find(def.IntData[0])
				for _, group := range source.PreRequiredGroups {
					for _, pre := range group {
						if pre > 0 {
							if _, ok := service.questCatalog.Find(pre); !ok {
								t.Errorf("%d missing prerequisite %d", id, pre)
							}
							record.States[pre] = repo.QuestState{Status: "completed"}
						}
					}
				}
				if _, err := service.questCatalog.DecideAccept(dnfquest.CharacterEligibility{Level: 90}, record, def.IntData[0]); err != nil {
					t.Errorf("%d not acceptable: %v", id, err)
				}
			}
			total++
			if _, err := service.questCatalog.PlanFinishReward(dnfquest.CharacterEligibility{Level: 90}, def.IntData[0], 0, false); err != nil {
				t.Errorf("%d: %v", id, err)
			}
		}
	}
	t.Logf("mapped=%d clear=%d", len(mapping), total)
	if len(mapping) != 224 || total != 68 {
		t.Fatal(total)
	}
	if os.Getenv("TITLEBOOK_CANDIDATE") == "1" {
		sweepTitleBookRewards(t, service, stores)
	}
	if err := stores.Character.Save(ctx, repo.CharacterRecord{CharacterID: "19", AccountID: "acc", Level: 90}); err != nil {
		t.Fatal(err)
	}
	conn := &bufferConn{}
	session := &gameSession{conn: conn, selectedCharacterID: 19}
	bag := repo.InventoryRecord{CharacterID: "19", Slots: map[string]repo.ItemStack{"0:65": {ItemID: 7463, Count: 999}, "0:66": {ItemID: 7464, Count: 1000}, "2:1": {ItemID: 7463, Count: 1000}}}
	if err := stores.Inventory.Save(ctx, bag); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, 10)
	binary.LittleEndian.PutUint32(body, 6580)
	binary.LittleEndian.PutUint16(body[4:], 1000)
	binary.LittleEndian.PutUint16(body[6:], 1000)
	for attempt := 0; attempt < 2; attempt++ {
		if err := service.handleCurrentAchievementTrigger(session, body); err != nil {
			t.Fatal(err)
		}
	}
	progress, _, err := stores.Quest.Load(ctx, "19")
	if err != nil || progress.Progress[6580].ProgressValue != 1 {
		t.Fatalf("expected one missing bread: %v %+v", err, progress.Progress[6580])
	}
	bag.Slots["0:67"] = repo.ItemStack{ItemID: 7463, Count: 1}
	if err := stores.Inventory.Save(ctx, bag); err != nil {
		t.Fatal(err)
	}
	conn.write.Reset()
	if err := service.sendSelectedIncrementalItemSlotRefreshes(session, "test", []alignedcmd.ItemSlotRefresh{{ListType: 0, SlotIndex: 67}}); err != nil {
		t.Fatal(err)
	}
	after, _, err := stores.Inventory.Load(ctx, "19")
	if err != nil || after.Slots["100:1070"].ItemID != 26688 || after.Slots["0:66"].Count != 1000 {
		t.Fatalf("grant: %v %+v", err, after)
	}
	packets := experiencePotionProjectionTestPackets(t, conn)
	if len(packets) != 3 || packets[1].Header.MsgID != 417 || packets[2].Header.MsgID != currentTitleBookMsgID {
		t.Fatalf("refresh packets: %v", packets)
	}
	if os.Getenv("TITLEBOOK_MIGRATION") == "1" {
		binary.LittleEndian.PutUint32(body, 6560)
		if err := service.handleCurrentAchievementTrigger(session, body); err != nil {
			t.Fatal(err)
		}
		service.advanceDimensionTitles(ctx, session, 7177, 600001, false)
		service.advanceDimensionTitles(ctx, session, 7171, 1000, true)
		for count := 0; count < 2; count++ {
			service.advanceDimensionTitles(ctx, session, 7171, 1000, false)
		}
		record, _, err := stores.Quest.Load(ctx, "19")
		if err != nil || record.Progress[6560].ProgressValue != 1 || record.Progress[6558].Status == "title_book_completed" {
			t.Fatalf("early clear %v %+v", err, record.Progress)
		}
		service.advanceDimensionTitles(ctx, session, 7171, 1000, false)
		service.advanceDimensionTitles(ctx, session, 7177, 600000, false)
		record, _, err = stores.Quest.Load(ctx, "19")
		if err != nil || record.Progress[6560].Status != "title_book_completed" || record.Progress[6558].Status != "title_book_completed" {
			t.Fatalf("missing clear %v %+v", err, record.Progress)
		}
	}
	if err := stores.Character.Save(ctx, repo.CharacterRecord{CharacterID: "19", AccountID: "acc", Level: 90, Stats: map[string]int64{"tower_of_despair_highest_cleared": 3}}); err != nil {
		t.Fatal(err)
	}
	account := repo.AccountInventoryRecord{AccountID: "acc", Slots: map[string]repo.ItemStack{}}
	for _, item := range []int64{3033, 3034, 3035, 3036, 3262, 10158124} {
		slot, _ := repo.AccountWarehouseSlotForItem(item)
		account.Slots[repo.AccountSharedInventorySlotKey(slot)] = repo.ItemStack{ItemID: item, Count: 5000}
	}
	account.Slots["0:359"] = repo.ItemStack{ItemID: 3262, Count: 4999}
	if err := stores.AccountInventory.Save(ctx, account); err != nil {
		t.Fatal(err)
	}
	service.buildCurrentInsertOverseerBodyForSession(ctx, session, nil)
	progress, _, err = stores.Quest.Load(ctx, "19")
	if err != nil {
		t.Fatal(err)
	}
	for _, number := range []int64{6580, 6588, 6600, 6601} {
		if progress.Progress[number].Status != "title_book_completed" {
			t.Errorf("missing %d", number)
		}
	}
	for _, number := range []int64{6585, 6602, 6721} {
		if progress.Progress[number].Status == "title_book_completed" {
			t.Errorf("premature %d", number)
		}
	}
	account.Slots["0:359"] = repo.ItemStack{ItemID: 3262, Count: 5000}
	if err := stores.AccountInventory.Save(ctx, account); err != nil {
		t.Fatal(err)
	}
	service.buildCurrentInsertOverseerBodyForSession(ctx, session, nil)
	service.buildCurrentInsertOverseerBodyForSession(ctx, session, nil)
	progress, _, err = stores.Quest.Load(ctx, "19")
	if err != nil || progress.Progress[6585].Status != "title_book_completed" {
		t.Errorf("five colors: %v %+v", err, progress.Progress[6585])
	}
	if os.Getenv("TITLEBOOK_CANDIDATE") == "1" {
		for _, number := range []int64{6531, 6697} {
			if progress.Progress[number].Status != "title_book_completed" {
				t.Errorf("level %d", number)
			}
		}
	}
}

func sweepTitleBookRewards(t *testing.T, service *Service, stores repo.Group) {
	t.Helper()
	ctx := context.Background()
	owner, err := achievement.NewOwner(stores, currentAchievementRewardResolver{service: service})
	if err != nil {
		t.Fatal(err)
	}
	mapping := service.currentTitleBookMapping()
	record := repo.QuestRecord{CharacterID: "20", States: map[int64]repo.QuestState{}}
	inventory := repo.InventoryRecord{CharacterID: "20", Slots: map[string]repo.ItemStack{}}
	shared := repo.AccountInventoryRecord{AccountID: "sweep", Slots: map[string]repo.ItemStack{}}
	for id := range mapping {
		def, err := service.resolveAchievementDefinition(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if def.ClearQuest > 0 {
			record.States[def.ClearQuest] = repo.QuestState{Status: "completed"}
		}
		for index := 0; index < len(def.Holdings); index += 2 {
			stack := repo.ItemStack{ItemID: def.Holdings[index], Count: def.Holdings[index+1]}
			if slot, ok := repo.AccountWarehouseSlotForItem(stack.ItemID); ok {
				shared.Slots[repo.AccountSharedInventorySlotKey(slot)] = stack
			} else {
				inventory.Slots[fmt.Sprintf("0:%d", 65+len(inventory.Slots))] = stack
			}
		}
	}
	if err := stores.Character.Save(ctx, repo.CharacterRecord{CharacterID: "20", AccountID: "sweep", Level: 90, Stats: map[string]int64{"tower_of_despair_highest_cleared": 100}}); err != nil {
		t.Fatal(err)
	}
	if err := stores.Inventory.Save(ctx, inventory); err != nil {
		t.Fatal(err)
	}
	if err := stores.AccountInventory.Save(ctx, shared); err != nil {
		t.Fatal(err)
	}
	if err := stores.Quest.Save(ctx, record); err != nil {
		t.Fatal(err)
	}
	for id, entry := range mapping {
		def, err := service.resolveAchievementDefinition(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		cmd := achievement.Command{SelectedCharacterID: 20, QuestID: id, Delta1: def.Target1, Delta2: def.Target2, Delta3: def.Target3, ClearedDungeon: def.ClearDungeon, ClearTimeMS: 1000}
		attempts := 1
		if def.ClearDungeon > 0 {
			attempts = int(def.Target1)
		}
		for step := 1; step <= attempts; step++ {
			result, err := owner.Trigger(ctx, cmd)
			if err != nil || result.TitleGranted != (step == attempts) || (result.TitleGranted && (result.TitleItemID != entry.titleItemID || int32(result.TitleSlot) != entry.category*1000+entry.bookIndex)) {
				t.Fatalf("reward %d step %d: %+v %v", id, step, result, err)
			}
		}
		replay, err := owner.Trigger(ctx, cmd)
		if err != nil || !replay.AlreadyCompleted || replay.TitleGranted {
			t.Fatalf("duplicate %d: %+v %v", id, replay, err)
		}
	}
	after, _, err := stores.Inventory.Load(ctx, "20")
	if err != nil || len(after.Slots) != 224+len(inventory.Slots) {
		t.Fatalf("book size %d: %v", len(after.Slots), err)
	}
	t.Log("synthetic settlement and repeat: 224/224; event availability not implied")
}
