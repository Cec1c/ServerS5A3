package dungeon

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func TestBastetOrdealQuestGatedProgressionAndDailyReset(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	day1 := time.Date(2026, 12, 5, 20, 0, 0, 0, loc)
	beforeReset := time.Date(2026, 12, 6, 5, 59, 0, 0, loc)
	afterReset := time.Date(2026, 12, 6, 6, 1, 0, 0, loc)

	policy := DefaultBastetOrdealPolicy()
	var state BastetOrdealState
	active := map[int64]struct{}{}
	completed := map[int64]struct{}{}
	progress := func() BastetOrdealQuestProgress { return NewBastetOrdealQuestProgress(active, completed) }

	// No floor quest accepted: every Bastet dungeon is locked.
	for _, id := range []int64{4979, 4980, 4985, BastetOrdealNormalDungeonID, BastetOrdealHardDungeonID} {
		err := ValidateBastetOrdealEntry(state, progress(), id, day1, policy)
		var entryErr *BastetOrdealEntryError
		if !errors.Is(err, ErrBastetOrdealEntryLocked) || !errors.As(err, &entryErr) || entryErr.NextTutorialFloor != 1 || entryErr.NextQuestActive {
			t.Fatalf("dungeon %d before quest 1: got %v", id, err)
		}
	}

	for floor := 1; floor <= BastetOrdealTutorialCount; floor++ {
		id := BastetOrdealTutorialDungeonIDForFloor(floor)
		quest := BastetOrdealTutorialQuestID(floor)
		active[quest] = struct{}{}
		if got := progress().ActiveFloor(); got != floor {
			t.Fatalf("floor %d: active floor=%d", floor, got)
		}
		if err := ValidateBastetOrdealEntry(state, progress(), id, day1, policy); err != nil {
			t.Fatalf("floor %d with quest %d active should be enterable, got %v", floor, quest, err)
		}
		if floor < BastetOrdealTutorialCount {
			err := ValidateBastetOrdealEntry(state, progress(), id+1, day1, policy)
			var entryErr *BastetOrdealEntryError
			if !errors.As(err, &entryErr) || entryErr.Kind != BastetOrdealBlockTutorialLocked || !entryErr.NextQuestActive {
				t.Fatalf("floor %d: next floor should stay locked, got %v", floor, err)
			}
		}
		if _, err := ApplyBastetOrdealClear(&state, id, day1); err != nil {
			t.Fatalf("apply clear floor %d: %v", floor, err)
		}
		// A cleared floor cannot be replayed while its quest awaits turn-in.
		met := progress()
		met.ObjectiveMet[floor] = true
		err := ValidateBastetOrdealEntry(state, met, id, day1, policy)
		var pending *BastetOrdealEntryError
		if !errors.Is(err, ErrBastetOrdealEntryLocked) || !errors.As(err, &pending) ||
			pending.Kind != BastetOrdealBlockTutorialPendingTurnIn || pending.Floor != floor {
			t.Fatalf("floor %d replay before turn-in: got %v", floor, err)
		}
		delete(active, quest)
		completed[quest] = struct{}{}
		err = ValidateBastetOrdealEntry(state, progress(), id, day1, policy)
		var entryErr *BastetOrdealEntryError
		if !errors.As(err, &entryErr) || entryErr.Kind != BastetOrdealBlockTutorialAlreadyCleared || entryErr.HighestTutorialCleared != floor {
			t.Fatalf("floor %d re-entry after turn-in: got %v", floor, err)
		}
		if floor < BastetOrdealTutorialCount {
			if err := ValidateBastetOrdealEntry(state, progress(), BastetOrdealNormalDungeonID, day1, policy); !errors.Is(err, ErrBastetOrdealEntryLocked) {
				t.Fatalf("floor %d: repeat should stay locked, got %v", floor, err)
			}
		}
	}

	for _, id := range []int64{BastetOrdealNormalDungeonID, BastetOrdealHardDungeonID} {
		if err := ValidateBastetOrdealEntry(state, progress(), id, day1, policy); err != nil {
			t.Fatalf("%d should be unlocked after quest 7: %v", id, err)
		}
	}

	// Clearing 4986 consumes the shared daily repeat count for both 4986 and 4987.
	res, err := ApplyBastetOrdealClear(&state, BastetOrdealNormalDungeonID, day1)
	if err != nil {
		t.Fatalf("apply repeat clear: %v", err)
	}
	if !res.Repeatable || res.RepeatClearsToday != 1 {
		t.Fatalf("unexpected repeat result: %+v", res)
	}
	for _, repID := range []int64{BastetOrdealNormalDungeonID, BastetOrdealHardDungeonID} {
		err = ValidateBastetOrdealEntry(state, progress(), repID, beforeReset, policy)
		if !errors.Is(err, ErrDailyEntryLimit) {
			t.Fatalf("dungeon %d before 06:00 reset: expected ErrDailyEntryLimit, got %v", repID, err)
		}
	}
	if err := ValidateBastetOrdealEntry(state, progress(), BastetOrdealHardDungeonID, afterReset, policy); err != nil {
		t.Fatalf("4987 after 06:00 reset should be allowed: %v", err)
	}
}

func TestBastetOrdealOptionalTutorialDailyLimitAndUnlockAll(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, loc)

	strict := BastetOrdealPolicy{
		SequentialTutorial: true,
		TutorialDailyLimit: 2,
		RepeatDailyLimit:   1,
	}
	var state BastetOrdealState
	if _, err := ApplyBastetOrdealClear(&state, 4979, now); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyBastetOrdealClear(&state, 4980, now); err != nil {
		t.Fatal(err)
	}
	progress := NewBastetOrdealQuestProgress(
		map[int64]struct{}{BastetOrdealTutorialQuestID(3): {}},
		map[int64]struct{}{BastetOrdealTutorialQuestID(1): {}, BastetOrdealTutorialQuestID(2): {}},
	)
	err := ValidateBastetOrdealEntry(state, progress, 4981, now, strict)
	if !errors.Is(err, ErrDailyEntryLimit) {
		t.Fatalf("expected ErrDailyEntryLimit after 2 tutorial clears, got %v", err)
	}

	// Unlock-all override allows direct access to 4987 with no repeat limit when RepeatDailyLimit=0.
	freePolicy := BastetOrdealPolicy{SequentialTutorial: false, TutorialDailyLimit: 0, RepeatDailyLimit: 0}
	if err := ValidateBastetOrdealEntry(BastetOrdealState{}, BastetOrdealQuestProgress{}, BastetOrdealHardDungeonID, now, freePolicy); err != nil {
		t.Fatalf("free policy should allow 4987: %v", err)
	}
}

func TestLoadBastetOrdealStateRoundTrip(t *testing.T) {
	raw, err := json.Marshal(BastetOrdealState{
		HighestTutorialCleared: 5,
		TutorialDay:            20261205,
		TutorialClearsToday:    2,
	})
	if err != nil {
		t.Fatal(err)
	}
	acc := dnfrepo.AccountRecord{
		AccountID: "1001",
		Metadata:  map[string]string{BastetOrdealAccountMetadataKey: string(raw)},
	}
	got, err := LoadBastetOrdealState(acc)
	if err != nil {
		t.Fatalf("LoadBastetOrdealState: %v", err)
	}
	if got.HighestTutorialCleared != 5 || got.TutorialClearsToday != 2 {
		t.Fatalf("unexpected decoded state: %+v", got)
	}
}
