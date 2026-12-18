package dnfbridge

import (
	"context"
	"testing"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func TestCurrentGuildExperienceBookOp30SourceSlot(t *testing.T) {
	t.Setenv("DNFBRIDGE_GUILD_LEVEL_LADDER", "0,1000,2000")
	s, peers, repos := guildFoundationFixture(t)
	guildPrepareInvite(t, s, peers)
	guildDispatch(t, s, peers[1], 742, []byte{1})
	guildDispatch(t, s, peers[0], 68, []byte{1})

	source := currentExperienceItemTestPVF()
	source["stackable/stackable.lst"] += "1200 `book_expguild1.stk`\n"
	source["stackable/book_expguild1.stk"] = "[name]\n`增加公会经验值的书 1`\n[explain]\n`使用后， 可以增加500点公会经验值。`\n[stackable type]\n`[etc]` 0\n[move wav]\n`BOOK_TOUCH`\n"
	catalog, err := newPVFDungeonDropCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	s.pvfItemCatalog = catalog
	if err := repos.Inventory.Save(context.Background(), dnfrepo.InventoryRecord{
		CharacterID: "1", Slots: map[string]dnfrepo.ItemStack{"0:9": {ItemID: 1200, Count: 2}},
	}); err != nil {
		t.Fatal(err)
	}
	peers[0].conn.(*bufferConn).write.Reset()
	packets := experienceCapsuleBridgeCall(t, s, peers[0])
	if len(packets) < 2 || packets[0].Header.MsgID != 30 || packets[1].Header.MsgID != 14 {
		t.Fatalf("unexpected guild book replies: %v", experienceCapsuleBridgeOpIDs(packets))
	}
	assertExperienceItemSourceAck(t, packets[0].Body, experienceCapsuleBridgeSlot)
}
