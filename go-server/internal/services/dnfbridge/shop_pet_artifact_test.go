package dnfbridge

import (
	"context"
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
	mem "longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestCurrentCeraShopPetArtifactUsesPetBagAndRollsBackWhenFull(t *testing.T) {
	for _, full := range []bool{false, true} {
		cat := mustCurrentCeraShopTestCatalog(t)
		cat.items = mustCurrentBoosterTestCatalog(t)
		product := cat.products[100055]
		product.ItemID = 701
		product.Count = 1
		cat.products[100055] = product
		cat.bonusByCommodity = map[uint32][]currentCeraShopBonusItem{100055: {{ItemID: 600, Count: 2}}}
		ctx := context.Background()
		r := mem.NewMemoryGroup()
		seedCeraShopAccountCera(t, ctx, r, "account-pet-feed", 100)
		if e := r.Character.Save(ctx, repo.CharacterRecord{CharacterID: "23", AccountID: "account-pet-feed", Stats: map[string]int64{"cera": 100}}); e != nil {
			t.Fatal(e)
		}
		inv := repo.InventoryRecord{CharacterID: "23", Slots: map[string]repo.ItemStack{}}
		for i := 9; i <= 64; i++ {
			inv.Slots[fmt.Sprintf("0:%d", i)] = repo.ItemStack{ItemID: 1, Count: 1}
		}
		if full {
			for i := 140; i <= 188; i++ {
				inv.Slots[fmt.Sprintf("7:%d", i)] = repo.ItemStack{ItemID: 701, Count: 1}
			}
		}
		if e := r.Inventory.Save(ctx, inv); e != nil {
			t.Fatal(e)
		}
		s := &Service{options: options{accountID: "account-pet-feed"}, repositoryProvider: func() (repo.Group, bool) { return r, true }}
		req, e := parseCurrentCeraShopPurchaseRequest(currentCeraShopTestRequestBody(100055))
		if e != nil {
			t.Fatal(e)
		}
		res, e := s.commitCurrentCeraShopPurchase(ctx, &gameSession{selectedCharacterID: 23}, cat, req)
		bal := loadCeraShopAccountCera(t, ctx, r, "account-pet-feed")
		after, ok, err := r.Inventory.Load(ctx, "23")
		if !ok || err != nil {
			t.Fatal(err)
		}
		if full {
			if e == nil || bal != 100 || len(after.Slots) != 105 {
				t.Fatalf("rollback: balance=%d err=%v slots=%d", bal, e, len(after.Slots))
			}
			continue
		}
		var bonus int64
		for _, item := range after.Slots {
			if item.ItemID == 600 {
				bonus += item.Count
			}
		}
		if bonus != 2 {
			t.Fatalf("pet equipment purchase lost the commodity bonus: count=%d err=%v", bonus, e)
		}
		if e != nil || !res.PetInventoryChanged || bal != 80 || after.Slots["7:140"].ItemID != 701 || len(after.Slots["7:140"].RawEntry) == 0 || after.Slots["7:140"].Extra["amount_or_count"] != "0" {
			t.Fatalf("grant: balance=%d err=%v refresh=%v row=%+v", bal, e, res.PetInventoryChanged, after.Slots["7:140"])
		}
	}
}

func TestCurrentNPCShopPetArtifactPlacement(t *testing.T) {
	cat := mustCurrentBoosterTestCatalog(t)
	d, e := cat.ResolveItem(701)
	if e != nil || !currentPVFItemTargetContainer(d).PetArtifact {
		t.Fatal(e)
	}
	inv := &repo.InventoryRecord{Slots: map[string]repo.ItemStack{}}
	for i := 9; i <= 64; i++ {
		inv.Slots[fmt.Sprintf("0:%d", i)] = repo.ItemStack{ItemID: 1, Count: 1}
	}
	s := &Service{}
	if l := currentNPCShopProductList(d); l != 7 {
		t.Fatalf("shop routes pet artifact to list %d", l)
	}
	slots, e := s.grantCurrentNPCShopProduct(inv, d, 1)
	if e != nil || len(slots) != 1 || slots[0] != 140 || inv.Slots["7:140"].ItemID != 701 {
		t.Fatalf("pet artifact grant %v %v", slots, e)
	}
	stack := inv.Slots["7:140"]
	if stack.Count != 1 || stack.Extra["amount_or_count"] != "0" || len(stack.RawEntry) == 0 {
		t.Fatalf("missing artifact data: %+v", stack)
	}
	if _, err := s.grantCurrentNPCShopProduct(inv, d, 2); err == nil || len(inv.Slots) != 57 {
		t.Fatal("invalid equipment quantity modified inventory")
	}
	for i := 141; i <= 188; i++ {
		inv.Slots[fmt.Sprintf("7:%d", i)] = repo.ItemStack{ItemID: 701, Count: 1}
	}
	if _, e := s.grantCurrentNPCShopProduct(inv, d, 1); e == nil {
		t.Error("full pet bag accepted another artifact")
	}
}

func TestCurrentNPCShopPetArtifactRefreshAfterPayment(t *testing.T) {
	for _, material := range []bool{false, true} {
		price := "[price]\n1000\n[value]\n500\n"
		if material {
			price += "[need material]\n900 2\n"
		}
		source := bridgePVFSource{
			"monster/monster.lst": "", "stackable/stackable.lst": "",
			"equipment/equipment.lst":                    "701 `creature/artifact_red/reward.equ`\n",
			"itemshop/itemshop.lst":                      "1 `test_shop.shp`\n",
			"itemshop/test_shop.shp":                     "[NPC]\n326\n[item list]\n701\n[/item list]\n",
			"equipment/pricetable.tbl":                   "[rate]\n200 150 30\n[repair cost]\n0.08\n",
			"equipment/creature/artifact_red/reward.equ": "[equipment type]\n`[artifact red]` 15\n[attach type]\n`[trade]`\n" + price,
		}
		shop, err := newCurrentNPCShopCatalog(source)
		if err != nil {
			t.Fatal(err)
		}
		items, err := newPVFDungeonDropCatalog(source)
		if err != nil {
			t.Fatal(err)
		}
		r := mustCurrentNPCShopRepositories(t, 2000, map[string]repo.ItemStack{"0:76": {ItemID: 900, Count: 2}})
		c := &bufferConn{}
		service := currentNPCShopTestService(r, shop, items)
		session := &gameSession{conn: c, connID: "pet-artifact", selectedCharacterID: 19}
		if err := service.handleCurrentNPCShopBuy(session, currentNPCShopBuyTestBody(701, 1, 1, 326)); err != nil {
			t.Fatal(err)
		}
		ack, rest := splitGameServerUpperPacket(t, c.write.Bytes())
		if ack.Header.MsgID != 21 || ack.Body[0] != 1 {
			t.Fatalf("material=%v ack=%x", material, ack.Body)
		}
		wallet, rest := splitGameServerUpperPacket(t, rest)
		pets, rest := splitGameServerUpperPacket(t, rest)
		if wallet.Header.MsgID != 14 || wallet.Body[0] != 0 || pets.Header.MsgID != 13 || len(pets.Body) < 12 || pets.Body[3] != 7 || binary.LittleEndian.Uint16(pets.Body[4:6]) != 1 || binary.LittleEndian.Uint16(pets.Body[6:8]) != 140 || binary.LittleEndian.Uint32(pets.Body[8:12]) != 701 || len(rest) != 0 {
			t.Fatalf("wallet=%x pets=%x trailing=%d", wallet.Body, pets.Body, len(rest))
		}
		inv, ok, err := r.Inventory.Load(context.Background(), "19")
		if err != nil || !ok || inv.Slots["7:140"].ItemID != 701 || len(inv.Slots["7:140"].RawEntry) == 0 {
			t.Fatalf("inventory=%+v err=%v", inv, err)
		}
	}
}

func TestCurrentNPCShopPetArtifactKeepsGrantDeadline(t *testing.T) {
	d, err := mustCurrentBoosterTestCatalog(t).ResolveItem(701)
	if err != nil {
		t.Fatal(err)
	}
	d.DailyDeleteItem = true
	d.AttachType = "[sealing]"
	d, err = currentPVFItemDefinitionForGrantAt(d, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	inv := &repo.InventoryRecord{Slots: map[string]repo.ItemStack{}}
	if _, err = (&Service{}).grantCurrentNPCShopProduct(inv, d, 1); err != nil {
		t.Fatal(err)
	}
	stack := inv.Slots["7:140"]
	if !currentPVFDailyEquipmentGrantRecorded(stack, d) || !stack.ExpireAt.Equal(d.ExpirationDate) || stack.Extra["seal_flag"] != "1" {
		t.Fatalf("invalid pet equipment grant: deadline=%v metadata=%v", stack.ExpireAt, stack.Extra)
	}
	if len(stack.RawEntry) != currentItemListEntryWireSize || binary.LittleEndian.Uint32(stack.RawEntry[6:10]) != 0 {
		t.Fatal("pet gear must not carry a creature handle")
	}
}
