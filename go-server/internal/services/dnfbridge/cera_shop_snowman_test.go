package dnfbridge

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/repository/memory"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func snowmanShopSource() bridgePVFSource {
	return bridgePVFSource{
		"etc/cerashop.etc":    "[item]\n105125 490703093 1 0 0 2888 `white` 2 0\n105124 490703094 1 0 0 2888 `red` 2 0\n[/item]\n[premium]\n[/premium]\n[creature]\n[/creature]\n[coin]\n[/coin]\n[material]\n[/material]\n[recoveryitem]\n[/recoveryitem]",
		"monster/monster.lst": "", "equipment/equipment.lst": "",
		"stackable/stackable.lst": "490703093 `white.stk`\n490703094 `red.stk`\n490703095 `gold.stk`",
		"stackable/white.stk":     "[stackable type]\n`[usable cera package]` 0",
		"stackable/red.stk":       "[stackable type]\n`[usable cera package]` 0",
		"stackable/gold.stk":      "[stackable type]\n`[booster]` 0",
	}
}

func TestCeraShopSnowmanCarts(t *testing.T) {
	catalog, err := newPVFCeraShopCatalog(snowmanShopSource())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		carts []string
		gold  int64
	}{
		{"two", []string{"WR"}, 0},
		{"red", []string{"RRR"}, 1},
		{"white", []string{"WWW"}, 1},
		{"two_white_one_red", []string{"WW", "R"}, 1},
		{"one_white_two_red", []string{"WRR"}, 1},
		{"six_at_once", []string{"RRRRRR"}, 2},
		{"six_split", []string{"WW", "RW", "RR"}, 2},
		{"nine", []string{"WRWRWRWRW"}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			g := memory.NewMemoryGroup()
			seedCeraShopPremiumCharacter(t, ctx, g, "19", 50000)
			seedCeraShopPremiumCharacter(t, ctx, g, "20", 50000)
			var units int64
			for i, cart := range tc.carts {
				// Reconnect on a different character on the same account between carts.
				service := newCeraShopPremiumTestService(g, catalog)
				conn := &bufferConn{}
				session := &gameSession{conn: conn, selectedCharacterID: uint16(19 + i%2)}
				body := []byte{0, 0, byte(len(cart)), 0}
				var ids []uint32
				for _, color := range cart {
					id := uint32(105125)
					if color == 'R' {
						id = 105124
					}
					ids = append(ids, id)
					body = append(body, currentCeraShopTestRequestBody(id)[4:]...)
				}
				if err := service.handleCurrentCeraShopPurchase(session, body); err != nil {
					t.Fatal(err)
				}
				packets := conn.write.Bytes()
				for _, id := range ids {
					units++
					ack, rest := splitGameServerUpperPacket(t, packets)
					packets = rest
					var bonuses []currentCeraShopBonusItem
					if units%3 == 0 {
						bonuses = []currentCeraShopBonusItem{{490703095, 1}}
					}
					want := buildCurrentCeraShopPurchaseSuccessBodyWithCount(id, 1, bonuses...)
					if ack.Header.MsgID != 64 || !bytes.Equal(ack.Body, want) {
						t.Fatalf("unit %d ACK = %x, want %x", units, ack.Body, want)
					}
				}
			}
			var gold, paid int64
			for _, char := range []string{"19", "20"} {
				inv, _, err := g.Inventory.Load(ctx, char)
				if err != nil {
					t.Fatal(err)
				}
				for _, slot := range inv.Slots {
					switch slot.ItemID {
					case 490703095:
						gold += slot.Count
					case 490703093, 490703094:
						paid += slot.Count
					}
				}
			}
			if gold != tc.gold || paid != units || loadCeraShopAccountCera(t, ctx, g, "account-1") != 50000-2888*units {
				t.Fatalf("paid=%d gold=%d want %d and %d", paid, gold, units, tc.gold)
			}
		})
	}
}

func TestCeraShopSnowmanFailedGrantPreservesWhiteProgress(t *testing.T) {
	ctx := context.Background()
	g := memory.NewMemoryGroup()
	seedCeraShopPremiumCharacter(t, ctx, g, "19", 20000)
	source := snowmanShopSource()
	delete(source, "stackable/gold.stk")
	broken, err := newPVFCeraShopCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	service := newCeraShopPremiumTestService(g, broken)
	session := &gameSession{selectedCharacterID: 19}
	whites := currentCeraShopPurchaseRequest{Items: []currentCeraShopPurchaseRequestItem{{CommodityID: 105125}, {CommodityID: 105125}}}
	if _, err := service.commitCurrentCeraShopPurchase(ctx, session, broken, whites); err != nil {
		t.Fatal(err)
	}
	before, _, err := g.Account.Load(ctx, "account-1")
	if err != nil || before.Metadata[snowmanCountKey] != "2" {
		t.Fatalf("white progress=%q err=%v", before.Metadata[snowmanCountKey], err)
	}
	items, _, err := g.Inventory.Load(ctx, "19")
	if err != nil {
		t.Fatal(err)
	}
	red := currentCeraShopPurchaseRequest{Items: []currentCeraShopPurchaseRequestItem{{CommodityID: 105124}}}
	if _, err := service.commitCurrentCeraShopPurchase(ctx, session, broken, red); err == nil {
		t.Fatal("purchase committed despite missing reward")
	}
	after, _, err := g.Account.Load(ctx, "account-1")
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("account changed after failed grant: %v", err)
	}
	afterItems, _, err := g.Inventory.Load(ctx, "19")
	if err != nil || !reflect.DeepEqual(items, afterItems) {
		t.Fatalf("inventory changed after failed grant: %v", err)
	}
	valid, err := newPVFCeraShopCatalog(snowmanShopSource())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.commitCurrentCeraShopPurchase(ctx, session, valid, red); err != nil {
		t.Fatal(err)
	}
	afterItems, _, err = g.Inventory.Load(ctx, "19")
	if err != nil {
		t.Fatal(err)
	}
	var gold int64
	for _, slot := range afterItems.Slots {
		if slot.ItemID == 490703095 {
			gold += slot.Count
		}
	}
	if gold != 1 || loadCeraShopAccountCera(t, ctx, g, "account-1") != 20000-3*2888 {
		t.Fatalf("retry did not settle three paid units with one reward: gold=%d", gold)
	}
}

func TestRealPVFCeraShopSnowmanGoldOpens(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("requires paired snowman PVF")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := newPVFCeraShopCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	g := memory.NewMemoryGroup()
	seedCeraShopPremiumCharacter(t, ctx, g, "19", 20000)
	service := currentBoosterTestService(catalog.items, g)
	clock := newFakeCurrentDungeonDeathTimerQueue()
	clock.now = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	service.gameplayTimers = clock
	service.ceraShopCatalog = catalog
	session := &gameSession{selectedCharacterID: 19}
	request := currentCeraShopPurchaseRequest{Items: []currentCeraShopPurchaseRequestItem{{CommodityID: 105125}, {CommodityID: 105124}, {CommodityID: 105124}}}
	if _, err := service.commitCurrentCeraShopPurchase(ctx, session, catalog, request); err != nil {
		t.Fatal(err)
	}
	inv, _, err := g.Inventory.Load(ctx, "19")
	if err != nil {
		t.Fatal(err)
	}
	goldSlot := -1
	for key, stack := range inv.Slots {
		if stack.ItemID == 490703095 && stack.Count == 1 {
			if _, err := fmt.Sscanf(key, "0:%d", &goldSlot); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if goldSlot < 0 {
		t.Fatal("earned gold box missing from main inventory")
	}
	def, err := resolveCurrentBoosterDefinition(catalog.items, 490703095, currentBoosterRequestRandom)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.commitCurrentBooster(ctx, session, catalog.items, def, currentBoosterOpenRequest{Kind: currentBoosterRequestRandom, SourceSlot: int16(goldSlot)})
	if err != nil {
		t.Fatal(err)
	}
	inv, _, err = g.Inventory.Load(ctx, "19")
	if err != nil {
		t.Fatal(err)
	}
	counts := map[int64]int64{}
	for _, stack := range inv.Slots {
		counts[stack.ItemID] += stack.Count
	}
	for _, id := range []int64{490703088, 490703096, 490703097} {
		if counts[id] != 1 {
			t.Fatalf("opened gold box: item %d count=%d", id, counts[id])
		}
	}
	if counts[490703095] != 0 {
		t.Fatal("gold source was not consumed")
	}
}
