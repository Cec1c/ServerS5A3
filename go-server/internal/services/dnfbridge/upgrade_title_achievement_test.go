package dnfbridge

import (
	"context"
	"encoding/binary"
	"os"
	"testing"

	dnfachievement "longheng.io/server/internal/modules/dnf/achievement"
	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfquest "longheng.io/server/internal/modules/dnf/quest"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestMatchesUpgradeTitleAchievementRules(t *testing.T) {
	kiriFavorite := dnfquest.Definition{
		ID: 6590, Type: "[amplify item]", SubType: 0,
		IntData: []int64{10, 2, -1}, CheckCount: []int64{30},
		HasLevel: true, LevelMin: 10, LevelMax: 99,
	}
	brokenHeart := dnfquest.Definition{
		ID: 6589, Type: "[amplify item]", SubType: 3,
		IntData: []int64{-1, 2, -1}, CheckCount: []int64{20},
		HasLevel: true, LevelMin: 10, LevelMax: 99,
	}
	vipGuest := dnfquest.Definition{
		ID: 6591, Type: "[amplify item]", SubType: 0,
		IntData: []int64{15, -1, -1},
		HasLevel: true, LevelMin: 10, LevelMax: 99,
	}

	cases := []struct {
		name      string
		def       dnfquest.Definition
		outcome   alignedcmd.EquipmentUpgradeOutcome
		rarity    int64
		charLevel int
		want      bool
	}{
		{"kiri rare +9->+10 reinforce", kiriFavorite, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 9, NewLevel: 10, Succeeded: true}, 2, 90, true},
		{"kiri unique +10->+11 amplify", kiriFavorite, alignedcmd.EquipmentUpgradeOutcome{Mode: "amplify", OldLevel: 10, NewLevel: 11, Succeeded: true}, 3, 90, true},
		{"kiri epic +0->+10 ticket", kiriFavorite, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 0, NewLevel: 10, Succeeded: true, FromTicket: true}, 4, 90, true},
		{"kiri legendary +11->+12", kiriFavorite, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 11, NewLevel: 12, Succeeded: true}, 6, 90, true},
		{"kiri excludes chronicle rarity 5", kiriFavorite, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 9, NewLevel: 10, Succeeded: true}, 5, 90, false},
		{"kiri excludes uncommon rarity 1", kiriFavorite, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 9, NewLevel: 10, Succeeded: true}, 1, 90, false},
		{"kiri excludes +8->+9", kiriFavorite, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 8, NewLevel: 9, Succeeded: true}, 4, 90, false},
		{"kiri excludes failure", kiriFavorite, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 10, NewLevel: 10, Succeeded: false}, 4, 90, false},
		{"kiri excludes downgrade ticket", kiriFavorite, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 12, NewLevel: 10, Succeeded: true, FromTicket: true}, 4, 90, false},
		{"kiri excludes char below level 10", kiriFavorite, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 9, NewLevel: 10, Succeeded: true}, 4, 5, false},
		{"broken heart rare destroy", brokenHeart, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 12, NewLevel: 12, Succeeded: false, Destroyed: true}, 2, 90, true},
		{"broken heart protected downgrade not destroyed", brokenHeart, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 12, NewLevel: 0, Succeeded: false, Destroyed: false}, 4, 90, false},
		{"broken heart excludes chronicle", brokenHeart, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 12, NewLevel: 12, Succeeded: false, Destroyed: true}, 5, 90, false},
		{"vip guest common +15", vipGuest, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 14, NewLevel: 15, Succeeded: true}, 0, 90, true},
		{"vip guest +14 does not match", vipGuest, alignedcmd.EquipmentUpgradeOutcome{Mode: "reinforce", OldLevel: 13, NewLevel: 14, Succeeded: true}, 4, 90, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchesUpgradeTitleAchievement(tc.def, &tc.outcome, tc.rarity, tc.charLevel); got != tc.want {
				t.Fatalf("matchesUpgradeTitleAchievement = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestAdvanceUpgradeTitleBookAchievementsRealPVF(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("requires paired runtime PVF")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := newPVFDungeonDropCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	repos := memory.NewMemoryGroup()
	ctx := context.Background()
	if err := repos.Character.Save(ctx, dnfrepo.CharacterRecord{CharacterID: "19", AccountID: "acc", Level: 90}); err != nil {
		t.Fatal(err)
	}
	if err := repos.Inventory.Save(ctx, dnfrepo.InventoryRecord{CharacterID: "19", Slots: map[string]dnfrepo.ItemStack{}}); err != nil {
		t.Fatal(err)
	}
	conn := &bufferConn{}
	svc := &Service{
		options: options{
			currentClientVersion: "official-24.9",
			gameUpperHeader:      gameUpperHeaderChannel13,
			gameUpperBodyCodec:   gameUpperBodyCodecPlain,
		},
		initialEquipmentArchive: archive,
		pvfItemCatalog:          catalog,
		repositoryProvider:      func() (dnfrepo.Group, bool) { return repos, true },
	}
	if err := svc.preloadQuestCatalog(ctx); err != nil {
		t.Fatalf("preloadQuestCatalog failed: %v", err)
	}
	mapping := svc.currentTitleBookMapping()
	for _, wantQID := range []int32{6589, 6590, 6591} {
		entry, ok := mapping[wantQID]
		if !ok {
			t.Fatalf("titlebook.etc mapping missing quest %d (total=%d)", wantQID, len(mapping))
		}
		qdef, ok := svc.questCatalog.Find(int64(wantQID))
		if !ok {
			t.Fatalf("questCatalog missing quest %d (entry=%+v)", wantQID, entry)
		}
		t.Logf("loaded real PVF quest %d: type=%q subType=%d intData=%v checkCount=%v level=%d..%d entry=%+v",
			wantQID, qdef.Type, qdef.SubType, qdef.IntData, qdef.CheckCount, qdef.LevelMin, qdef.LevelMax, entry)
	}
	session := &gameSession{conn: conn, connID: t.Name(), selectedCharacterID: 19}

	// 28309 is a real PVF rare/unique+ equipment item used across real PVF upgrade tests.
	def, err := catalog.ResolveItem(28309)
	if err != nil || def.Kind != dungeonDropItemEquipment || def.Rarity < 2 || def.Rarity == 5 {
		t.Fatalf("unexpected real PVF test equipment 28309: def=%+v err=%v", def, err)
	}

	// 30 successful +10 upgrades complete quest 6590 (凯丽的最爱 -> 26699).
	for i := 1; i <= 30; i++ {
		conn.write.Reset()
		svc.advanceUpgradeTitleBookAchievements(session, &alignedcmd.EquipmentUpgradeOutcome{
			Mode:      "reinforce",
			ItemID:    28309,
			OldLevel:  9,
			NewLevel:  10,
			Succeeded: true,
		})
		pkts := experiencePotionProjectionTestPackets(t, conn)
		if len(pkts) == 0 {
			t.Fatalf("step %d: expected C1/417 packet, got none", i)
		}
		if pkts[0].Header.Classification != 1 || pkts[0].Header.MsgID != uint16(dnfenum.CmdPacketAchievementTrigger) {
			t.Fatalf("step %d: unexpected first packet %+v", i, pkts[0].Header)
		}
		if len(pkts[0].Body) < 11 || pkts[0].Body[0] != 1 {
			t.Fatalf("step %d: invalid C1/417 body %x", i, pkts[0].Body)
		}
		qid := int32(binary.LittleEndian.Uint32(pkts[0].Body[1:5]))
		remain1 := binary.LittleEndian.Uint16(pkts[0].Body[5:7])
		if qid != 6590 || int(remain1) != 30-i {
			t.Fatalf("step %d: got qid=%d remain1=%d, want 6590/%d", i, qid, remain1, 30-i)
		}
		if i == 30 {
			foundList := false
			for _, pkt := range pkts[1:] {
				if pkt.Header.Classification == 0 && pkt.Header.MsgID == currentTitleBookMsgID {
					foundList = true
				}
			}
			if !foundList {
				t.Fatalf("step 30: expected C0/0x0166 title book list push after completion")
			}
		}
	}

	// Verify durable quest completion and title item 26699 granted in title book.
	qrec, found, err := repos.Quest.Load(ctx, "19")
	if err != nil || !found {
		t.Fatalf("quest load found=%t err=%v", found, err)
	}
	snap := dnfachievement.Snapshot(qrec)
	if len(snap) != 1 || snap[0].QuestID != 6590 || !snap[0].Completed {
		t.Fatalf("snapshot = %+v, want 6590 completed", snap)
	}
	inv, found, err := repos.Inventory.Load(ctx, "19")
	if err != nil || !found {
		t.Fatalf("inventory load found=%t err=%v", found, err)
	}
	granted := false
	for _, st := range inv.Slots {
		if st.ItemID == 26699 {
			granted = true
		}
	}
	if !granted {
		t.Fatalf("title 26699 not granted in inventory slots: %+v", inv.Slots)
	}

	// A 31st +10 upgrade must not emit duplicate C1/417 for already-completed 6590.
	conn.write.Reset()
	svc.advanceUpgradeTitleBookAchievements(session, &alignedcmd.EquipmentUpgradeOutcome{
		Mode:      "amplify",
		ItemID:    28309,
		OldLevel:  9,
		NewLevel:  10,
		Succeeded: true,
	})
	if pkts := experiencePotionProjectionTestPackets(t, conn); len(pkts) != 0 {
		t.Fatalf("expected no duplicate C1/417 after completion, got %d packets", len(pkts))
	}

	// A +15 upgrade completes 6591 (尊贵的客人 -> 26700) in one step, and destroy advances 6589 (破碎的心).
	conn.write.Reset()
	svc.advanceUpgradeTitleBookAchievements(session, &alignedcmd.EquipmentUpgradeOutcome{
		Mode:      "reinforce",
		ItemID:    28309,
		OldLevel:  14,
		NewLevel:  15,
		Succeeded: true,
	})
	pkts := experiencePotionProjectionTestPackets(t, conn)
	if len(pkts) < 2 || int32(binary.LittleEndian.Uint32(pkts[0].Body[1:5])) != 6591 || binary.LittleEndian.Uint16(pkts[0].Body[5:7]) != 0 {
		t.Fatalf("expected 6591 completion + title book list, got %+v", pkts)
	}

	conn.write.Reset()
	svc.advanceUpgradeTitleBookAchievements(session, &alignedcmd.EquipmentUpgradeOutcome{
		Mode:      "reinforce",
		ItemID:    28309,
		OldLevel:  12,
		NewLevel:  12,
		Succeeded: false,
		Destroyed: true,
	})
	pkts = experiencePotionProjectionTestPackets(t, conn)
	if len(pkts) != 1 || int32(binary.LittleEndian.Uint32(pkts[0].Body[1:5])) != 6589 || binary.LittleEndian.Uint16(pkts[0].Body[5:7]) != 19 {
		t.Fatalf("expected 6589 remain1=19, got %+v", pkts)
	}
}
