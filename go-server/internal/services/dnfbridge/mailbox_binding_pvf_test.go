package dnfbridge

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	mailowner "longheng.io/server/internal/modules/dnf/mail"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestMailboxBindingPVFFieldsThroughCommandResolver(t *testing.T) {
	catalog, err := newPVFDungeonDropCatalog(bridgePVFSource{
		"monster/monster.lst": "", "stackable/stackable.lst": "1001 `binding.stk`\n", "equipment/equipment.lst": "1002 `creature/body.equ`\n",
		"stackable/binding.stk":       "[stackable type] `[quest]`\n[attach type] `[account]`\n[impossible contents] `mail` `post`\n[/impossible contents]\n",
		"equipment/creature/body.equ": "[equipment type] `[creature]`\n[attach type] `[sealing trade]`\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{pvfItemCatalog: catalog}
	for _, op := range []dnfenum.CmdPacket{dnfenum.CmdPacketMailboxSend, dnfenum.CmdPacketMultiMailboxSend} {
		resolve, err := s.alignedMailboxItemResolverForCommand(op)
		if err != nil {
			t.Fatal(err)
		}
		r, err := resolve(1001)
		if err != nil {
			t.Fatal(err)
		}
		if r.AttachType != "[account]" || r.StackableType != "[quest]" || r.PetBody || !reflect.DeepEqual(r.ImpossibleContents, []string{"mail", "post"}) {
			t.Fatalf("fields=%+v", r)
		}
		r.ImpossibleContents[0] = "modified"
		again, err := resolve(1001)
		if err != nil || again.ImpossibleContents[0] != "mail" {
			t.Fatal("aliased catalog contents")
		}
		pet, err := resolve(1002)
		if err != nil || !pet.PetBody || pet.AttachType != "[sealing trade]" {
			t.Fatalf("pet=%+v %v", pet, err)
		}
	}
}

// Use the same parsed catalog and command resolver as live send. The
// archive hash pins evidence; no synthetic attach types enter this path.
func TestMailboxBindingRealPVFCommandResolverAndOwner(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("requires pinned baseline Script.pvf")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != "ad7d05c70421278f7385729bcba3e81e37d99d0f3df85a87a9f0dc19c92504cb" {
		t.Fatalf("baseline SHA256=%s", got)
	}
	archive, err := platformpvf.OpenBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := newPVFDungeonDropCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	samples := []struct {
		id     uint32
		attach string
		allow  bool
	}{{3037, "[free]", true}, {10147775, "[account]", false}, {490001384, "[account]", false}, {28309, "[sealing]", true}, {3175, "[trade]", false}, {3161, "[trade]", false}, {90000, "[trade]", false}}
	petFound := false
	var petIDs []uint32
	for id, ref := range catalog.itemRefs {
		if ref.kind == dungeonDropItemEquipment && strings.HasPrefix(strings.ToLower(ref.path), "creature/") {
			petIDs = append(petIDs, id)
		}
	}
	sort.Slice(petIDs, func(i, j int) bool { return petIDs[i] < petIDs[j] })
	for _, id := range petIDs {
		def, err := catalog.ResolveItem(id)
		if err == nil && def.AttachType == "[sealing trade]" && currentPVFItemTargetContainer(def).PetBody {
			samples = append(samples, struct {
				id     uint32
				attach string
				allow  bool
			}{id, "[sealing trade]", false})
			petFound = true
			break
		}
	}
	if !petFound {
		t.Fatal("baseline pet sample missing")
	}
	s := &Service{pvfItemCatalog: catalog}
	for _, sample := range samples {
		t.Run(fmt.Sprint(sample.id), func(t *testing.T) {
			resolve, err := s.alignedMailboxItemResolverForCommand(dnfenum.CmdPacketMailboxSend)
			if err != nil {
				t.Fatal(err)
			}
			res, err := resolve(sample.id)
			if err != nil {
				t.Fatal(err)
			}
			def, err := catalog.ResolveItem(sample.id)
			if err != nil {
				t.Fatal(err)
			}
			if res.AttachType != sample.attach || res.AttachType != def.AttachType || res.StackableType != def.StackableType || !reflect.DeepEqual(res.ImpossibleContents, def.ImpossibleContents) || res.PetBody != currentPVFItemTargetContainer(def).PetBody {
				t.Fatalf("PVF fields=%+v", res)
			}
			t.Logf("id=%d path=%s attach=%s stackable=%s impossible=%v pet=%t", sample.id, res.PVFPath, res.AttachType, res.StackableType, res.ImpossibleContents, res.PetBody)
			ctx := context.Background()
			g := memory.NewMemoryGroup()
			for _, c := range []repo.CharacterRecord{{CharacterID: "77", AccountID: "a", Name: "sender", Stats: map[string]int64{"gold": 10000000}}, {CharacterID: "88", AccountID: "b", Name: "receiver"}} {
				if err := g.Character.Save(ctx, c); err != nil {
					t.Fatal(err)
				}
			}
			stack := repo.ItemStack{ItemID: int64(sample.id), Count: 1, Extra: map[string]string{}}
			if sample.attach == "[sealing]" {
				stack.Extra["seal_flag"] = "1"
			}
			before := repo.InventoryRecord{CharacterID: "77", Slots: map[string]repo.ItemStack{"0:65": stack}}
			if err := g.Inventory.Save(ctx, before); err != nil {
				t.Fatal(err)
			}
			before, _, err = g.Inventory.Load(ctx, "77")
			if err != nil {
				t.Fatal(err)
			}
			_, err = mailowner.NewOwner(g, resolve).Send(ctx, "77", mailowner.SendRequest{RecipientName: "receiver", Attachments: []mailowner.SendAttachment{{ListType: 0, SlotIndex: 65, ItemID: sample.id, Count: 1}}})
			if sample.allow {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				if !errors.Is(err, mailowner.ErrMailboxAssetMismatch) {
					t.Fatalf("restricted item error=%v", err)
				}
				after, _, _ := g.Inventory.Load(ctx, "77")
				sender, _, _ := g.Character.Load(ctx, "77")
				box, _, _ := g.Mailbox.Load(ctx, "88")
				if !reflect.DeepEqual(before, after) || sender.Stats["gold"] != 10000000 || len(box.Mails) != 0 {
					t.Fatal("PVF rejection mutated assets")
				}
			}
		})
	}
}
