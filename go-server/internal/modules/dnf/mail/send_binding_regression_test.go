package mail

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/itemtransfer"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

type bindingMailCase struct {
	name             string
	list             uint8
	slot             int16
	stack            repo.ItemStack
	resolution       alignedcmd.MailboxItemResolution
	sameOnly, reject bool
}

func bindingMailFixture(t *testing.T, tc bindingMailCase, senderAccount, recipientAccount string) (repo.Group, alignedcmd.MailboxItemResolver, []SendAttachment) {
	t.Helper()
	g := memory.NewMemoryGroup()
	mustSaveCharacter(t, g, repo.CharacterRecord{CharacterID: "77", AccountID: senderAccount, Name: "sender", Stats: map[string]int64{"gold": 50000}})
	mustSaveCharacter(t, g, repo.CharacterRecord{CharacterID: "88", AccountID: recipientAccount, Name: "receiver", Slot: 1})
	if err := g.Inventory.Save(context.Background(), repo.InventoryRecord{CharacterID: "77", Slots: map[string]repo.ItemStack{
		fmt.Sprintf("%d:%d", tc.list, tc.slot): tc.stack,
		"0:66":                                 {ItemID: 1002, Count: 5},
	}}); err != nil {
		t.Fatal(err)
	}
	resolver := func(id uint32) (alignedcmd.MailboxItemResolution, error) {
		if id == 1002 {
			return alignedcmd.MailboxItemResolution{AttachType: "[free]", Kind: "stackable", SlotStart: 65, SlotEnd: 120, StackLimit: 99}, nil
		}
		return tc.resolution, nil
	}
	return g, resolver, []SendAttachment{{ListType: tc.list, SlotIndex: uint16(tc.slot), ItemID: uint32(tc.stack.ItemID), Count: 1}}
}

func bindingMailCases() []bindingMailCase {
	base := bindingMailCase{name: "free_consumable", slot: 65, stack: repo.ItemStack{ItemID: 1001, Count: 1}, resolution: alignedcmd.MailboxItemResolution{AttachType: "[free]", Kind: "stackable", SlotStart: 65, SlotEnd: 120, StackLimit: 99}}
	cases := []bindingMailCase{base}
	add := func(name string, reject bool, edit func(*bindingMailCase)) {
		c := base
		c.name = name
		c.reject = reject
		c.stack.Extra = map[string]string{}
		edit(&c)
		cases = append(cases, c)
	}
	for _, family := range []struct {
		name      string
		list      uint8
		slot      int16
		equipment bool
	}{
		{"consumable", 0, 65, false}, {"material", 0, 121, false}, {"equipment", 0, 9, true}, {"avatar", 1, 0, true}, {"pet_artifact", 7, 140, true}, {"emblem", 0, 289, false},
	} {
		for _, attach := range []string{"[free]", "[account]"} {
			add(family.name+attach, false, func(c *bindingMailCase) {
				c.list, c.slot = family.list, family.slot
				c.resolution.TargetListType = family.list
				c.resolution.SlotStart = family.slot
				c.resolution.SlotEnd = family.slot + 5
				c.resolution.AttachType = attach
				c.sameOnly = attach == "[account]"
				c.stack.Bind = c.sameOnly
				if family.equipment {
					c.resolution.Kind = "equipment"
					c.resolution.StackLimit = 1
				}
			})
		}
	}
	for _, attach := range []string{"[trade]", "[trade delete]", "[sealing trade]", "[untradable]", "", "unknown"} {
		add("forbidden_"+attach, true, func(c *bindingMailCase) { c.resolution.AttachType = attach })
	}
	for _, seal := range []string{"1", "0", "bind_only", "first_equip", "raw", "explicit_zero_over_raw"} {
		add("sealing_"+seal, seal != "1" && seal != "raw", func(c *bindingMailCase) {
			c.slot = 9
			c.resolution.Kind = "equipment"
			c.resolution.AttachType = "[sealing]"
			c.resolution.StackLimit = 1
			c.stack.Bind = true
			if seal == "1" || seal == "0" {
				c.stack.Extra["seal_flag"] = seal
			}
			if seal == "first_equip" {
				c.stack.Extra["seal_flag"] = "1"
				c.stack.Extra["trade_locked_by_first_equip"] = "1"
			}
			if seal == "raw" || seal == "explicit_zero_over_raw" {
				c.stack.RawEntry = make([]byte, 119)
				c.stack.RawEntry[13] = 1
			}
			if seal == "explicit_zero_over_raw" {
				c.stack.Extra["seal_flag"] = "0"
			}
		})
	}
	for _, key := range []string{"equipment_lock_state", "trade_restriction", "trade_locked_by_first_equip", "seal_removed_by_first_equip"} {
		add(key, true, func(c *bindingMailCase) { c.stack.Extra[key] = "1" })
	}
	for _, field := range []string{"ExpireAt", "expire_unix", "expire_time", "RawEntry"} {
		add("expired_"+field, true, func(c *bindingMailCase) {
			past := time.Unix(1600000000, 0)
			switch field {
			case "ExpireAt":
				c.stack.ExpireAt = past
			case "RawEntry":
				c.stack.RawEntry = make([]byte, 119)
				binary.LittleEndian.PutUint32(c.stack.RawEntry[0x38:0x3c], uint32(past.Unix()))
			default:
				c.stack.Extra[field] = strconv.FormatInt(past.Unix(), 10)
			}
		})
	}
	add("bound_free_stackable", true, func(c *bindingMailCase) { c.stack.Bind = true })
	add("bound_free_equipment_without_seal", true, func(c *bindingMailCase) { c.stack.Bind = true; c.resolution.Kind = "equipment" })
	add("bound_free_equipment_sealed", false, func(c *bindingMailCase) {
		c.stack.Bind = true
		c.resolution.Kind = "equipment"
		c.stack.Extra["seal_flag"] = "1"
	})
	add("instance_account", false, func(c *bindingMailCase) { c.stack.Extra["attach_type"] = "account"; c.sameOnly = true })
	add("template_account_instance_free", false, func(c *bindingMailCase) {
		c.resolution.AttachType = "[account]"
		c.stack.Extra["attach_type"] = "free"
		c.sameOnly = true
	})
	add("template_trade_instance_free", true, func(c *bindingMailCase) { c.resolution.AttachType = "[trade]"; c.stack.Extra["attach_type"] = "free" })
	add("instance_unknown", true, func(c *bindingMailCase) { c.stack.Extra["attach_type"] = "invalid" })
	add("quest", true, func(c *bindingMailCase) { c.resolution.StackableType = "[quest]" })
	add("pet_body", true, func(c *bindingMailCase) { c.resolution.PetBody = true })
	for _, content := range []string{" [MAIL] ", "post"} {
		add("impossible_"+content, true, func(c *bindingMailCase) { c.resolution.ImpossibleContents = []string{"dungeon", content} })
	}
	add("equipment_count_two", true, func(c *bindingMailCase) { c.resolution.Kind = "equipment"; c.stack.Count = 2 })
	for _, source := range []struct {
		list uint8
		slot int16
	}{{0, 0}, {0, 2}, {0, 177}, {0, 232}, {0, 354}, {0, 358}, {0, 365}, {0, 366}, {1, -1}, {1, 501}, {2, 0}, {12, 0}, {7, 0}, {7, 139}, {42, 65}} {
		add(fmt.Sprintf("source_%d_%d", source.list, source.slot), true, func(c *bindingMailCase) { c.list, c.slot = source.list, source.slot })
	}
	return cases
}

// Exercise both wire entrypoints, including a legal first row in
// every multi-mail request. A later rejection must roll back every asset.
func TestMailboxBindingWireMatrixAndAtomicRollback(t *testing.T) {
	for _, tc := range bindingMailCases() {
		for _, same := range []bool{false, true} {
			for _, multi := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/same=%t/multi=%t", tc.name, same, multi), func(t *testing.T) {
					ctx := context.Background()
					account := "b"
					if same {
						account = "a"
					}
					g, resolver, attachments := bindingMailFixture(t, tc, "a", account)
					op := dnfenum.CmdPacketMailboxSend
					if multi {
						op = dnfenum.CmdPacketMultiMailboxSend
						attachments = append([]SendAttachment{{ListType: 0, SlotIndex: 66, ItemID: 1002, Count: 2}}, attachments...)
					}
					before, _, _ := g.Inventory.Load(ctx, "77")
					result, err := NewHandler().Handle(ctx, alignedcmd.Request{Opcode: uint16(op), SelectedCharacterID: 77, Repositories: g, MailboxItemResolver: resolver, Body: currentSendBody("receiver", 100, attachments, "binding regression", 0, false, multi)})
					if err != nil {
						t.Fatal(err)
					}
					if tc.reject || tc.sameOnly && !same {
						assertOneMailboxResponse(t, result, op, []byte{0, 7})
						assertBindingMailUnchanged(t, g, before)
						return
					}
					assertOneMailboxResponse(t, result, op, []byte{1})
					after, _, _ := g.Inventory.Load(ctx, "77")
					if _, ok := after.Slots[fmt.Sprintf("%d:%d", tc.list, tc.slot)]; ok {
						t.Fatal("source not debited")
					}
					postage, e := currentMailboxPostage(100, len(attachments), 0)
					if e != nil {
						t.Fatal(e)
					}
					sender, _, _ := g.Character.Load(ctx, "77")
					if sender.Stats["gold"] != 50000-100-postage {
						t.Fatalf("gold/postage=%d", sender.Stats["gold"])
					}
					owner := NewOwner(g, resolver)
					if _, e := owner.Claim(ctx, "88", ExtractRequest{MailIDs: []uint32{1}}); e != nil {
						t.Fatalf("claim: %v", e)
					}
					bag, _, _ := g.Inventory.Load(ctx, "88")
					counts := map[int64]int64{}
					for _, stack := range bag.Slots {
						counts[stack.ItemID] += stack.Count
					}
					if counts[tc.stack.ItemID] != 1 || multi && counts[1002] != 2 {
						t.Fatalf("claim counts=%v", counts)
					}
				})
			}
		}
	}
}

func assertBindingMailUnchanged(t *testing.T, g repo.Group, before repo.InventoryRecord) {
	t.Helper()
	ctx := context.Background()
	after, _, err := g.Inventory.Load(ctx, "77")
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("inventory mutated: %v", err)
	}
	sender, _, err := g.Character.Load(ctx, "77")
	if err != nil || sender.Stats["gold"] != 50000 {
		t.Fatalf("gold mutated: %+v %v", sender, err)
	}
	box, _, err := g.Mailbox.Load(ctx, "88")
	if err != nil || len(box.Mails) != 0 {
		t.Fatalf("mail added: %+v %v", box, err)
	}
}

type bindingMailUOWHook struct {
	repo.MailboxAssetUnitOfWork
	before func()
}

func (h bindingMailUOWHook) WithinMailboxAssets(ctx context.Context, a, b string, apply func(repo.CharacterRepository, repo.InventoryRepository, repo.MailboxRepository) error) error {
	h.before()
	return h.MailboxAssetUnitOfWork.WithinMailboxAssets(ctx, a, b, apply)
}

func TestMailboxBindingIdentityAndResolverFailClosed(t *testing.T) {
	for _, scenario := range []string{"sender_empty", "recipient_empty", "ambiguous", "cached_ambiguous", "identity_unavailable", "cached_identity_unavailable", "recipient_changed", "recipient_deleted", "recipient_empty_at_commit", "resolver_nil", "resolver_error", "duplicate_overdraw"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			tc := bindingMailCases()[0]
			tc.resolution.AttachType = "[account]"
			sa, ra := "a", "a"
			if scenario == "sender_empty" {
				sa = " "
			}
			if scenario == "recipient_empty" {
				ra = " "
			}
			g, resolver, attachments := bindingMailFixture(t, tc, sa, ra)
			if scenario == "ambiguous" || scenario == "cached_ambiguous" {
				mustSaveCharacter(t, g, repo.CharacterRecord{CharacterID: "99", AccountID: "other", Name: "RECEIVER"})
			}
			if scenario == "identity_unavailable" || scenario == "cached_identity_unavailable" {
				g.Character = bindingMailNoIdentity{g.Character}
			}
			if scenario == "cached_ambiguous" || scenario == "cached_identity_unavailable" {
				g.Character = repo.NewRedisCachedCharacterRepository(g.Character, nil, repo.RedisCacheOptions{})
			}
			if scenario == "recipient_changed" || scenario == "recipient_deleted" || scenario == "recipient_empty_at_commit" {
				g.MailboxAssets = bindingMailUOWHook{MailboxAssetUnitOfWork: g.MailboxAssets, before: func() {
					r, _, _ := g.Character.Load(ctx, "88")
					if scenario == "recipient_deleted" {
						r.Stats = map[string]int64{"delete_flag": 1}
					} else if scenario == "recipient_empty_at_commit" {
						r.AccountID = " "
					} else {
						r.AccountID = "other"
					}
					mustSaveCharacter(t, g, r)
				}}
			}
			if scenario == "resolver_nil" {
				resolver = nil
			}
			if scenario == "resolver_error" {
				resolver = func(uint32) (alignedcmd.MailboxItemResolution, error) {
					return alignedcmd.MailboxItemResolution{}, errors.New("PVF unavailable")
				}
			}
			if scenario == "duplicate_overdraw" {
				attachments = append(attachments, attachments[0])
			}
			before, _, _ := g.Inventory.Load(ctx, "77")
			_, err := NewOwner(g, resolver).Send(ctx, "77", SendRequest{RecipientName: "receiver", Attachments: attachments})
			if !errors.Is(err, ErrMailboxAssetMismatch) || mailboxErrorCode(err) != 7 {
				t.Fatalf("error=%v", err)
			}
			assertBindingMailUnchanged(t, g, before)
		})
	}
}

type bindingMailNoIdentity struct{ repo.CharacterRepository }

func TestMailboxBindingCachedUniqueRecipientSucceeds(t *testing.T) {
	g, resolver, attachments := bindingMailFixture(t, bindingMailCases()[0], "a", "a")
	g.Character = repo.NewRedisCachedCharacterRepository(g.Character, nil, repo.RedisCacheOptions{})
	if _, err := NewOwner(g, resolver).Send(context.Background(), "77", SendRequest{RecipientName: "receiver", Attachments: attachments}); err != nil {
		t.Fatal(err)
	}
}

type bindingMailLoadObserver struct {
	repo.CharacterRepository
	ids *[]string
}

func (r bindingMailLoadObserver) Load(ctx context.Context, id string) (repo.CharacterRecord, bool, error) {
	*r.ids = append(*r.ids, id)
	return r.CharacterRepository.Load(ctx, id)
}

type bindingMailOrderedUOW struct {
	repo.MailboxAssetUnitOfWork
	ids *[]string
}

func (u bindingMailOrderedUOW) WithinMailboxAssets(ctx context.Context, a, b string, apply func(repo.CharacterRepository, repo.InventoryRepository, repo.MailboxRepository) error) error {
	return u.MailboxAssetUnitOfWork.WithinMailboxAssets(ctx, a, b, func(c repo.CharacterRepository, i repo.InventoryRepository, m repo.MailboxRepository) error {
		return apply(bindingMailLoadObserver{c, u.ids}, i, m)
	})
}

func TestMailboxSendLocksCharacterRowsInLexicalOrder(t *testing.T) {
	for _, sender := range []string{"77", "88"} {
		t.Run(sender, func(t *testing.T) {
			g, resolver, attachments := bindingMailFixture(t, bindingMailCases()[0], "a", "a")
			name := "receiver"
			if sender == "88" {
				name = "sender"
			}
			var ids []string
			g.MailboxAssets = bindingMailOrderedUOW{g.MailboxAssets, &ids}
			_, _ = NewOwner(g, resolver).Send(context.Background(), sender, SendRequest{RecipientName: name, Attachments: attachments})
			if len(ids) < 2 || !reflect.DeepEqual(ids[:2], []string{"77", "88"}) {
				t.Fatalf("character read order=%v", ids)
			}
		})
	}
}

func TestMailboxClaimPreservesStackRestrictions(t *testing.T) {
	account := map[string]string{"attach_type": "account"}
	for _, test := range []struct {
		name, template            string
		existing, incoming        map[string]string
		wantTotal, wantRestricted int64
		wantStacks                int
	}{
		{"empty", "[free]", nil, account, 1, 1, 1},
		{"plain", "[free]", nil, account, 3, 1, 2},
		{"account", "[free]", account, account, 3, 3, 1},
		{"template_account", "[account]", nil, nil, 3, 3, 1},
		{"reverse", "[free]", account, nil, 3, 2, 2},
		{"account_alias", "[free]", account, map[string]string{"attach_type": "[account]"}, 3, 3, 1},
		{"plain_merge", "[free]", nil, nil, 3, 0, 1},
		{"trade_restriction", "[free]", map[string]string{"trade_restriction": "1"}, nil, 3, 2, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			tc := bindingMailCases()[0]
			tc.stack.Extra = test.incoming
			tc.resolution.AttachType = test.template
			g, resolve, attachments := bindingMailFixture(t, tc, "a", "a")
			if test.wantTotal > 1 {
				bag := repo.InventoryRecord{CharacterID: "88", Slots: map[string]repo.ItemStack{
					"0:65": {ItemID: tc.stack.ItemID, Count: 2, Extra: test.existing},
				}}
				if err := g.Inventory.Save(ctx, bag); err != nil {
					t.Fatal(err)
				}
			}
			owner := NewOwner(g, resolve)
			if _, err := owner.Send(ctx, "77", SendRequest{RecipientName: "receiver", Attachments: attachments}); err != nil {
				t.Fatal(err)
			}
			if _, err := owner.Claim(ctx, "88", ExtractRequest{MailIDs: []uint32{1}}); err != nil {
				t.Fatal(err)
			}
			sender, found, err := g.Inventory.Load(ctx, "77")
			if err != nil || !found {
				t.Fatalf("sender inventory found=%t err=%v", found, err)
			}
			if _, ok := sender.Slots["0:65"]; ok {
				t.Fatal("sender retained the attachment")
			}
			bag, found, err := g.Inventory.Load(ctx, "88")
			if err != nil || !found {
				t.Fatalf("recipient inventory found=%t err=%v", found, err)
			}
			var total, restricted int64
			for _, stack := range bag.Slots {
				if stack.ItemID != tc.stack.ItemID {
					t.Fatalf("unexpected item: %+v", stack)
				}
				total += stack.Count
				if !itemtransfer.BindingAllowed(test.template, stack, false, false, true) || itemtransfer.Restricted(stack, time.Now()) {
					restricted += stack.Count
				}
			}
			if total != test.wantTotal || restricted != test.wantRestricted || len(bag.Slots) != test.wantStacks {
				t.Fatalf("total=%d restricted=%d stacks=%d, want %d/%d/%d: %+v", total, restricted, len(bag.Slots), test.wantTotal, test.wantRestricted, test.wantStacks, bag.Slots)
			}
		})
	}
}

func TestMailboxClaimIncompatibleStackFullBagRollback(t *testing.T) {
	account := map[string]string{"attach_type": "account"}
	for _, test := range []struct {
		name               string
		existing, incoming map[string]string
	}{
		{"plain", nil, account},
		{"reverse", account, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			tc := bindingMailCases()[0]
			tc.stack.Extra = test.incoming
			g, resolve, attachments := bindingMailFixture(t, tc, "a", "a")
			slots := map[string]repo.ItemStack{"0:65": {ItemID: tc.stack.ItemID, Count: 2, Extra: test.existing}}
			for slot := tc.resolution.SlotStart + 1; slot <= tc.resolution.SlotEnd; slot++ {
				slots[fmt.Sprintf("0:%d", slot)] = repo.ItemStack{ItemID: 1002, Count: 99}
			}
			if err := g.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: "88", Slots: slots}); err != nil {
				t.Fatal(err)
			}
			owner := NewOwner(g, resolve)
			if _, err := owner.Send(ctx, "77", SendRequest{RecipientName: "receiver", Attachments: attachments}); err != nil {
				t.Fatal(err)
			}
			before, found, err := g.Inventory.Load(ctx, "88")
			if err != nil || !found {
				t.Fatalf("inventory found=%t err=%v", found, err)
			}
			mail, found, err := g.Mailbox.Load(ctx, "88")
			if err != nil || !found || len(mail.Mails) != 1 {
				t.Fatalf("mailbox=%+v err=%v", mail, err)
			}
			req := ExtractRequest{MailIDs: []uint32{1}}
			if _, err := owner.Claim(ctx, "88", req); !errors.Is(err, ErrMailboxInventoryFull) {
				t.Fatalf("claim error=%v", err)
			}
			after, found, err := g.Inventory.Load(ctx, "88")
			if err != nil || !found || !reflect.DeepEqual(before, after) {
				t.Fatalf("inventory changed on failed claim: %v", err)
			}
			remaining, found, err := g.Mailbox.Load(ctx, "88")
			if err != nil || !found || !reflect.DeepEqual(mail, remaining) {
				t.Fatalf("mailbox changed on failed claim: %v", err)
			}

			delete(after.Slots, "0:66")
			if err := g.Inventory.Save(ctx, after); err != nil {
				t.Fatal(err)
			}
			if _, err := owner.Claim(ctx, "88", req); err != nil {
				t.Fatalf("retry: %v", err)
			}
			bag, found, err := g.Inventory.Load(ctx, "88")
			if err != nil || !found {
				t.Fatalf("retry inventory found=%t err=%v", found, err)
			}
			old, added := bag.Slots["0:65"], bag.Slots["0:66"]
			if old.Count != 2 || old.Extra["attach_type"] != test.existing["attach_type"] || added.ItemID != tc.stack.ItemID || added.Count != 1 || added.Extra["attach_type"] != test.incoming["attach_type"] {
				t.Fatalf("retry changed restrictions: existing=%+v added=%+v", old, added)
			}
		})
	}
}
