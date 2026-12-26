package dnfbridge

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
	dnfpvp "longheng.io/server/internal/modules/dnf/pvp"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestChangePVPPrivateToNormalIsAtomicPreciseAndIdempotent(t *testing.T) {
	ctx := context.Background()
	repos := memory.NewMemoryGroup()
	character := repo.CharacterRecord{
		CharacterID: "77", AccountID: "acc", Name: "Private77", Job: "9", Level: 90, UpdatedAt: time.Unix(10, 0),
		Stats: map[string]int64{
			dnfpvp.PrivateCharacterKey:       1,
			dnfpvp.PrivateConvertProgressKey: 1,
			"grow_type":                      0,
			"fatigue_used":                   123,
		},
	}
	if err := repos.Character.Save(ctx, character); err != nil {
		t.Fatal(err)
	}
	if err := repos.Equipment.Save(ctx, repo.EquipmentRecord{CharacterID: "77", Entries: map[string]repo.EquipmentEntry{
		"1": {SlotIndex: 1, ItemID: 1001, Extra: map[string]string{"source": "pvf_pvp_private_create_equipment_list"}},
		"2": {SlotIndex: 2, ItemID: 2002},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := repos.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: "77", Slots: map[string]repo.ItemStack{
		"0:9":  {ItemID: 1003, Count: 1, Extra: map[string]string{"source": "pvf_pvp_private_create_equipment_list"}},
		"0:10": {ItemID: 3003, Count: 2},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := repos.Quest.Save(ctx, repo.QuestRecord{CharacterID: "77", States: map[int64]repo.QuestState{
		2675: {Status: "active"}, 2676: {Status: "completed"},
	}, Progress: map[int64]repo.QuestState{2675: {Status: "active"}, 2676: {Status: "done"}}}); err != nil {
		t.Fatal(err)
	}

	service := &Service{
		options:            options{accountID: "acc", privateConvertTarget: 1},
		repositoryProvider: func() (repo.Group, bool) { return repos, true },
	}
	connection := &bufferConn{}
	session := &gameSession{conn: connection, accountID: "acc", selectedCharacterID: 77, channel: channelcatalog.Channel{Group: "pvp"}}
	if err := service.handleChangePVPPrivateToNormal(session, nil); err != nil {
		t.Fatal(err)
	}
	packet, rest := splitGameServerUpperPacket(t, connection.write.Bytes())
	if len(rest) != 0 || packet.Header.MsgID != 1273 || packet.Header.Classification != 1 || len(packet.Body) != 1 || packet.Body[0] != 1 {
		t.Fatalf("unexpected successful conversion response: header=%+v body=%x rest=%x", packet.Header, packet.Body, rest)
	}

	converted, found, err := repos.Character.Load(ctx, "77")
	if err != nil || !found {
		t.Fatalf("converted character missing: %v", err)
	}
	if converted.Stats[dnfpvp.PrivateCharacterKey] != 0 || converted.Stats[dnfpvp.PrivateConvertedKey] != 1 || converted.Stats[dnfpvp.PrivateConvertMailIDKey] <= 0 || converted.Level != 90 || converted.Stats["fatigue"] != 156 || converted.Stats["fatigue_limit"] != 156 || converted.Stats["fatigue_used"] != 0 || converted.Stats["fatigue_update"] != 0 || converted.Stats["fatigue_display_update"] != 0 || !converted.UpdatedAt.After(time.Unix(10, 0)) {
		t.Fatalf("conversion fields not persisted: %+v", converted)
	}
	equipment, _, err := repos.Equipment.Load(ctx, "77")
	if err != nil || len(equipment.Entries) != 1 || equipment.Entries["2"].ItemID != 2002 || equipment.UpdatedAt.IsZero() {
		t.Fatalf("equipment cleanup was not precise: %+v", equipment)
	}
	inventory, _, err := repos.Inventory.Load(ctx, "77")
	if err != nil || len(inventory.Slots) != 1 || inventory.Slots["0:10"].ItemID != 3003 || inventory.UpdatedAt.IsZero() {
		t.Fatalf("inventory cleanup was not precise: %+v", inventory)
	}
	quests, _, err := repos.Quest.Load(ctx, "77")
	if err != nil || len(quests.States) != 1 || quests.States[2676].Status != "completed" || len(quests.Progress) != 1 || quests.Progress[2676].Status != "done" || quests.UpdatedAt.IsZero() {
		t.Fatalf("quest cleanup was not precise: %+v", quests)
	}
	mailbox, _, err := repos.Mailbox.Load(ctx, "77")
	if err != nil || len(mailbox.Mails) != 1 {
		t.Fatalf("conversion mail missing: %+v err=%v", mailbox, err)
	}
	for _, mail := range mailbox.Mails {
		if mail.RecipientName != "Private77" || len(mail.Attachments) != 1 || mail.Attachments[0].ItemID != pvpPrivateConvertPackageItemID || mail.Attachments[0].Count != 1 || mail.Metadata["completion_key"] != "pvp-private-convert:77" {
			t.Fatalf("unexpected conversion mail: %+v", mail)
		}
	}

	connection.write.Reset()
	if err := service.handleChangePVPPrivateToNormal(session, nil); err != nil {
		t.Fatal(err)
	}
	packet, rest = splitGameServerUpperPacket(t, connection.write.Bytes())
	if len(rest) != 0 || len(packet.Body) != 1 || packet.Body[0] != 1 {
		t.Fatalf("unexpected idempotent conversion response: %x", packet.Body)
	}
	mailbox, _, err = repos.Mailbox.Load(ctx, "77")
	if err != nil || len(mailbox.Mails) != 1 {
		t.Fatalf("idempotent conversion duplicated mail: %+v err=%v", mailbox, err)
	}
}

func TestChangePVPPrivateToNormalRejectsBeforeTarget(t *testing.T) {
	ctx := context.Background()
	repos := memory.NewMemoryGroup()
	character := repo.CharacterRecord{CharacterID: "78", AccountID: "acc", Stats: map[string]int64{
		dnfpvp.PrivateCharacterKey:       1,
		dnfpvp.PrivateConvertProgressKey: 0,
	}}
	if err := repos.Character.Save(ctx, character); err != nil {
		t.Fatal(err)
	}
	service := &Service{options: options{accountID: "acc", privateConvertTarget: 1}, repositoryProvider: func() (repo.Group, bool) { return repos, true }}
	connection := &bufferConn{}
	session := &gameSession{conn: connection, accountID: "acc", selectedCharacterID: 78, channel: channelcatalog.Channel{Group: "pvp"}}
	if err := service.handleChangePVPPrivateToNormal(session, nil); err != nil {
		t.Fatal(err)
	}
	packet, rest := splitGameServerUpperPacket(t, connection.write.Bytes())
	if len(rest) != 0 || packet.Header.MsgID != 1273 || len(packet.Body) != 2 || packet.Body[0] != 0 || packet.Body[1] != 2 {
		t.Fatalf("unexpected pre-target response: %x", packet.Body)
	}
	got, _, err := repos.Character.Load(ctx, "78")
	if err != nil || got.Stats[dnfpvp.PrivateCharacterKey] != 1 || got.Stats[dnfpvp.PrivateConvertedKey] != 0 {
		t.Fatalf("rejected conversion mutated character: %+v err=%v", got, err)
	}
}

func TestConvertedPrivateCharacterEntryRequiresCompletedPrivateQuestChain(t *testing.T) {
	ctx := context.Background()
	for _, complete := range []bool{true, false} {
		repos := memory.NewMemoryGroup()
		character := repo.CharacterRecord{CharacterID: "79", AccountID: "acc", Stats: map[string]int64{dnfpvp.PrivateConvertedKey: 1}}
		if err := repos.Character.Save(ctx, character); err != nil {
			t.Fatal(err)
		}
		states := make(map[int64]repo.QuestState)
		for id := int64(2675); id <= 2678; id++ {
			status := "active"
			if complete {
				status = "completed"
			}
			states[id] = repo.QuestState{Status: status}
		}
		if err := repos.Quest.Save(ctx, repo.QuestRecord{CharacterID: "79", States: states}); err != nil {
			t.Fatal(err)
		}
		service := &Service{}
		rows, err := service.listCharacters(ctx, repos, "acc")
		if err != nil || len(rows) != 1 {
			t.Fatalf("list characters failed: %v %+v", err, rows)
		}
		if rows[0].Roster.PVPEntryQuestCompleted != complete {
			t.Fatalf("private quest chain completion=%v, got entrance=%v", complete, rows[0].Roster.PVPEntryQuestCompleted)
		}
	}
}

func TestChangePVPPrivateToNormalRejectsMissingSelectionAndNonPVPChannel(t *testing.T) {
	ctx := context.Background()
	for name, session := range map[string]*gameSession{
		"missing selection": {conn: &bufferConn{}, accountID: "acc", channel: channelcatalog.Channel{Group: "pvp"}},
		"non pvp channel":   {conn: &bufferConn{}, accountID: "acc", selectedCharacterID: 77, channel: channelcatalog.Channel{Group: "normal"}},
	} {
		t.Run(name, func(t *testing.T) {
			repos := memory.NewMemoryGroup()
			if err := repos.Character.Save(ctx, repo.CharacterRecord{CharacterID: "77", AccountID: "acc", Stats: map[string]int64{dnfpvp.PrivateCharacterKey: 1, dnfpvp.PrivateConvertProgressKey: 1}}); err != nil {
				t.Fatal(err)
			}
			service := &Service{options: options{accountID: "acc", privateConvertTarget: 1}, repositoryProvider: func() (repo.Group, bool) { return repos, true }}
			if err := service.handleChangePVPPrivateToNormal(session, nil); err != nil {
				t.Fatal(err)
			}
			packet, rest := splitGameServerUpperPacket(t, session.conn.(*bufferConn).write.Bytes())
			if len(rest) != 0 || packet.Header.MsgID != 1273 || len(packet.Body) != 2 || packet.Body[0] != 0 || packet.Body[1] != 2 {
				t.Fatalf("unexpected guard response: header=%+v body=%x rest=%x", packet.Header, packet.Body, rest)
			}
			if got, found, err := repos.Character.Load(ctx, "77"); err != nil || !found || got.Stats[dnfpvp.PrivateCharacterKey] != 1 {
				t.Fatalf("guard mutated character: found=%t character=%+v err=%v", found, got, err)
			}
		})
	}
}

func TestChangePVPPrivateToNormalCleansMixedLegacyAndTaggedInitialEquipment(t *testing.T) {
	pvfPath := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if pvfPath == "" {
		t.Skip("set DNFBRIDGE_REAL_PVF_SMOKE")
	}
	archive, err := platformpvf.LoadArchive(platformpvf.Options{Path: pvfPath})
	if err != nil {
		t.Fatal(err)
	}
	repos := memory.NewMemoryGroup()
	service := &Service{
		options:                 options{accountID: "acc", privateConvertTarget: 1},
		initialEquipmentArchive: archive,
		repositoryProvider:      func() (repo.Group, bool) { return repos, true },
	}
	plan, err := service.loadPVPPrivateCreation(0, 1)
	if err != nil {
		t.Skipf("private job 0 grow 1 is unavailable in this PVF: %v", err)
	}
	ctx := context.Background()
	if err := repos.Character.Save(ctx, repo.CharacterRecord{CharacterID: "177", AccountID: "acc", Name: "Mixed177", Job: "0", Level: plan.Level, Stats: map[string]int64{
		dnfpvp.PrivateCharacterKey:       1,
		dnfpvp.PrivateConvertProgressKey: 1,
		"grow_type":                      1,
	}}); err != nil {
		t.Fatal(err)
	}
	equipment := repo.EquipmentRecord{CharacterID: "177", Entries: map[string]repo.EquipmentEntry{
		"30": {SlotIndex: 30, ItemID: 999999, Extra: map[string]string{"item_kind": "equipment"}},
	}}
	inventory := repo.InventoryRecord{CharacterID: "177", Slots: map[string]repo.ItemStack{
		"0:20": {ItemID: 888888, Count: 2, Extra: map[string]string{"item_kind": "equipment"}},
	}}
	bagSlot := 9
	var sameIDPlayerEquipment repo.EquipmentEntry
	for _, item := range plan.Equipment {
		if item.Equipped {
			slot, ok := initialEquipmentSlotMap[item.Slot]
			if !ok {
				t.Fatalf("unknown plan slot %q", item.Slot)
			}
			equipment.Entries[strconv.Itoa(int(slot))] = repo.EquipmentEntry{SlotIndex: slot, ItemID: item.ItemID, Extra: map[string]string{"source": repo.PVFInitialEquipmentSource}}
			if sameIDPlayerEquipment.ItemID == 0 {
				sameIDPlayerEquipment = repo.EquipmentEntry{SlotIndex: slot, ItemID: item.ItemID, Extra: map[string]string{"source": "player_drop"}}
			}
			continue
		}
		inventory.Slots[fmt.Sprintf("0:%d", bagSlot)] = repo.ItemStack{ItemID: item.ItemID, Count: 1, Extra: map[string]string{"source": repo.PVPPrivateInitialEquipmentSource}}
		bagSlot++
	}
	if sameIDPlayerEquipment.ItemID == 0 {
		t.Fatal("private equipment plan has no equipped item")
	}
	equipment.Entries["same-id-player"] = sameIDPlayerEquipment
	if err := repos.Equipment.Save(ctx, equipment); err != nil {
		t.Fatal(err)
	}
	if err := repos.Inventory.Save(ctx, inventory); err != nil {
		t.Fatal(err)
	}
	session := &gameSession{conn: &bufferConn{}, accountID: "acc", selectedCharacterID: 177, channel: channelcatalog.Channel{Group: "pvp"}}
	if err := service.handleChangePVPPrivateToNormal(session, nil); err != nil {
		t.Fatal(err)
	}
	if packet, _ := splitGameServerUpperPacket(t, session.conn.(*bufferConn).write.Bytes()); len(packet.Body) != 1 || packet.Body[0] != 1 {
		t.Fatalf("conversion failed: %x", packet.Body)
	}
	gotEquipment, _, err := repos.Equipment.Load(ctx, "177")
	if err != nil || len(gotEquipment.Entries) != 2 || gotEquipment.Entries["30"].ItemID != 999999 || gotEquipment.Entries["same-id-player"].ItemID != sameIDPlayerEquipment.ItemID || gotEquipment.Entries["same-id-player"].Extra["source"] != "player_drop" {
		t.Fatalf("mixed legacy equipment cleanup=%+v err=%v", gotEquipment, err)
	}
	gotInventory, _, err := repos.Inventory.Load(ctx, "177")
	if err != nil || len(gotInventory.Slots) != 1 || gotInventory.Slots["0:20"].ItemID != 888888 {
		t.Fatalf("mixed tagged inventory cleanup=%+v err=%v", gotInventory, err)
	}
}
