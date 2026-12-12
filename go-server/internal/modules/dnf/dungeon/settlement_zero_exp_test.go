package dungeon

import (
	"context"
	"errors"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/progression"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestOwnerCommitSettlementAllowZeroExperienceAndReplay(t *testing.T) {
	ctx := context.Background()
	tables, err := progression.Load(ctx, settlementTestSource())
	if err != nil {
		t.Fatal(err)
	}
	repos := memory.NewMemoryGroup()
	if err := repos.Account.Save(ctx, dnfrepo.AccountRecord{AccountID: "account-1"}); err != nil {
		t.Fatal(err)
	}
	if err := repos.Character.Save(ctx, dnfrepo.CharacterRecord{
		CharacterID: "19",
		AccountID:   "account-1",
		Level:       1,
		Stats:       map[string]int64{"exp": 90},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repos.Skill.Save(ctx, dnfrepo.SkillRecord{
		CharacterID: "19",
		Points:      dnfrepo.SkillPointState{TotalSP: 10, RemainingSP: 10, SyncedLevel: 1},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repos.Inventory.Save(ctx, dnfrepo.InventoryRecord{
		CharacterID: "19",
		Slots:       map[string]dnfrepo.ItemStack{},
	}); err != nil {
		t.Fatal(err)
	}
	owner, err := NewOwner(repos)
	if err != nil {
		t.Fatal(err)
	}

	// Default contract still rejects Experience == 0 when AllowZeroExperience is false.
	if _, err := owner.CommitSettlement(ctx, SettlementCommand{
		AccountID:     "account-1",
		CharacterID:   "19",
		CompletionKey: "bastet-run-1",
		Tables:        tables,
		Experience:    0,
	}); !errors.Is(err, ErrOwnerUnavailable) {
		t.Fatalf("default zero-exp error=%v want ErrOwnerUnavailable", err)
	}

	// Explicit AllowZeroExperience commits cleanly and preserves progression.
	result, err := owner.CommitSettlement(ctx, SettlementCommand{
		AccountID:           "account-1",
		CharacterID:         "19",
		CompletionKey:       "bastet-run-1",
		Tables:              tables,
		Experience:          0,
		AllowZeroExperience: true,
	})
	if err != nil {
		t.Fatalf("CommitSettlement(AllowZeroExperience): %v", err)
	}
	if result.Replayed || result.ExperienceGain != 0 || result.SPGain != 0 ||
		result.Character.Level != 1 || result.Character.Stats["exp"] != 90 ||
		result.Skill.Points.SyncedLevel != 1 {
		t.Fatalf("unexpected zero-exp commit result: %+v", result)
	}

	// Idempotent replay with AllowZeroExperience returns Replayed=true and ExperienceGain=0.
	replay, err := owner.CommitSettlement(ctx, SettlementCommand{
		AccountID:           "account-1",
		CharacterID:         "19",
		CompletionKey:       "bastet-run-1",
		Tables:              tables,
		Experience:          0,
		AllowZeroExperience: true,
	})
	if err != nil {
		t.Fatalf("replay CommitSettlement(AllowZeroExperience): %v", err)
	}
	if !replay.Replayed || replay.ExperienceGain != 0 || replay.SPGain != 0 ||
		replay.Character.Level != 1 || replay.Character.Stats["exp"] != 90 {
		t.Fatalf("unexpected zero-exp replay result: %+v", replay)
	}
}

func TestBastetOrdealDailyLimitRecheckedAtSettlement(t *testing.T) {
	ctx := context.Background()
	tables, err := progression.Load(ctx, settlementTestSource())
	if err != nil {
		t.Fatal(err)
	}
	repos := memory.NewMemoryGroup()
	if err := repos.Account.Save(ctx, dnfrepo.AccountRecord{AccountID: "account-1"}); err != nil {
		t.Fatal(err)
	}
	if err := repos.Character.Save(ctx, dnfrepo.CharacterRecord{
		CharacterID: "19",
		AccountID:   "account-1",
		Level:       1,
		Stats:       map[string]int64{"exp": 90},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repos.Skill.Save(ctx, dnfrepo.SkillRecord{
		CharacterID: "19",
		Points:      dnfrepo.SkillPointState{TotalSP: 10, RemainingSP: 10, SyncedLevel: 1},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repos.Inventory.Save(ctx, dnfrepo.InventoryRecord{
		CharacterID: "19",
		Slots:       map[string]dnfrepo.ItemStack{},
	}); err != nil {
		t.Fatal(err)
	}
	owner, err := NewOwner(repos)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	policy := DefaultBastetOrdealPolicy()
	cmd := SettlementCommand{AccountID: "account-1", CharacterID: "19", CompletionKey: "first", DungeonID: 4986, Tables: tables, AllowZeroExperience: true, BastetOrdealPolicy: &policy, UpdatedAt: now}
	first, err := owner.CommitSettlement(ctx, cmd)
	if err != nil || first.BastetOrdeal == nil || first.BastetOrdeal.RepeatClearsToday != 1 {
		t.Fatalf("first clear %+v: %v", first.BastetOrdeal, err)
	}
	if replay, err := owner.CommitSettlement(ctx, cmd); err != nil || !replay.Replayed {
		t.Fatalf("replay: %v %v", replay.Replayed, err)
	}
	// Two entries may pass admission before the first run settles.
	cmd.CompletionKey = "later"
	cmd.DungeonID = 4987
	if _, err := owner.CommitSettlement(ctx, cmd); !errors.Is(err, ErrDailyEntryLimit) {
		t.Fatalf("second same-day settlement error=%v", err)
	}
	account, _, err := repos.Account.Load(ctx, cmd.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	state, err := LoadBastetOrdealState(account)
	if err != nil || state.RepeatClearsOn(now) != 1 {
		t.Fatalf("persisted state=%+v err=%v", state, err)
	}
	cmd.UpdatedAt = now.Add(24 * time.Hour)
	if result, err := owner.CommitSettlement(ctx, cmd); err != nil || result.Replayed || result.BastetOrdeal == nil || result.BastetOrdeal.RepeatClearsToday != 1 {
		t.Fatalf("next day: %+v %v", result.BastetOrdeal, err)
	}
}
