package dnfbridge

import (
	"context"
	"encoding/binary"
	"reflect"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestAuctionBindingRestrictionsRejectBeforeEscrow(t *testing.T) {
	for _, scenario := range []string{"trade_restriction", "trade_locked_by_first_equip", "seal_removed_by_first_equip", "instance_account", "instance_trade", "instance_unknown", "locked", "expired_raw", "bind_only_sealing", "sealed"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			stack := repo.ItemStack{ItemID: 1001, Count: 1, Extra: map[string]string{}}
			kind := bindingTradeKinds[2]
			attach := "[free]"
			switch scenario {
			case "trade_restriction", "trade_locked_by_first_equip", "seal_removed_by_first_equip":
				stack.Extra[scenario] = "1"
			case "instance_account":
				stack.Extra["attach_type"] = "account"
			case "instance_trade":
				stack.Extra["attach_type"] = "trade"
			case "instance_unknown":
				stack.Extra["attach_type"] = "unknown"
			case "locked":
				stack.Extra["equipment_lock_state"] = "1"
			case "expired_raw":
				stack.RawEntry = make([]byte, 119)
				binary.LittleEndian.PutUint32(stack.RawEntry[0x38:0x3c], uint32(time.Now().Add(-time.Hour).Unix()))
			case "bind_only_sealing":
				attach = "[sealing]"
				stack.Bind = true
			case "sealed":
				attach = "[sealing]"
				stack.Bind = true
				stack.Extra["seal_flag"] = "1"
			}
			g := memory.NewMemoryGroup()
			seedCurrentAuctionBridgeCharacter(t, ctx, g, "10", "seller", "Seller", 20000, map[string]repo.ItemStack{"0:9": stack})
			before, _, err := g.Inventory.Load(ctx, "10")
			if err != nil {
				t.Fatal(err)
			}
			s := &Service{pvfItemCatalog: bindingTradeCatalog(t, kind, attach), options: options{gameUpperHeader: gameUpperHeaderChannel13, gameUpperBodyCodec: gameUpperBodyCodecPlain}, repositoryProvider: func() (repo.Group, bool) { return g, true }}
			seedAuctionSequenceForBridge(t, s, 100)
			conn := &bufferConn{}
			session := &gameSession{conn: conn, selectedCharacterID: 10, accountID: "seller"}
			if err := s.registerCurrentAuctionItemLocked(session, buildCurrentAuctionRegisterRequestForTest(9, 1001, 1, -1, 100, 100, 24)); err != nil {
				t.Fatal(err)
			}
			ack, _ := splitGameServerUpperPacket(t, conn.write.Bytes())
			bag, _, _ := g.Inventory.Load(ctx, "10")
			character, _, _ := g.Character.Load(ctx, "10")
			if scenario == "sealed" {
				if ack.Body[0] != 1 || len(bag.Slots) != 0 || character.Stats["gold"] != 10000 {
					t.Fatal("sealed item failed escrow", ack.Body, bag, character.Stats["gold"])
				}
			} else {
				if ack.Body[0] != 0 || !reflect.DeepEqual(bag, before) || character.Stats["gold"] != 20000 {
					t.Fatal("rejected auction mutated assets", ack.Body, bag, character.Stats["gold"])
				}
			}
		})
	}
}
