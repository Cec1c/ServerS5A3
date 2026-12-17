package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"reflect"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/inventory"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

type bindingTradeKind struct {
	name                         string
	list                         byte
	slot                         int16
	equipmentType, stackableType string
}

var bindingTradeKinds = []bindingTradeKind{
	{"consumable", 0, 65, "", "[waste]"},
	{"material", 0, 121, "", "[material]"},
	{"equipment", 0, 9, "[weapon]", ""},
	{"avatar", 1, 0, "[hat avatar]", ""},
	{"pet_artifact", 7, 140, "[artifact red]", ""},
}

func bindingTradeCatalog(t *testing.T, kind bindingTradeKind, attach string) *pvfDungeonDropCatalog {
	t.Helper()
	source := bridgePVFSource{"monster/monster.lst": "", "equipment/equipment.lst": "", "stackable/stackable.lst": ""}
	if kind.equipmentType != "" {
		source["equipment/equipment.lst"] = "1001 `binding_test.equ`\n"
		source["equipment/binding_test.equ"] = fmt.Sprintf("[equipment type] `%s`\n[attach type] `%s`\n", kind.equipmentType, attach)
	} else {
		source["stackable/stackable.lst"] = "1001 `binding_test.stk`\n"
		source["stackable/binding_test.stk"] = fmt.Sprintf("[stackable type] `%s`\n[attach type] `%s`\n[stack limit] 99\n", kind.stackableType, attach)
	}
	c, err := newPVFDungeonDropCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func bindingTradeFixture(t *testing.T, kind bindingTradeKind, attach string, stack repo.ItemStack) *onlineCrystalTradeFixture {
	t.Helper()
	f := newOnlineCrystalTradeFixture(t, nil)
	f.service.pvfItemCatalog = bindingTradeCatalog(t, kind, attach)
	if err := f.repositories.Inventory.Save(context.Background(), repo.InventoryRecord{CharacterID: "1", Slots: map[string]repo.ItemStack{fmt.Sprintf("%d:%d", kind.list, kind.slot): stack}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1", "5"} {
		r, _, _ := f.repositories.Character.Load(context.Background(), id)
		r.Stats = map[string]int64{"gold": 5000}
		if err := f.repositories.Character.Save(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func bindingTradeOffer(t *testing.T, f *onlineCrystalTradeFixture, kind bindingTradeKind) bool {
	t.Helper()
	f.offerConn.write.Reset()
	f.peerConn.write.Reset()
	request := buildOnlineItemTradeMoveRequest(kind.list, kind.slot, 0, 1, currentItemTradeListType, 0)
	handled, err := f.service.handleAlignedGameCommand(f.offerer, byte(dnfenum.GameCmdCommand), currentItemTradeMoveMsg, request)
	if !handled || err != nil {
		t.Fatalf("offer=%t %v", handled, err)
	}
	packet, _ := splitGameServerUpperPacket(t, f.offerConn.write.Bytes())
	accepted := len(f.service.currentOnlineItemTrade(1).offers[1]) == 1
	if !accepted && !bytes.Equal(packet.Body, []byte{0, 1}) {
		t.Fatalf("failure wire=%x", packet.Body)
	}
	return accepted
}

func bindingTradeConfirm(t *testing.T, f *onlineCrystalTradeFixture) {
	t.Helper()
	for _, state := range []byte{currentItemTradeAddRequest, currentItemTradeReady} {
		for _, session := range []*gameSession{f.offerer, f.peer} {
			handled, err := f.service.handleAlignedGameCommand(session, byte(dnfenum.GameCmdCommand), currentItemTradeReadyMsg, []byte{state})
			if !handled || err != nil {
				t.Fatalf("confirm=%t %v", handled, err)
			}
		}
	}
	if f.service.currentOnlineItemTrade(1) != nil || f.service.currentOnlineItemTrade(5) != nil {
		t.Fatal("terminal state not cleared")
	}
}

type bindingTradeAssets struct {
	bags       []repo.InventoryRecord
	characters []repo.CharacterRecord
	accounts   []repo.AccountInventoryRecord
}

func bindingTradeSnapshot(t *testing.T, f *onlineCrystalTradeFixture) bindingTradeAssets {
	t.Helper()
	ctx := context.Background()
	var result bindingTradeAssets
	for _, id := range []string{"1", "5"} {
		b, _, err := f.repositories.Inventory.Load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		c, _, err := f.repositories.Character.Load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		result.bags = append(result.bags, b)
		result.characters = append(result.characters, c)
	}
	for _, id := range []string{"a", "b"} {
		a, _, err := f.repositories.AccountInventory.Load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		result.accounts = append(result.accounts, a)
	}
	return result
}

func TestOnlineBindingRestrictionsAtOfferAndAtomicCommit(t *testing.T) {
	for _, kind := range bindingTradeKinds {
		for _, rule := range []string{"account", "trade", "trade delete", "sealing trade", "empty", "unsealed", "locked", "restricted", "first_equip", "seal_removed", "expired", "raw_expired", "instance_account", "instance_trade", "quest", "pet_body", "resolver_missing"} {
			if rule == "unsealed" && kind.equipmentType == "" {
				continue
			}
			for _, atCommit := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/commit=%t", kind.name, rule, atCommit), func(t *testing.T) {
					stack := repo.ItemStack{ItemID: 1001, Count: 1, Extra: map[string]string{}}
					f := bindingTradeFixture(t, kind, "[free]", stack)
					if atCommit && !bindingTradeOffer(t, f, kind) {
						t.Fatal("legal preview rejected")
					}
					blockedKind := kind
					attach := "[free]"
					switch rule {
					case "account", "trade", "trade delete", "sealing trade":
						attach = "[" + rule + "]"
					case "empty":
						attach = ""
					case "unsealed":
						attach = "[sealing]"
						stack.Extra["seal_flag"] = "0"
					case "locked":
						stack.Extra["equipment_lock_state"] = "1"
					case "restricted":
						stack.Extra["trade_restriction"] = "1"
					case "first_equip":
						stack.Extra["trade_locked_by_first_equip"] = "true"
					case "seal_removed":
						stack.Extra["seal_removed_by_first_equip"] = "1"
					case "expired":
						stack.ExpireAt = time.Unix(1600000000, 0)
					case "raw_expired":
						stack.RawEntry = make([]byte, 119)
						binary.LittleEndian.PutUint32(stack.RawEntry[0x38:0x3c], 1600000000)
					case "instance_account":
						stack.Extra["attach_type"] = "account"
					case "instance_trade":
						stack.Extra["attach_type"] = "trade"
					case "quest":
						blockedKind.equipmentType = ""
						blockedKind.stackableType = "[quest]"
					case "pet_body":
						blockedKind.equipmentType = "[creature]"
					}
					f.service.pvfItemCatalog = bindingTradeCatalog(t, blockedKind, attach)
					if rule == "resolver_missing" {
						f.service.pvfItemCatalog = nil
					}
					if err := f.repositories.Inventory.Save(context.Background(), repo.InventoryRecord{CharacterID: "1", Slots: map[string]repo.ItemStack{fmt.Sprintf("%d:%d", kind.list, kind.slot): stack}}); err != nil {
						t.Fatal(err)
					}
					before := bindingTradeSnapshot(t, f)
					if atCommit {
						bindingTradeConfirm(t, f)
					} else if bindingTradeOffer(t, f, kind) {
						t.Fatal("restricted preview admitted")
					}
					if after := bindingTradeSnapshot(t, f); !reflect.DeepEqual(before, after) {
						t.Fatalf("rejected trade changed assets: before=%+v after=%+v", before, after)
					}
				})
			}
		}
	}
}

func TestOnlineBindingAllowedTransfersComplete(t *testing.T) {
	for _, kind := range bindingTradeKinds {
		for _, sealed := range []bool{false, true} {
			if sealed && kind.equipmentType == "" {
				continue
			}
			t.Run(fmt.Sprintf("%s/sealed=%t", kind.name, sealed), func(t *testing.T) {
				stack := repo.ItemStack{ItemID: 1001, Count: 1}
				attach := "[free]"
				if sealed {
					attach = "[sealing]"
					stack.Bind = true
					stack.Extra = map[string]string{"seal_flag": "1"}
				}
				f := bindingTradeFixture(t, kind, attach, stack)
				if !bindingTradeOffer(t, f, kind) {
					t.Fatal("legal offer rejected")
				}
				bindingTradeConfirm(t, f)
				a, _, _ := f.repositories.Inventory.Load(context.Background(), "1")
				b, _, _ := f.repositories.Inventory.Load(context.Background(), "5")
				if len(a.Slots) != 0 {
					t.Fatal("source retained", a.Slots)
				}
				var count int64
				for _, s := range b.Slots {
					if s.ItemID == 1001 {
						count += s.Count
						if s.Bind != stack.Bind {
							t.Fatal("binding changed")
						}
					}
				}
				if count != 1 {
					t.Fatal("receiver count", count)
				}
			})
		}
	}
}

func TestOnlineSharedCrystalRechecksPVFAndInstanceAtCommit(t *testing.T) {
	for _, rule := range []string{"pvf_account", "instance_account", "locked"} {
		t.Run(rule, func(t *testing.T) {
			f := newOnlineCrystalTradeFixture(t, nil)
			var before bindingTradeAssets
			offerAndConfirmOnlineCrystal(t, f, 358, func() {
				if rule == "pvf_account" {
					c, err := newPVFDungeonDropCatalog(bridgePVFSource{"monster/monster.lst": "", "equipment/equipment.lst": "", "stackable/stackable.lst": "3037 `crystal.stk`\n", "stackable/crystal.stk": "[stackable type] `[material]`\n[attach type] `[account]`\n"})
					if err != nil {
						t.Fatal(err)
					}
					f.service.pvfItemCatalog = c
				} else {
					a, _, _ := f.repositories.AccountInventory.Load(context.Background(), "a")
					s := a.Slots["0:358"]
					s.Extra = map[string]string{"attach_type": "account"}
					if rule == "locked" {
						s.Extra = map[string]string{"equipment_lock_state": "1"}
					}
					a.Slots["0:358"] = s
					if err := f.repositories.AccountInventory.Save(context.Background(), a); err != nil {
						t.Fatal(err)
					}
				}
				before = bindingTradeSnapshot(t, f)
			})
			if after := bindingTradeSnapshot(t, f); !reflect.DeepEqual(before, after) {
				t.Fatal("rejected shared commit mutated assets")
			}
		})
	}
}

func TestOnlineBindingRejectsIllegalSources(t *testing.T) {
	for _, source := range []struct {
		list byte
		slot int16
	}{{0, 0}, {0, 177}, {0, 232}, {0, 358}, {1, 501}, {7, 0}, {7, 139}, {2, 0}, {12, 0}} {
		t.Run(fmt.Sprintf("%d:%d", source.list, source.slot), func(t *testing.T) {
			kind := bindingTradeKinds[0]
			kind.list, kind.slot = source.list, source.slot
			f := bindingTradeFixture(t, kind, "[free]", repo.ItemStack{ItemID: 1001, Count: 1})
			before := bindingTradeSnapshot(t, f)
			// Wire 0:0 is the gold pseudo-row. Check the item-only entrypoint
			// for that source; the wire currency path must remain available.
			if source.list == 0 && source.slot == 0 {
				f.offerConn.write.Reset()
				if err := f.service.addOnlineItemTradeOffer(f.offerer, inventory.MoveItemspaceRequest{SourceListType: 0, SourceSlotIndex: 0, MoveCount: 1, DestinationListType: currentItemTradeListType}); err != nil {
					t.Fatal(err)
				}
				packet, _ := splitGameServerUpperPacket(t, f.offerConn.write.Bytes())
				if !bytes.Equal(packet.Body, []byte{0, 1}) {
					t.Fatalf("item source accepted: %x", packet.Body)
				}
			} else if bindingTradeOffer(t, f, kind) {
				t.Fatal("illegal source admitted")
			}
			if !reflect.DeepEqual(before, bindingTradeSnapshot(t, f)) {
				t.Fatal("rejected source mutated assets")
			}
		})
	}
}
