package packageitem

import (
	"context"
	"encoding/binary"
	"testing"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/premium"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestSeriaPopupKeepsContractAndMailedAwardsVisible(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(map[bool]string{false: "contract", true: "contract_and_mail"}[full], func(t *testing.T) {
			ctx := context.Background()
			g := dnfrepomemory.NewMemoryGroup()
			if full {
				saveMagicBoxFullMainSegment(t, ctx, g)
			} else {
				saveMagicBoxFixture(t, ctx, g, magicBoxBaseSlots())
			}
			inv, _, err := g.Inventory.Load(ctx, "77")
			if err != nil {
				t.Fatal(err)
			}
			box := inv.Slots["0:10"]
			box.ItemID = currentSeriaLuckItemID
			inv.Slots["0:10"] = box
			if err := g.Inventory.Save(ctx, inv); err != nil {
				t.Fatal(err)
			}
			saveMagicBoxContractAccount(t, ctx, g, 4_100_000_000)
			a, _, _ := g.Account.Load(ctx, magicBoxContractTestAccountID)
			a.Metadata[SeriaLuckMetadataKey] = "8"
			if err := g.Account.Save(ctx, a); err != nil {
				t.Fatal(err)
			}
			o, err := NewOwner(g)
			if err != nil {
				t.Fatal(err)
			}
			resolution := magicBoxContractTestResolution(30, true)
			for _, id := range []int64{2600014, 2600015} {
				resolution.Groups = append(resolution.Groups, alignedcmd.MagicBoxRewardGroup{DrawCount: 1, Entries: []alignedcmd.MagicBoxRewardEntry{{ItemID: id, Weight: 1, Count: 1}}})
			}
			rewards := map[int64]alignedcmd.MagicBoxRewardItem{30: magicBoxContractRewardItem()}
			for _, id := range []int64{2600014, 2600015} {
				rewards[id] = alignedcmd.MagicBoxRewardItem{ItemID: id, Kind: "stackable", SlotStart: 65, SlotEnd: 120}
			}
			cmd := magicBoxContractTestCommand()
			cmd.RawListType = 4
			r, err := o.ApplyMagicBox(ctx, cmd, staticMagicBoxResolver(resolution), staticMagicBoxRewardResolver(rewards))
			if err != nil || !r.Success {
				t.Fatal(err, r)
			}
			ack := buildMagicBoxSingleAck(r)
			if len(ack) < 9 || ack[2] != 1 || binary.LittleEndian.Uint16(ack[7:9]) != 3 {
				t.Fatalf("single popup omitted committed award: header=%x", ack[:min(len(ack), 9)])
			}
			row := ack[9 : 9+currentMagicBoxEntrySize]
			if binary.LittleEndian.Uint16(row) != 0xffff || binary.LittleEndian.Uint32(row[2:]) != 30 || binary.LittleEndian.Uint32(row[6:]) != 2 {
				t.Fatal("contract lacks current native transient row", row[:10])
			}
			batch := buildMagicBoxSeriaBatchAck(r)
			if batch[2] != 1 || binary.LittleEndian.Uint16(batch[9:11]) != 3 {
				t.Fatal("batch primary award omitted")
			}
			doubleAt := 11 + 3*currentMagicBoxEntrySize + 2
			if binary.LittleEndian.Uint16(batch[doubleAt:]) != 3 {
				t.Fatal("batch double award omitted")
			}
			a, _, _ = g.Account.Load(ctx, magicBoxContractTestAccountID)
			if premium.ExpireAt(a, premium.TypeOverEquip) != 4_100_000_000+2*86400 {
				t.Fatal("contract duration changed")
			}
			after, _, _ := g.Inventory.Load(ctx, "77")
			for _, stack := range after.Slots {
				if stack.ItemID == 30 {
					t.Fatal("display row inserted contract into inventory")
				}
			}
			if full {
				mail, _, err := g.Mailbox.Load(ctx, "77")
				if err != nil || r.OverflowMailID == "" || len(mail.Mails) != 1 {
					t.Fatal("actual overflow mail missing", err)
				}
				for _, attachment := range mail.Mails[r.OverflowMailID].Attachments {
					if attachment.ItemID == 30 {
						t.Fatal("contract mailed")
					}
				}
			}
		})
	}
}
