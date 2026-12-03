package quest

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func seekingReconcileTestCatalog() *Catalog {
	defs := []Definition{
		{
			ID: 10019, Path: "n_quest/anton/anton_limit_01.qst",
			Type: "[seeking]", Grade: "[daily mission]", LevelMin: 1, LevelMax: 99, Difficulty: "N",
			ExposedByNPC: 1, IntData: []int64{10157840, 3},
			RewardType: "[item]", RewardItems: []RewardItemRule{{ItemID: 10157918, Count: 5}},
		},
		{
			ID: 12829, Path: "n_quest/anton/anton_dimension_enter.qst",
			Type: "[seeking]", Grade: "[side]", LevelMin: 1, LevelMax: 99, Difficulty: "N",
			ExposedByNPC: 1, IntData: []int64{3262, 100},
			RewardType: "[item]", RewardItems: []RewardItemRule{
				{ItemID: 10095688, Count: 3},
				{ItemID: 10095689, Count: 3},
				{ItemID: 10095690, Count: 3},
				{ItemID: 10095687, Count: 1},
			},
		},
		{
			ID: 649, Path: "n_quest/slot/support_02.qst",
			Type: "[seeking]", Grade: "[side]", LevelMin: 1, LevelMax: 99, Difficulty: "N",
			ExposedByNPC: 1, IntData: []int64{0, 100000, 3033, 1000},
			RewardType: "[slot expansion]", RewardIntData: []int64{0},
		},
		{
			ID: 99001, Path: "n_quest/test/gold_only.qst",
			Type: "[seeking]", Grade: "[side]", LevelMin: 1, LevelMax: 99, Difficulty: "N",
			ExposedByNPC: 1, IntData: []int64{0, 100000},
		},
		{
			ID: 3763, Path: "n_quest/test/seek_and_meet.qst",
			Type: "[seek n meet npc]", Grade: "[epic]", LevelMin: 1, LevelMax: 99, Difficulty: "N",
			ExposedByNPC: 1, IntData: []int64{3033, 200, 79},
		},
	}
	byID := make(map[int64]Definition, len(defs))
	for _, d := range defs {
		byID[d.ID] = d
	}
	return &Catalog{ordered: defs, byID: byID}
}

func TestPlanStaleSeekingActiveTriggerRepairHandlesExpiredMissingAndAccountSharedItems(t *testing.T) {
	catalog := seekingReconcileTestCatalog()
	day1Evening := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)  // 20:00 +08:00
	day2Reset := time.Date(2026, 11, 29, 22, 0, 0, 0, time.UTC)    // 06:00 +08:00 next day
	day2Morning := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)   // 09:00 +08:00 next day

	record := dnfrepo.QuestRecord{
		CharacterID: "19",
		States: map[int64]dnfrepo.QuestState{
			10019: {Status: "active", TriggerType: 1, ProgressValue: 0},
			12829: {Status: "active", TriggerType: 0, ProgressValue: 0},
			99001: {Status: "active", TriggerType: 0, ProgressValue: 0},
			3763:  {Status: "active", TriggerType: 0, ProgressValue: 0},
		},
	}
	inv := dnfrepo.InventoryRecord{
		CharacterID: "19",
		Slots: map[string]dnfrepo.ItemStack{
			"0:10": {ItemID: 10157840, Count: 3, ExpireAt: day2Reset},
		},
	}
	accInv := dnfrepo.AccountInventoryRecord{
		AccountID: "acc",
		Slots: map[string]dnfrepo.ItemStack{
			"0:359": {ItemID: 3262, Count: 102},
		},
	}

	// Day 1 before 06:00 expiry: both 10019 (char bag) and 12829 (account shared) are satisfied.
	planDay1, err := catalog.PlanStaleSeekingActiveTriggerRepair(record, inv, accInv, day1Evening)
	if err != nil {
		t.Fatal(err)
	}
	if len(planDay1.Repairs) != 0 || len(planDay1.ChangedFields) != 0 {
		t.Fatalf("day1 unexpected repairs=%+v fields=%v", planDay1.Repairs, planDay1.ChangedFields)
	}

	// Day 2 after 06:00 expiry (even before expiration pass deletes the row):
	// 10019's 10157840 is expired -> reset 0 -> 1; 12829 (shared 3262), 99001 (gold-only, no character passed),
	// and 3763 ([seek n meet npc]) remain untouched.
	planExpired, err := catalog.PlanStaleSeekingActiveTriggerRepair(record, inv, accInv, day2Morning)
	if err != nil {
		t.Fatal(err)
	}
	if len(planExpired.Repairs) != 1 || planExpired.Repairs[0].QuestID != 10019 || planExpired.Repairs[0].CurrentTrigger != 1 {
		t.Fatalf("day2 expired repairs=%+v, want only quest 10019 -> 1", planExpired.Repairs)
	}
	if got := planExpired.Record.States[10019].ProgressValue; got != 1 {
		t.Fatalf("10019 progress=%d want 1", got)
	}
	if got := planExpired.Record.States[12829].ProgressValue; got != 0 {
		t.Fatalf("12829 account-shared seeking progress=%d want 0", got)
	}
	if got := planExpired.Record.States[99001].ProgressValue; got != 0 {
		t.Fatalf("99001 gold-only seeking progress=%d want 0", got)
	}
	if got := planExpired.Record.States[3763].ProgressValue; got != 0 {
		t.Fatalf("3763 seek-and-meet progress=%d want 0", got)
	}

	// After expiration pass deletes 10157840 completely: still resets 10019 0 -> 1.
	emptyInv := dnfrepo.InventoryRecord{CharacterID: "19", Slots: map[string]dnfrepo.ItemStack{}}
	planMissing, err := catalog.PlanStaleSeekingActiveTriggerRepair(record, emptyInv, accInv, day2Morning)
	if err != nil {
		t.Fatal(err)
	}
	if len(planMissing.Repairs) != 1 || planMissing.Repairs[0].QuestID != 10019 || planMissing.Record.States[10019].ProgressValue != 1 {
		t.Fatalf("missing item repairs=%+v state=%+v", planMissing.Repairs, planMissing.Record.States[10019])
	}

	// Idempotent once repaired to 1.
	planAgain, err := catalog.PlanStaleSeekingActiveTriggerRepair(planMissing.Record, emptyInv, accInv, day2Morning.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(planAgain.Repairs) != 0 || len(planAgain.ChangedFields) != 0 {
		t.Fatalf("second pass unexpectedly mutated: %+v", planAgain.Repairs)
	}
}

func TestPlanStaleSeekingActiveTriggerRepairWithCharacterHandlesGoldRequirement(t *testing.T) {
	catalog := seekingReconcileTestCatalog()
	now := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)

	record := dnfrepo.QuestRecord{
		CharacterID: "19",
		States: map[int64]dnfrepo.QuestState{
			649:   {Status: "active", TriggerType: 0, ProgressValue: 0},
			99001: {Status: "active", TriggerType: 0, ProgressValue: 0},
		},
	}
	inv := dnfrepo.InventoryRecord{
		CharacterID: "19",
		Slots: map[string]dnfrepo.ItemStack{
			"0:10": {ItemID: 3033, Count: 1000},
		},
	}
	rich := dnfrepo.CharacterRecord{CharacterID: "19", Stats: map[string]int64{"gold": 100000}}
	poor := dnfrepo.CharacterRecord{CharacterID: "19", Stats: map[string]int64{"gold": 99999}}

	planRich, err := catalog.PlanStaleSeekingActiveTriggerRepairWithCharacter(record, &rich, inv, dnfrepo.AccountInventoryRecord{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(planRich.Repairs) != 0 {
		t.Fatalf("rich character should not repair gold seeking quests: %+v", planRich.Repairs)
	}

	planPoor, err := catalog.PlanStaleSeekingActiveTriggerRepairWithCharacter(record, &poor, inv, dnfrepo.AccountInventoryRecord{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(planPoor.Repairs) != 2 || planPoor.Record.States[649].ProgressValue != 1 || planPoor.Record.States[99001].ProgressValue != 1 {
		t.Fatalf("poor character repairs=%+v states=%+v", planPoor.Repairs, planPoor.Record.States)
	}
	if got := planPoor.Record.States[649].Extra["seeking_reconcile_reason"]; got != "missing_required_seeking_gold" {
		t.Fatalf("649 reconcile reason=%q want missing_required_seeking_gold", got)
	}
}

func TestCountItemInMainAtIgnoresExpiredStacks(t *testing.T) {
	expireAt := time.Date(2026, 11, 29, 22, 0, 0, 0, time.UTC)
	inv := dnfrepo.InventoryRecord{
		CharacterID: "19",
		Slots: map[string]dnfrepo.ItemStack{
			"0:10": {ItemID: 10157840, Count: 3, ExpireAt: expireAt},
			"0:11": {ItemID: 10157840, Count: 2, ExpireAt: expireAt.Add(24 * time.Hour)},
		},
	}
	if got := countItemInMainAt(inv, 10157840, expireAt.Add(-time.Minute)); got != 5 {
		t.Fatalf("before expiry count=%d want 5", got)
	}
	if got := countItemInMainAt(inv, 10157840, expireAt); got != 2 {
		t.Fatalf("at expiry count=%d want 2", got)
	}
}

func TestApplyFinishSettlementRejectsExpiredSeekingMaterialAndAcceptsFreshMaterial(t *testing.T) {
	ctx := context.Background()
	repos := finishOwnerSeed(t, ctx)
	catalog := seekingReconcileTestCatalog()
	owner, err := NewOwner(repos)
	if err != nil {
		t.Fatal(err)
	}

	day2Reset := time.Date(2026, 11, 29, 22, 0, 0, 0, time.UTC)
	day2Morning := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	day3Reset := day2Reset.Add(24 * time.Hour)

	if err := repos.Quest.Save(ctx, dnfrepo.QuestRecord{
		CharacterID: "19",
		States: map[int64]dnfrepo.QuestState{
			10019: {Status: "active", TriggerType: 1, ProgressValue: 0},
		},
	}); err != nil {
		t.Fatal(err)
	}

	writeMaterial := func(expireAt time.Time) {
		raw := make([]byte, 0x77)
		binary.LittleEndian.PutUint16(raw[0:2], 10)
		binary.LittleEndian.PutUint32(raw[2:6], 10157840)
		binary.LittleEndian.PutUint32(raw[6:10], 3)
		if err := repos.Inventory.Save(ctx, dnfrepo.InventoryRecord{
			CharacterID: "19",
			Slots: map[string]dnfrepo.ItemStack{
				"0:10": {ItemID: 10157840, Count: 3, ExpireAt: expireAt, RawEntry: raw, Extra: map[string]string{"count": "3"}},
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Expired material must be rejected as missing on Day 2.
	writeMaterial(day2Reset)
	_, err = owner.ApplyFinishSettlement(ctx, catalog, FinishCommitInput{
		AccountID: "acc", CharacterID: "19", QuestID: 10019, Multiplier: 1,
		CommittedAt: day2Morning, Progression: finishOwnerProgression(t), AllocateItem: finishOwnerAllocator(nil),
	})
	if !errors.Is(err, ErrFinishRequiredItemsMissing) {
		t.Fatalf("expired material finish err=%v, want ErrFinishRequiredItemsMissing", err)
	}

	// Fresh Day 2 material completes cleanly.
	writeMaterial(day3Reset)
	res, err := owner.ApplyFinishSettlement(ctx, catalog, FinishCommitInput{
		AccountID: "acc", CharacterID: "19", QuestID: 10019, Multiplier: 1,
		CommittedAt: day2Morning, Progression: finishOwnerProgression(t), AllocateItem: finishOwnerAllocator(nil),
	})
	if err != nil {
		t.Fatalf("fresh material finish err=%v", err)
	}
	if len(res.ConsumedItems) != 1 || res.ConsumedItems[0].ItemID != 10157840 || res.ConsumedItems[0].Delta != 3 {
		t.Fatalf("unexpected consumed=%+v", res.ConsumedItems)
	}
	if len(res.Items) != 1 || res.Items[0].ItemID != 10157918 || res.Items[0].Delta != 5 {
		t.Fatalf("unexpected reward items=%+v", res.Items)
	}
}
