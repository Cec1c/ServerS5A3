package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfprofession "longheng.io/server/internal/modules/dnf/profession"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfquest "longheng.io/server/internal/modules/dnf/quest"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
)

func finishSeekingFixCatalog(t *testing.T) *dnfquest.Catalog {
	t.Helper()
	source := finishBridgePVFSource{
		dnfquest.DefaultList: "10019 `anton/anton_limit_01.qst`\n12829 `anton/anton_dimension_enter.qst`\n649 `slot/support_02.qst`\n",
		"n_quest/anton/anton_limit_01.qst": "[grade]\n`[daily mission]`\n[type]\n`[seeking]`\n[difficulty]\n`N`\n" +
			"[level]\n1 99\n[job]\n`[all]`\n[exposed by npc]\n1\n[int data]\n10157840 3\n" +
			"[reward type]\n`[item]`\n[reward int data]\n10157918 5\n",
		"n_quest/anton/anton_dimension_enter.qst": "[grade]\n`[side]`\n[type]\n`[seeking]`\n[difficulty]\n`N`\n" +
			"[level]\n1 99\n[job]\n`[all]`\n[exposed by npc]\n1\n[int data]\n3262 100\n" +
			"[reward type]\n`[item]`\n[reward int data]\n10095688 3 10095689 3 10095690 3 10095687 1\n",
		"n_quest/slot/support_02.qst": "[grade]\n`[side]`\n[type]\n`[seeking]`\n[difficulty]\n`N`\n" +
			"[level]\n1 99\n[job]\n`[all]`\n[exposed by npc]\n1\n[int data]\n0 100000 3033 1000\n" +
			"[reward type]\n`[slot expansion]`\n[reward int data]\n0\n",
	}
	index, err := dnfpvf.Build(context.Background(), source, dnfpvf.BuildOptions{Lists: []string{dnfquest.DefaultList}})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := dnfquest.Load(context.Background(), index)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func makeRawStackEntry(slot uint16, itemID, count uint32) []byte {
	raw := make([]byte, currentItemListEntryWireSize)
	binary.LittleEndian.PutUint16(raw[0:2], slot)
	binary.LittleEndian.PutUint32(raw[2:6], itemID)
	binary.LittleEndian.PutUint32(raw[6:10], count)
	return raw
}

func TestCurrentFinishQuestInventoryFullRepliesErrorCode4AndRollsBack(t *testing.T) {
	ctx := context.Background()
	repositories := dnfrepomemory.NewMemoryGroup()
	accountID := defaultAccountPrefix + "12406"
	if err := repositories.Character.Save(ctx, dnfrepo.CharacterRecord{
		CharacterID: "6071", AccountID: accountID, Job: "2", Level: 1,
		Stats: map[string]int64{"exp": 0, "grow_type": 0},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repositories.Skill.Save(ctx, dnfrepo.SkillRecord{
		CharacterID: "6071", Points: dnfrepo.SkillPointState{SyncedLevel: 1},
		Layouts: map[int]dnfrepo.SkillLayout{currentSkillInfoTreeIndex: {}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repositories.Equipment.Save(ctx, dnfrepo.EquipmentRecord{CharacterID: "6071"}); err != nil {
		t.Fatal(err)
	}
	if err := repositories.Quest.Save(ctx, dnfrepo.QuestRecord{
		CharacterID: "6071",
		States: map[int64]dnfrepo.QuestState{
			12829: {Status: "active", TriggerType: 0, ProgressValue: 0},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repositories.AccountInventory.Save(ctx, dnfrepo.AccountInventoryRecord{
		AccountID: accountID,
		Slots: map[string]dnfrepo.ItemStack{
			"0:359": {ItemID: 3262, Count: 102, RawEntry: makeRawStackEntry(359, 3262, 102)},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Fill consumable tab 0:65..0:94 (30/32) leaving only 2 free slots (0:95, 0:96),
	// mirroring ZZY's exact live state where quest 12829 needs 4 distinct waste slots.
	slots := make(map[string]dnfrepo.ItemStack, 36)
	for slot := uint16(3); slot <= 8; slot++ {
		slots[fmt.Sprintf("0:%d", slot)] = dnfrepo.ItemStack{ItemID: 990000 + int64(slot), Count: 1, RawEntry: makeRawStackEntry(slot, 990000+uint32(slot), 1)}
	}
	for slot := uint16(65); slot <= 94; slot++ {
		slots[fmt.Sprintf("0:%d", slot)] = dnfrepo.ItemStack{ItemID: 991000 + int64(slot), Count: 1, RawEntry: makeRawStackEntry(slot, 991000+uint32(slot), 1)}
	}
	if err := repositories.Inventory.Save(ctx, dnfrepo.InventoryRecord{
		CharacterID: "6071",
		Slots:       slots,
	}); err != nil {
		t.Fatal(err)
	}

	// Allocator enforces the 32-slot consumable range [65..96] and returns errDungeonPickupInventoryFull.
	consumableAllocator := func(record *dnfrepo.InventoryRecord, req dnfquest.FinishItemGrantRequest) ([]dnfquest.FinishCommittedItem, error) {
		for slot := uint16(65); slot <= 96; slot++ {
			key := fmt.Sprintf("0:%d", slot)
			if _, used := record.Slots[key]; used {
				continue
			}
			raw := makeRawStackEntry(slot, uint32(req.ItemID), uint32(req.Count))
			record.Slots[key] = dnfrepo.ItemStack{ItemID: req.ItemID, Count: req.Count, RawEntry: raw}
			return []dnfquest.FinishCommittedItem{{
				SlotKey: key, SlotIndex: slot, ItemID: req.ItemID,
				Delta: req.Count, PostCount: req.Count, CountOrSeed: uint32(req.Count), RawEntry: raw,
			}}, nil
		}
		return nil, errDungeonPickupInventoryFull
	}

	catalog := finishSeekingFixCatalog(t)
	conn := &bufferConn{}
	service := &Service{
		options:            options{gameUpperBodyCodec: gameUpperBodyCodecPlain, accountID: accountID},
		questCatalog:       catalog,
		repositoryProvider: func() (dnfrepo.Group, bool) { return repositories, true },
	}
	session := &gameSession{
		conn: conn, connID: "zzy-12829-inv-full",
		channel: channelcatalog.Channel{ID: 19}, selectedCharacterID: 6071,
	}
	req := dnfquest.FinishQuestRequest{
		QuestID:           12829,
		RewardSelectIndex: ^uint16(0),
		Multiplier:        1,
		Reserved:          dnfquest.CurrentFinishQuestObservedTailMarker,
	}

	if err := service.handleCurrentFinishQuestWithResources(session, req, repositories, catalog, finishBridgeProgression(t), consumableAllocator); err != nil {
		t.Fatalf("finish handler returned error: %v", err)
	}
	packets := splitAllFinishBridgePackets(t, conn.write.Bytes())
	if len(packets) != 1 {
		t.Fatalf("inventory-full op34 emitted %d packets, want 1", len(packets))
	}
	if packets[0].Header.Classification != dnfproto.DefaultChannelClassification ||
		packets[0].Header.MsgID != uint16(dnfenum.CmdPacketFinishQuest) ||
		!bytes.Equal(packets[0].Body, []byte{0x00, currentDungeonPickupInventoryFullCode}) {
		t.Fatalf("inventory-full op34 packet=%+v body=%x want code=%d",
			packets[0].Header, packets[0].Body, currentDungeonPickupInventoryFullCode)
	}

	// Verify atomic rollback: quest still active, 3262 untouched, bag untouched.
	qRec, _, err := repositories.Quest.Load(ctx, "6071")
	if err != nil || qRec.States[12829].Status != "active" {
		t.Fatalf("quest mutated after inventory full: %+v err=%v", qRec.States[12829], err)
	}
	accRec, _, err := repositories.AccountInventory.Load(ctx, accountID)
	if err != nil || accRec.Slots["0:359"].Count != 102 {
		t.Fatalf("account gold cubes mutated after inventory full: %+v err=%v", accRec.Slots["0:359"], err)
	}

	// Free 2 consumable slots (now 4 free: 93..96) and retry -> completes cleanly!
	inv, _, err := repositories.Inventory.Load(ctx, "6071")
	if err != nil {
		t.Fatal(err)
	}
	delete(inv.Slots, "0:93")
	delete(inv.Slots, "0:94")
	if err := repositories.Inventory.Save(ctx, inv); err != nil {
		t.Fatal(err)
	}
	conn.write.Reset()
	if err := service.handleCurrentFinishQuestWithResources(session, req, repositories, catalog, finishBridgeProgression(t), consumableAllocator); err != nil {
		t.Fatalf("retry after freeing slots returned error: %v", err)
	}
	retryPackets := splitAllFinishBridgePackets(t, conn.write.Bytes())
	if len(retryPackets) == 0 || retryPackets[0].Header.MsgID != uint16(dnfenum.CmdPacketFinishQuest) || retryPackets[0].Body[0] != 0x01 {
		t.Fatalf("retry after freeing slots did not succeed: %+v", retryPackets)
	}
	qRec, _, _ = repositories.Quest.Load(ctx, "6071")
	if qRec.States[12829].Status != "completed" {
		t.Fatalf("12829 status=%q want completed", qRec.States[12829].Status)
	}
	accRec, _, _ = repositories.AccountInventory.Load(ctx, accountID)
	if accRec.Slots["0:359"].Count != 2 {
		t.Fatalf("remaining gold cubes=%d want 2", accRec.Slots["0:359"].Count)
	}
}

func TestCurrentFinishQuestStackLimitAndInvalidItemAndProfessionErrorsReplyFailureCode22(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want byte
	}{
		{"inventory_full", errDungeonPickupInventoryFull, currentDungeonPickupInventoryFullCode},
		{"stack_limit", errDungeonPickupStackLimit, 22},
		{"invalid_item", errDungeonPickupItemInvalid, 22},
		{"profession_unavailable", dnfquest.ErrFinishProfessionUnavailable, 22},
		{"profession_out_of_step", dnfprofession.ErrTransitionOutOfStep, 22},
		{"profession_invalid", dnfprofession.ErrTransitionInvalid, 22},
		{"profession_profile_missing", dnfprofession.ErrProfileMissing, 22},
		{"profession_skill_missing", dnfprofession.ErrSkillMissing, 22},
		{"profession_skill_grant", dnfprofession.ErrSkillGrant, 22},
	} {
		code, ok := currentFinishQuestFailureCode(tc.err)
		if !ok || code != tc.want {
			t.Fatalf("%s: failureCode=(%d,%v) want (%d,true)", tc.name, code, ok, tc.want)
		}
	}

	for _, allocErr := range []error{errDungeonPickupStackLimit, errDungeonPickupItemInvalid} {
		repositories := finishBridgeSeed(t)
		conn := &bufferConn{}
		service := &Service{
			options:            options{gameUpperBodyCodec: gameUpperBodyCodecPlain},
			repositoryProvider: func() (dnfrepo.Group, bool) { return repositories, true },
		}
		session := &gameSession{conn: conn, connID: "finish-failure-code-22", selectedCharacterID: 19}
		if err := service.handleCurrentFinishQuestWithResources(
			session, finishBridgeRequest(), repositories, finishBridgeCatalog(t), finishBridgeProgression(t), finishBridgeAllocator(allocErr),
		); err != nil {
			t.Fatalf("finish with %v returned error: %v", allocErr, err)
		}
		packets := splitAllFinishBridgePackets(t, conn.write.Bytes())
		if len(packets) != 1 || packets[0].Header.MsgID != uint16(dnfenum.CmdPacketFinishQuest) || !bytes.Equal(packets[0].Body, []byte{0x00, 22}) {
			t.Fatalf("finish with %v reply=%+v want single failure code 22", allocErr, packets)
		}
	}
}

func TestDailySeekingQuest10019ExpiredMaterialReconcilesAcrossSnapshotTriggerAndSameSessionRetry(t *testing.T) {
	ctx := context.Background()
	repositories := finishBridgeSeed(t)
	accountID := defaultAccountPrefix + "1"
	day1Evening := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) // 20:00 +08:00
	day2Reset := time.Date(2026, 11, 29, 22, 0, 0, 0, time.UTC)   // 06:00 +08:00
	day2Morning := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)  // 09:00 +08:00
	day3Reset := day2Reset.Add(24 * time.Hour)

	catalog := finishSeekingFixCatalog(t)
	if err := repositories.Quest.Save(ctx, dnfrepo.QuestRecord{
		CharacterID: "19",
		States: map[int64]dnfrepo.QuestState{
			10019: {Status: "active", TriggerType: 1, ProgressValue: 1},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repositories.Inventory.Save(ctx, dnfrepo.InventoryRecord{
		CharacterID: "19",
		Slots: map[string]dnfrepo.ItemStack{
			"0:10": {ItemID: 10157840, Count: 3, ExpireAt: day2Reset, RawEntry: makeRawStackEntry(10, 10157840, 3)},
		},
	}); err != nil {
		t.Fatal(err)
	}

	now := day1Evening
	conn := &bufferConn{}
	service := &Service{
		options:            options{gameUpperBodyCodec: gameUpperBodyCodecPlain, accountID: accountID},
		questCatalog:       catalog,
		gameplayTimers:     &processGameplayTimeQueue{now: func() time.Time { return now }},
		repositoryProvider: func() (dnfrepo.Group, bool) { return repositories, true },
	}
	session := &gameSession{
		conn: conn, connID: "daily-10019-reconcile",
		channel: channelcatalog.Channel{ID: 19}, selectedCharacterID: 19,
	}

	// 0. Day 1: player finishes collecting 10157840 -> op33 sets progress 1 -> 0 AND suppresses replay key in session.
	triggerBody := []byte{0x21, 0x00, byte(10019 & 0xff), byte(10019 >> 8), 0x01, 0x00}
	if err := service.handleCurrentSetQuestTrigger(session, triggerBody); err != nil {
		t.Fatalf("day1 op33 error: %v", err)
	}
	qRec, _, _ := repositories.Quest.Load(ctx, "19")
	if qRec.States[10019].ProgressValue != 0 {
		t.Fatalf("day1 10019 progress=%d want 0", qRec.States[10019].ProgressValue)
	}

	// 1. Same session stays online across 06:00 -> clicking Finish on 10019 -> op34 failure 22 + reconciled op574 (trigger=1) + replay cache cleared!
	now = day2Morning
	conn.write.Reset()
	req := dnfquest.FinishQuestRequest{
		QuestID:           10019,
		RewardSelectIndex: ^uint16(0),
		Multiplier:        1,
		Reserved:          dnfquest.CurrentFinishQuestObservedTailMarker,
	}
	if err := service.handleCurrentFinishQuestWithResources(session, req, repositories, catalog, finishBridgeProgression(t), finishBridgeAllocator(nil)); err != nil {
		t.Fatalf("expired op34 finish error: %v", err)
	}
	finishPackets := splitAllFinishBridgePackets(t, conn.write.Bytes())
	if len(finishPackets) != 2 ||
		finishPackets[0].Header.MsgID != uint16(dnfenum.CmdPacketFinishQuest) || !bytes.Equal(finishPackets[0].Body, []byte{0x00, 22}) ||
		finishPackets[1].Header.MsgID != currentActiveQuestSnapshotMsgID {
		t.Fatalf("expected op34 fail(22) + op574 reconcile snapshot, got %+v", finishPackets)
	}
	if gotTrigger := binary.LittleEndian.Uint32(finishPackets[1].Body[6:10]); gotTrigger != 1 {
		t.Fatalf("reconciled op574 trigger=%d want 1", gotTrigger)
	}
	qRec, _, _ = repositories.Quest.Load(ctx, "19")
	if qRec.States[10019].ProgressValue != 1 {
		t.Fatalf("persisted 10019 progress=%d want 1", qRec.States[10019].ProgressValue)
	}

	// 2. Sending op33 (TriggerType=1, IsIncrement=false) in the SAME session without fresh 10157840 is rejected (code 22) and leaves progress=1.
	conn.write.Reset()
	if err := service.handleCurrentSetQuestTrigger(session, triggerBody); err != nil {
		t.Fatalf("op33 missing material error: %v", err)
	}
	trigFail := splitAllFinishBridgePackets(t, conn.write.Bytes())
	if len(trigFail) != 1 || trigFail[0].Header.MsgID != uint16(dnfenum.CmdPacketSetQuestTrigger) || !bytes.Equal(trigFail[0].Body, []byte{0x00, 22}) {
		t.Fatalf("op33 without materials reply=%+v want failure 22", trigFail)
	}
	qRec, _, _ = repositories.Quest.Load(ctx, "19")
	if qRec.States[10019].ProgressValue != 1 {
		t.Fatalf("op33 without materials mutated progress=%d want 1", qRec.States[10019].ProgressValue)
	}

	// 3. Re-collect 3 fresh Day 2 10157840 in the SAME session (no relog!) -> op33 MUST NOT be suppressed; transitions 1 -> 0 -> op34 completes cleanly!
	if err := repositories.Inventory.Save(ctx, dnfrepo.InventoryRecord{
		CharacterID: "19",
		Slots: map[string]dnfrepo.ItemStack{
			"0:11": {ItemID: 10157840, Count: 3, ExpireAt: day3Reset, RawEntry: makeRawStackEntry(11, 10157840, 3)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	conn.write.Reset()
	if err := service.handleCurrentSetQuestTrigger(session, triggerBody); err != nil {
		t.Fatalf("same-session op33 fresh material error: %v", err)
	}
	qRec, _, _ = repositories.Quest.Load(ctx, "19")
	if qRec.States[10019].ProgressValue != 0 {
		t.Fatalf("same-session op33 with fresh materials progress=%d want 0 (was replay suppressed?)", qRec.States[10019].ProgressValue)
	}
	conn.write.Reset()
	if err := service.handleCurrentFinishQuestWithResources(session, req, repositories, catalog, finishBridgeProgression(t), finishBridgeAllocator(nil)); err != nil {
		t.Fatalf("op34 fresh material error: %v", err)
	}
	finOK := splitAllFinishBridgePackets(t, conn.write.Bytes())
	if len(finOK) == 0 || finOK[0].Header.MsgID != uint16(dnfenum.CmdPacketFinishQuest) || finOK[0].Body[0] != 0x01 {
		t.Fatalf("op34 fresh material did not succeed: %+v", finOK)
	}
	qRec, _, _ = repositories.Quest.Load(ctx, "19")
	if qRec.States[10019].Status != "completed" {
		t.Fatalf("10019 final status=%q want completed", qRec.States[10019].Status)
	}
}

func TestGoldSeekingQuest649InsufficientGoldReconcilesAndGuardsTrigger(t *testing.T) {
	ctx := context.Background()
	repositories := finishBridgeSeed(t)
	accountID := defaultAccountPrefix + "1"
	catalog := finishSeekingFixCatalog(t)

	character, found, err := repositories.Character.Load(ctx, "19")
	if err != nil || !found {
		t.Fatalf("load char found=%v err=%v", found, err)
	}
	character.Stats["gold"] = 50000 // Quest 649 requires 100000 gold + 1000x item 3033.
	if err := repositories.Character.Save(ctx, character); err != nil {
		t.Fatal(err)
	}
	if err := repositories.Inventory.Save(ctx, dnfrepo.InventoryRecord{
		CharacterID: "19",
		Slots: map[string]dnfrepo.ItemStack{
			"0:10": {ItemID: 3033, Count: 1000, RawEntry: makeRawStackEntry(10, 3033, 1000)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repositories.Quest.Save(ctx, dnfrepo.QuestRecord{
		CharacterID: "19",
		States: map[int64]dnfrepo.QuestState{
			649: {Status: "active", TriggerType: 0, ProgressValue: 0},
		},
	}); err != nil {
		t.Fatal(err)
	}

	conn := &bufferConn{}
	service := &Service{
		options:            options{gameUpperBodyCodec: gameUpperBodyCodecPlain, accountID: accountID},
		questCatalog:       catalog,
		repositoryProvider: func() (dnfrepo.Group, bool) { return repositories, true },
	}
	session := &gameSession{
		conn: conn, connID: "gold-649-reconcile",
		channel: channelcatalog.Channel{ID: 19}, selectedCharacterID: 19,
	}

	// 1. Clicking Finish while gold < 100000 -> op34 fail(22) + reconciled op574 (trigger=1).
	req := dnfquest.FinishQuestRequest{
		QuestID:           649,
		RewardSelectIndex: ^uint16(0),
		Multiplier:        1,
		Reserved:          dnfquest.CurrentFinishQuestObservedTailMarker,
	}
	if err := service.handleCurrentFinishQuestWithResources(session, req, repositories, catalog, finishBridgeProgression(t), finishBridgeAllocator(nil)); err != nil {
		t.Fatalf("gold-missing op34 finish error: %v", err)
	}
	finPackets := splitAllFinishBridgePackets(t, conn.write.Bytes())
	if len(finPackets) != 2 ||
		finPackets[0].Header.MsgID != uint16(dnfenum.CmdPacketFinishQuest) || !bytes.Equal(finPackets[0].Body, []byte{0x00, 22}) ||
		finPackets[1].Header.MsgID != currentActiveQuestSnapshotMsgID ||
		binary.LittleEndian.Uint32(finPackets[1].Body[6:10]) != 1 {
		t.Fatalf("gold-missing op34 expected fail(22)+op574(trigger=1), got %+v", finPackets)
	}

	// 2. Sending op33 while gold < 100000 -> rejected with failure 22, progress stays 1.
	conn.write.Reset()
	triggerBody := []byte{0x21, 0x00, byte(649 & 0xff), byte(649 >> 8), 0x00, 0x00}
	if err := service.handleCurrentSetQuestTrigger(session, triggerBody); err != nil {
		t.Fatalf("gold-missing op33 error: %v", err)
	}
	trigFail := splitAllFinishBridgePackets(t, conn.write.Bytes())
	if len(trigFail) != 1 || trigFail[0].Header.MsgID != uint16(dnfenum.CmdPacketSetQuestTrigger) || !bytes.Equal(trigFail[0].Body, []byte{0x00, 22}) {
		t.Fatalf("gold-missing op33 reply=%+v want failure 22", trigFail)
	}

	// 3. Replenish gold to 100000 -> op33 transitions 1 -> 0 cleanly.
	character.Stats["gold"] = 100000
	if err := repositories.Character.Save(ctx, character); err != nil {
		t.Fatal(err)
	}
	conn.write.Reset()
	if err := service.handleCurrentSetQuestTrigger(session, triggerBody); err != nil {
		t.Fatalf("gold-ready op33 error: %v", err)
	}
	qRec, _, _ := repositories.Quest.Load(ctx, "19")
	if qRec.States[649].ProgressValue != 0 {
		t.Fatalf("gold-ready op33 progress=%d want 0", qRec.States[649].ProgressValue)
	}
}
