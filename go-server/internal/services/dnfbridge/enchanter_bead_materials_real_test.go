package dnfbridge

import (
	"context"
	"encoding/binary"
	"os"
	"reflect"
	"sort"
	"testing"

	dnfexpertjob "longheng.io/server/internal/modules/dnf/expertjob"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestRealPVFEnchanterBeadConsumesSoulEssenceAndSolvent(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("set DNFBRIDGE_REAL_PVF_SMOKE to verify enchanter bead crafting materials")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	jobs, err := dnfexpertjob.Load(ctx, archive)
	if err != nil {
		t.Fatal(err)
	}
	items, err := newPVFDungeonDropCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	cfg, ok := jobs.Enchanter()
	if !ok {
		t.Fatal("enchanter catalog unavailable")
	}
	const recipeID = int64(10015132) // 神器卡片附魔卷轴
	recipe, found := cfg.CardRecipes[recipeID]
	if !found {
		t.Fatalf("recipe %d missing", recipeID)
	}
	wantCombined := []dnfexpertjob.RecipeEntry{
		{ItemID: 3167, Count: 40},    // 上级元素结晶
		{ItemID: 3227, Count: 30},    // 魔力溶解剂
		{ItemID: 3262, Count: 10},    // 金色小晶块 (账号晶块仓库 0:359)
		{ItemID: 2610041, Count: 3},  // 强韧的灵魂精髓 ([bead item])
	}
	if !reflect.DeepEqual(recipe.BeadCraftMaterials(), wantCombined) {
		t.Fatalf("recipe %d BeadCraftMaterials=%+v want=%+v", recipeID, recipe.BeadCraftMaterials(), wantCombined)
	}

	// Pick a real qualification-3 monster card deterministically.
	var cardID, beadID int64
	cardIDs := make([]int64, 0, len(cfg.Cards))
	for id, card := range cfg.Cards {
		if card.Qualification == recipe.Qualification {
			if _, ok := cfg.BeadByCard[id]; ok {
				cardIDs = append(cardIDs, id)
			}
		}
	}
	sort.Slice(cardIDs, func(i, j int) bool { return cardIDs[i] < cardIDs[j] })
	if len(cardIDs) == 0 {
		t.Fatalf("no qualification=%d cards in real PVF", recipe.Qualification)
	}
	cardID = cardIDs[0]
	beadID = cfg.BeadByCard[cardID]

	// Verify op601 (store enchant on equipment) keeps Materials only and does NOT charge 2610041.
	storePlan, err := jobs.PlanEnchanterStore(1195, recipeID, cardID, cfg.InitialEndurance, func(int) int { return 0 })
	if err != nil {
		t.Fatalf("PlanEnchanterStore: %v", err)
	}
	for _, m := range storePlan.Recipe.Materials {
		if m.ItemID == 2610041 {
			t.Fatalf("op601 store enchant unexpectedly includes bead soul essence: %+v", storePlan.Recipe.Materials)
		}
	}

	setupFixture := func(t *testing.T, solventCount, essenceCount int64) (dnfrepo.Group, *Service, *gameSession) {
		t.Helper()
		repos := mustCurrentNPCShopRepositories(t, 100000, nil)
		character, _, _ := repos.Character.Load(ctx, "19")
		character.Name = "enchanter_qa"
		character.Stats["expert_job_type"] = int64(dnfexpertjob.EnchanterType)
		character.Stats["expert_job_exp"] = 1195 // Level 11 -> 100% success for qualification 3
		character.Stats[currentExpertJobRecipeStatKey(dnfexpertjob.EnchanterType, recipeID)] = 1
		if err := repos.Character.Save(ctx, character); err != nil {
			t.Fatal(err)
		}
		inv, _, _ := repos.Inventory.Load(ctx, "19")
		inv.Slots = map[string]dnfrepo.ItemStack{
			"0:75":  {ItemID: cardID, Count: 5},
			"0:121": {ItemID: 3167, Count: 200},          // [material] tab
			"0:233": {ItemID: 3227, Count: solventCount}, // [material expert job] tab (魔力溶解剂)
			"0:234": {ItemID: 2610041, Count: essenceCount}, // [material expert job] tab (强韧的灵魂精髓)
		}
		if err := repos.Inventory.Save(ctx, inv); err != nil {
			t.Fatal(err)
		}
		account := dnfrepo.AccountInventoryRecord{
			AccountID: "account-1",
			Slots: map[string]dnfrepo.ItemStack{
				"0:359": {ItemID: 3262, Count: 50}, // 金色小晶块 in crystal warehouse
			},
		}
		if err := repos.AccountInventory.Save(ctx, account); err != nil {
			t.Fatal(err)
		}
		s := currentDisjointTestService(repos, items)
		s.expertJobCatalog = jobs
		session := &gameSession{conn: &bufferConn{}, selectedCharacterID: 19, itemListMigrationsDone: true}
		return repos, s, session
	}

	for _, count := range []int{1, 3} {
		t.Run("craft_batch_"+string(rune('0'+count)), func(t *testing.T) {
			repos, s, session := setupFixture(t, 150, 20)
			body := make([]byte, 8)
			binary.LittleEndian.PutUint32(body, uint32(recipeID))
			binary.LittleEndian.PutUint16(body[4:], uint16(count))
			binary.LittleEndian.PutUint16(body[6:], 75)
			if err := s.handleCurrentExpertJobCompound(session, body); err != nil {
				t.Fatal(err)
			}
			ack, rest := splitGameServerUpperPacket(t, session.conn.(*bufferConn).write.Bytes())
			if ack.Header.MsgID != 238 || len(ack.Body) != 19 || ack.Body[0] != 1 || ack.Body[1] != 1 ||
				binary.LittleEndian.Uint32(ack.Body[2:6]) != uint32(beadID) ||
				binary.LittleEndian.Uint32(ack.Body[6:10]) != uint32(count) ||
				binary.LittleEndian.Uint32(ack.Body[10:14]) != uint32(count) {
				t.Fatalf("unexpected op238 ACK: %x", ack.Body)
			}

			// Verify persisted DB state (character inventory + account crystal warehouse).
			afterInv, _, _ := repos.Inventory.Load(ctx, "19")
			afterAcc, _, _ := repos.AccountInventory.Load(ctx, "account-1")
			if got := afterInv.Slots["0:75"].Count; got != int64(5-count) {
				t.Fatalf("card 0:75 count=%d want=%d", got, 5-count)
			}
			if got := afterInv.Slots["0:121"].Count; got != int64(200-40*count) {
				t.Fatalf("3167 0:121 count=%d want=%d", got, 200-40*count)
			}
			if got := afterInv.Slots["0:233"].Count; got != int64(150-30*count) {
				t.Fatalf("3227 (魔力溶解剂) 0:233 count=%d want=%d", got, 150-30*count)
			}
			if got := afterInv.Slots["0:234"].Count; got != int64(20-3*count) {
				t.Fatalf("2610041 (强韧的灵魂精髓) 0:234 count=%d want=%d", got, 20-3*count)
			}
			if got := afterAcc.Slots["0:359"].Count; got != int64(50-10*count) {
				t.Fatalf("3262 (金色小晶块) 0:359 count=%d want=%d", got, 50-10*count)
			}
			if got := equipmentRecipeCompoundTestTotal(afterInv, beadID); got != int64(count) {
				t.Fatalf("bead %d count=%d want=%d", beadID, got, count)
			}

			// Verify post-ACK op13 list-0 refresh packet carries all updated counts.
			tail := rest
			for range currentSelectedItemListTypes {
				_, tail = splitGameServerUpperPacketWithHeader(t, tail, 16)
			}
			wantRefresh := map[uint32]uint64{
				uint32(cardID):  uint64(5 - count),
				uint32(beadID):  uint64(count),
				3167:            uint64(200 - 40*count),
				3227:            uint64(150 - 30*count),
				2610041:         uint64(20 - 3*count),
				3262:            uint64(50 - 10*count),
			}
			equipmentRecipeCompoundTestRefresh(t, rest[:len(rest)-len(tail)], wantRefresh)
		})
	}

	for _, tc := range []struct {
		name         string
		solventCount int64
		essenceCount int64
	}{
		{"short_soul_essence_2610041", 150, 2},
		{"short_magic_solvent_3227", 29, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repos, s, session := setupFixture(t, tc.solventCount, tc.essenceCount)
			beforeChar, _, _ := repos.Character.Load(ctx, "19")
			beforeInv, _, _ := repos.Inventory.Load(ctx, "19")
			beforeAcc, _, _ := repos.AccountInventory.Load(ctx, "account-1")

			body := make([]byte, 8)
			binary.LittleEndian.PutUint32(body, uint32(recipeID))
			binary.LittleEndian.PutUint16(body[4:], 1)
			binary.LittleEndian.PutUint16(body[6:], 75)
			if err := s.handleCurrentExpertJobCompound(session, body); err != nil {
				t.Fatal(err)
			}
			ack, trailing := splitGameServerUpperPacket(t, session.conn.(*bufferConn).write.Bytes())
			if len(trailing) != 0 || ack.Header.MsgID != 238 || len(ack.Body) < 2 || ack.Body[0] != 0 || ack.Body[1] != 21 {
				t.Fatalf("expected op238 insufficient-material failure (code=21), got header=%+v body=%x trailing=%d", ack.Header, ack.Body, len(trailing))
			}
			afterChar, _, _ := repos.Character.Load(ctx, "19")
			afterInv, _, _ := repos.Inventory.Load(ctx, "19")
			afterAcc, _, _ := repos.AccountInventory.Load(ctx, "account-1")
			if !reflect.DeepEqual(beforeChar, afterChar) || !reflect.DeepEqual(beforeInv, afterInv) || !reflect.DeepEqual(beforeAcc, afterAcc) {
				t.Fatal("rejected craft mutated character, inventory, or account warehouse")
			}
		})
	}
}
