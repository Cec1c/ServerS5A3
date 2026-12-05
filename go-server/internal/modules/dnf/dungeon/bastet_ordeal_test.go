package dungeon

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func TestBastetOrdealSequentialProgressionAndDailyReset(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	day1 := time.Date(2026, 12, 5, 20, 0, 0, 0, loc)
	beforeReset := time.Date(2026, 12, 6, 5, 59, 0, 0, loc)
	afterReset := time.Date(2026, 12, 6, 6, 1, 0, 0, loc)

	policy := DefaultBastetOrdealPolicy()
	var state BastetOrdealState

	// Cannot skip ahead to floor 2 or repeatable dungeons before floor 1.
	for _, lockedID := range []int64{4980, 4985, BastetOrdealNormalDungeonID, BastetOrdealHardDungeonID} {
		err := ValidateBastetOrdealEntry(state, lockedID, day1, policy)
		if !errors.Is(err, ErrBastetOrdealEntryLocked) {
			t.Fatalf("dungeon %d: expected ErrBastetOrdealEntryLocked, got %v", lockedID, err)
		}
	}

	// Walk sequentially through tutorial floors 1..7 (4979..4985).
	for floor := 1; floor <= BastetOrdealTutorialCount; floor++ {
		id := BastetOrdealTutorialDungeonIDForFloor(floor)
		if err := ValidateBastetOrdealEntry(state, id, day1, policy); err != nil {
			t.Fatalf("floor %d (%d) should be enterable, got %v", floor, id, err)
		}
		res, err := ApplyBastetOrdealClear(&state, id, day1)
		if err != nil {
			t.Fatalf("apply clear floor %d: %v", floor, err)
		}
		if res.HighestTutorialCleared != floor {
			t.Fatalf("floor %d: highest=%d want=%d", floor, res.HighestTutorialCleared, floor)
		}
		if (floor == 7) != res.UnlockedRepeatable {
			t.Fatalf("floor %d: unlockedRepeatable=%v", floor, res.UnlockedRepeatable)
		}
		// Re-entering already-cleared floor is blocked cleanly.
		err = ValidateBastetOrdealEntry(state, id, day1, policy)
		var entryErr *BastetOrdealEntryError
		if !errors.As(err, &entryErr) || entryErr.Kind != BastetOrdealBlockTutorialAlreadyCleared {
			t.Fatalf("floor %d re-entry: expected TutorialAlreadyCleared, got %v", floor, err)
		}
	}

	// Repeatable dungeons 4986 and 4987 are now both unlocked and share 1/day limit.
	if err := ValidateBastetOrdealEntry(state, BastetOrdealNormalDungeonID, day1, policy); err != nil {
		t.Fatalf("4986 should be unlocked after 7 tutorials: %v", err)
	}
	if err := ValidateBastetOrdealEntry(state, BastetOrdealHardDungeonID, day1, policy); err != nil {
		t.Fatalf("4987 should be unlocked after 7 tutorials: %v", err)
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
		err = ValidateBastetOrdealEntry(state, repID, beforeReset, policy)
		if !errors.Is(err, ErrDailyEntryLimit) {
			t.Fatalf("dungeon %d before 06:00 reset: expected ErrDailyEntryLimit, got %v", repID, err)
		}
	}

	// After 06:00 UTC+8 service day reset, repeatable dungeons open again.
	if err := ValidateBastetOrdealEntry(state, BastetOrdealHardDungeonID, afterReset, policy); err != nil {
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
	err := ValidateBastetOrdealEntry(state, 4981, now, strict)
	if !errors.Is(err, ErrDailyEntryLimit) {
		t.Fatalf("expected ErrDailyEntryLimit after 2 tutorial clears, got %v", err)
	}

	// Unlock-all override allows direct access to 4987 with no repeat limit when RepeatDailyLimit=0.
	freePolicy := BastetOrdealPolicy{SequentialTutorial: false, TutorialDailyLimit: 0, RepeatDailyLimit: 0}
	if err := ValidateBastetOrdealEntry(BastetOrdealState{}, BastetOrdealHardDungeonID, now, freePolicy); err != nil {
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
