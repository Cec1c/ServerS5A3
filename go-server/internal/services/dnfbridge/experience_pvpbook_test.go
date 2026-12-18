package dnfbridge

import (
	"context"
	"encoding/binary"
	"sync/atomic"
	"testing"
)

func TestCurrentDuelBookCommitsAndRefreshesDuelGrade(t *testing.T) {
	for _, total := range []bool{false, true} {
		s, session, repos := experienceCapsuleBridgeFixture(t, experienceCapsuleBridgeFixedID, 50, 1000)
		source := experienceCapsuleBridgeSyntheticPVF()
		source["stackable/stackable.lst"] += "10093724 `10093001/10093724.stk`\n"
		const path = "stackable/10093001/10093724.stk"
		source[path] = "[name]\n`决斗书`\n[explain]\n`使用后， 可以增加50000点决斗经验值。`\n[use wav]\n`ABILITY_UP_ITEM`\n[stackable type]\n`[etc]` 1\n"
		catalog, err := newPVFDungeonDropCatalog(source)
		if err != nil {
			t.Fatal(err)
		}
		s.pvfItemCatalog = catalog
		s.pvpDailyCatalog = pvpDailyTestCatalog()
		if total {
			atomic.StoreUint32(&session.pvpClientGameType, 7)
		}
		ctx := context.Background()
		bag, _, err := repos.Inventory.Load(ctx, "29")
		if err != nil {
			t.Fatal(err)
		}
		row := bag.Slots["0:9"]
		row.ItemID = 10093724
		row.Extra["pvf_path"] = path
		bag.Slots["0:9"] = row
		if err := repos.Inventory.Save(ctx, bag); err != nil {
			t.Fatal(err)
		}
		packets := experienceCapsuleBridgeCall(t, s, session)
		after, _, err := repos.Inventory.Load(ctx, "29")
		if err != nil {
			t.Fatal(err)
		}
		c, _, err := repos.Character.Load(ctx, "29")
		if err != nil {
			t.Fatal(err)
		}
		if total {
			if len(packets) != 1 || packets[0].Body[0] != 0 || after.Slots["0:9"].Count != row.Count || c.Stats["pvp_experience"] != 0 {
				t.Fatal("a solo book must not change a Total Match team")
			}
			continue
		}
		if len(packets) != 3 || packets[0].Header.MsgID != 30 || packets[1].Header.MsgID != 14 || packets[2].Header.MsgID != 48 || packets[2].Header.Classification != 0 {
			t.Fatalf("duel book sequence %v", experienceCapsuleBridgeOpIDs(packets))
		}
		assertExperienceItemSourceAck(t, packets[0].Body, experienceCapsuleBridgeSlot)
		body := packets[2].Body
		if len(body) != 51 || binary.LittleEndian.Uint32(body[8:]) != 50000 || binary.LittleEndian.Uint32(body[12:]) != 47000 || binary.LittleEndian.Uint32(body[16:]) != 77000 || body[20] != 3 || binary.LittleEndian.Uint32(body[22:]) != 0 {
			t.Fatalf("duel certification %x", body)
		}
		if after.Slots["0:9"].Count != row.Count-1 || c.Stats["pvp_experience"] != 50000 || c.Stats["pvp_grade"] != 3 || c.Stats["exp"] != 1000 {
			t.Fatalf("book count=%d stats=%v", after.Slots["0:9"].Count, c.Stats)
		}
	}
}
