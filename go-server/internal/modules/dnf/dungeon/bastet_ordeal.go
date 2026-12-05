package dungeon

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/premium"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

const (
	// BastetOrdealAccountMetadataKey stores account-shared 2018 Trial of the Ancient God
	// (Bastet's Ordeal / 太阳之城) tutorial progression and daily clear accounting.
	BastetOrdealAccountMetadataKey = "bastet_ordeal_state_v1"

	BastetOrdealTutorialFirstID int64 = 4979
	BastetOrdealTutorialLastID  int64 = 4985
	BastetOrdealTutorialCount         = 7

	BastetOrdealNormalDungeonID int64 = 4986 // 王室陵墓 (反复/普通)
	BastetOrdealHardDungeonID   int64 = 4987 // 巴斯泰托的试炼 (反复/困难)

	// BastetOrdealTutorialQuestFirstID..+6 are the per-floor clear-map quests
	// added to the PVF; worldmap/20180918_bastetordeal.wdm shows floor N only
	// while its quest is in progress and 4986/4987 after the last one.
	BastetOrdealTutorialQuestFirstID int64 = 8918
)

// ErrBastetOrdealEntryLocked indicates that the selected Bastet Ordeal dungeon
// cannot be entered at the account's current progression stage.
var ErrBastetOrdealEntryLocked = errors.New("bastet ordeal dungeon entry is locked by progression")

type BastetOrdealEntryBlockKind string

const (
	BastetOrdealBlockTutorialLocked         BastetOrdealEntryBlockKind = "tutorial_locked"
	BastetOrdealBlockTutorialAlreadyCleared BastetOrdealEntryBlockKind = "tutorial_already_cleared"
	BastetOrdealBlockTutorialPendingTurnIn  BastetOrdealEntryBlockKind = "tutorial_pending_turn_in"
	BastetOrdealBlockTutorialDailyLimit     BastetOrdealEntryBlockKind = "tutorial_daily_limit"
	BastetOrdealBlockRepeatLocked           BastetOrdealEntryBlockKind = "repeat_locked"
	BastetOrdealBlockRepeatDailyLimit       BastetOrdealEntryBlockKind = "repeat_daily_limit"
)

// BastetOrdealEntryError describes why entry to a Bastet Ordeal dungeon was refused.
type BastetOrdealEntryError struct {
	Kind                   BastetOrdealEntryBlockKind
	DungeonID              int64
	HighestTutorialCleared int
	NextTutorialFloor      int
	NextTutorialDungeonID  int64
	NextQuestActive        bool
	Floor                  int
	UsedToday              int
	DailyLimit             int
}

func (e *BastetOrdealEntryError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("bastet ordeal entry blocked: kind=%s dungeon=%d highest=%d used=%d/%d",
		e.Kind, e.DungeonID, e.HighestTutorialCleared, e.UsedToday, e.DailyLimit)
}

func (e *BastetOrdealEntryError) Unwrap() error {
	if e == nil {
		return nil
	}
	switch e.Kind {
	case BastetOrdealBlockTutorialDailyLimit, BastetOrdealBlockRepeatDailyLimit:
		return ErrDailyEntryLimit
	default:
		return ErrBastetOrdealEntryLocked
	}
}

// BastetOrdealPolicy controls progression and daily clear limits.
type BastetOrdealPolicy struct {
	// SequentialTutorial requires the character's floor quest to be in
	// progress for 4979..4985 and the last floor quest completed for 4986/4987.
	SequentialTutorial bool
	// TutorialDailyLimit caps account-wide tutorial clears per service day (06:00 UTC+8).
	// 0 means unlimited tutorial progression per day.
	TutorialDailyLimit int
	// RepeatDailyLimit caps shared account-wide repeatable clears across 4986/4987 per service day.
	// 0 means unlimited repeatable clears per day.
	RepeatDailyLimit int
}

// DefaultBastetOrdealPolicy enforces quest-driven 1..7 tutorial progression
// without a daily tutorial cap and applies the official 1/day account-shared
// clear cap to repeatable dungeons (4986/4987).
func DefaultBastetOrdealPolicy() BastetOrdealPolicy {
	return BastetOrdealPolicy{
		SequentialTutorial: true,
		TutorialDailyLimit: 0,
		RepeatDailyLimit:   1,
	}
}

// BastetOrdealState is the persisted account-shared clear ledger. Entry
// progression comes from character quests; HighestTutorialCleared is history.
type BastetOrdealState struct {
	HighestTutorialCleared int   `json:"highest_tutorial_cleared"`
	TutorialDay            int64 `json:"tutorial_day,omitempty"`
	TutorialClearsToday    int   `json:"tutorial_clears_today,omitempty"`
	RepeatDay              int64 `json:"repeat_day,omitempty"`
	RepeatClearsToday      int   `json:"repeat_clears_today,omitempty"`
}

// BastetOrdealClearResult summarizes the state transition committed on a boss clear.
type BastetOrdealClearResult struct {
	DungeonID              int64
	TutorialFloor          int
	Repeatable             bool
	PreviousHighestCleared int
	HighestTutorialCleared int
	UnlockedRepeatable     bool
	TutorialClearsToday    int
	RepeatClearsToday      int
}

func IsBastetOrdealTutorialDungeonID(dungeonID int64) bool {
	return dungeonID >= BastetOrdealTutorialFirstID && dungeonID <= BastetOrdealTutorialLastID
}

func IsBastetOrdealRepeatableDungeonID(dungeonID int64) bool {
	return dungeonID == BastetOrdealNormalDungeonID || dungeonID == BastetOrdealHardDungeonID
}

func IsBastetOrdealDungeonID(dungeonID int64) bool {
	return IsBastetOrdealTutorialDungeonID(dungeonID) || IsBastetOrdealRepeatableDungeonID(dungeonID)
}

// BastetOrdealTutorialFloor maps 4979..4985 -> 1..7, returning 0 for other dungeons.
func BastetOrdealTutorialFloor(dungeonID int64) int {
	if !IsBastetOrdealTutorialDungeonID(dungeonID) {
		return 0
	}
	return int(dungeonID - BastetOrdealTutorialFirstID + 1)
}

// BastetOrdealTutorialDungeonIDForFloor maps 1..7 -> 4979..4985.
func BastetOrdealTutorialDungeonIDForFloor(floor int) int64 {
	if floor < 1 || floor > BastetOrdealTutorialCount {
		return 0
	}
	return BastetOrdealTutorialFirstID + int64(floor-1)
}

// BastetOrdealDungeonDisplayName returns the Chinese display name for player notices.
func BastetOrdealDungeonDisplayName(dungeonID int64) string {
	switch dungeonID {
	case 4979:
		return "王室陵墓 第1层"
	case 4980:
		return "王室陵墓 第2层"
	case 4981:
		return "巴斯泰托的试炼 第1层"
	case 4982:
		return "巴斯泰托的试炼 第2层"
	case 4983:
		return "巴斯泰托的试炼 第3层"
	case 4984:
		return "巴斯泰托的试炼 第4层"
	case 4985:
		return "巴斯泰托的试炼 第5层"
	case BastetOrdealNormalDungeonID:
		return "王室陵墓（反复）"
	case BastetOrdealHardDungeonID:
		return "巴斯泰托的试炼（反复）"
	default:
		return fmt.Sprintf("巴斯泰托地下城(%d)", dungeonID)
	}
}

func (s BastetOrdealState) TutorialClearsOn(now time.Time) int {
	if now.IsZero() || s.TutorialDay != premium.ServiceDayID(now) {
		return 0
	}
	return s.TutorialClearsToday
}

func (s BastetOrdealState) RepeatClearsOn(now time.Time) int {
	if now.IsZero() || s.RepeatDay != premium.ServiceDayID(now) {
		return 0
	}
	return s.RepeatClearsToday
}

// LoadBastetOrdealState decodes account-shared Bastet Ordeal progression state.
func LoadBastetOrdealState(account dnfrepo.AccountRecord) (BastetOrdealState, error) {
	if strings.TrimSpace(account.AccountID) == "" {
		return BastetOrdealState{}, ErrSettlementStateInvalid
	}
	raw := strings.TrimSpace(account.Metadata[BastetOrdealAccountMetadataKey])
	if raw == "" {
		return BastetOrdealState{}, nil
	}
	var state BastetOrdealState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return BastetOrdealState{}, fmt.Errorf("%w: invalid bastet ordeal ledger: %v", ErrSettlementStateInvalid, err)
	}
	if state.HighestTutorialCleared < 0 || state.HighestTutorialCleared > BastetOrdealTutorialCount ||
		state.TutorialClearsToday < 0 || state.RepeatClearsToday < 0 {
		return BastetOrdealState{}, fmt.Errorf("%w: invalid bastet ordeal state values", ErrSettlementStateInvalid)
	}
	return state, nil
}

// BastetOrdealTutorialQuestID maps floor 1..7 to its clear-map quest.
func BastetOrdealTutorialQuestID(floor int) int64 {
	if floor < 1 || floor > BastetOrdealTutorialCount {
		return 0
	}
	return BastetOrdealTutorialQuestFirstID + int64(floor-1)
}

// BastetOrdealQuestProgress is one character's tutorial quest state.
// ObjectiveMet marks an active floor quest whose clear-map trigger is done
// but which has not been turned in yet.
type BastetOrdealQuestProgress struct {
	Active       [BastetOrdealTutorialCount + 1]bool
	ObjectiveMet [BastetOrdealTutorialCount + 1]bool
	Completed    [BastetOrdealTutorialCount + 1]bool
}

// NewBastetOrdealQuestProgress reads floor quest state from active/completed quest sets.
func NewBastetOrdealQuestProgress(active, completed map[int64]struct{}) BastetOrdealQuestProgress {
	var p BastetOrdealQuestProgress
	for floor := 1; floor <= BastetOrdealTutorialCount; floor++ {
		id := BastetOrdealTutorialQuestID(floor)
		_, p.Active[floor] = active[id]
		_, p.Completed[floor] = completed[id]
	}
	return p
}

// CompletedFloors counts consecutively completed floor quests from floor 1.
func (p BastetOrdealQuestProgress) CompletedFloors() int {
	n := 0
	for floor := 1; floor <= BastetOrdealTutorialCount && p.Completed[floor]; floor++ {
		n++
	}
	return n
}

// ActiveFloor returns the lowest floor whose quest is in progress, or 0.
func (p BastetOrdealQuestProgress) ActiveFloor() int {
	for floor := 1; floor <= BastetOrdealTutorialCount; floor++ {
		if p.Active[floor] && !p.Completed[floor] {
			return floor
		}
	}
	return 0
}

// RepeatUnlocked reports whether the last floor quest has been turned in.
func (p BastetOrdealQuestProgress) RepeatUnlocked() bool {
	return p.Completed[BastetOrdealTutorialCount]
}

// ValidateBastetOrdealEntry mirrors the world-map quest gates and applies the
// account-shared repeat daily cap.
func ValidateBastetOrdealEntry(state BastetOrdealState, progress BastetOrdealQuestProgress, dungeonID int64, now time.Time, policy BastetOrdealPolicy) error {
	if !IsBastetOrdealDungeonID(dungeonID) {
		return nil
	}
	if now.IsZero() {
		return ErrSettlementStateInvalid
	}
	completedFloors := progress.CompletedFloors()
	nextFloor := completedFloors + 1
	blocked := func(kind BastetOrdealEntryBlockKind) error {
		e := &BastetOrdealEntryError{
			Kind:                   kind,
			DungeonID:              dungeonID,
			HighestTutorialCleared: completedFloors,
			NextTutorialFloor:      nextFloor,
			NextTutorialDungeonID:  BastetOrdealTutorialDungeonIDForFloor(nextFloor),
		}
		if nextFloor <= BastetOrdealTutorialCount {
			e.NextQuestActive = progress.Active[nextFloor]
		}
		return e
	}
	if floor := BastetOrdealTutorialFloor(dungeonID); floor > 0 {
		if policy.SequentialTutorial {
			if progress.Completed[floor] {
				return blocked(BastetOrdealBlockTutorialAlreadyCleared)
			}
			if progress.ObjectiveMet[floor] {
				e := blocked(BastetOrdealBlockTutorialPendingTurnIn).(*BastetOrdealEntryError)
				e.Floor = floor
				return e
			}
			if !progress.Active[floor] {
				return blocked(BastetOrdealBlockTutorialLocked)
			}
		}
		if policy.TutorialDailyLimit > 0 {
			used := state.TutorialClearsOn(now)
			if used >= policy.TutorialDailyLimit {
				return &BastetOrdealEntryError{
					Kind:                   BastetOrdealBlockTutorialDailyLimit,
					DungeonID:              dungeonID,
					HighestTutorialCleared: completedFloors,
					UsedToday:              used,
					DailyLimit:             policy.TutorialDailyLimit,
				}
			}
		}
		return nil
	}

	// Repeatable dungeon (4986 / 4987)
	if policy.SequentialTutorial && !progress.RepeatUnlocked() {
		return blocked(BastetOrdealBlockRepeatLocked)
	}
	if policy.RepeatDailyLimit > 0 {
		used := state.RepeatClearsOn(now)
		if used >= policy.RepeatDailyLimit {
			return &BastetOrdealEntryError{
				Kind:                   BastetOrdealBlockRepeatDailyLimit,
				DungeonID:              dungeonID,
				HighestTutorialCleared: completedFloors,
				UsedToday:              used,
				DailyLimit:             policy.RepeatDailyLimit,
			}
		}
	}
	return nil
}

// ApplyBastetOrdealClear advances account-shared Bastet progression and daily clear counts.
func ApplyBastetOrdealClear(state *BastetOrdealState, dungeonID int64, now time.Time) (BastetOrdealClearResult, error) {
	if state == nil || now.IsZero() || !IsBastetOrdealDungeonID(dungeonID) {
		return BastetOrdealClearResult{}, ErrSettlementStateInvalid
	}
	day := premium.ServiceDayID(now)
	prevHighest := state.HighestTutorialCleared
	res := BastetOrdealClearResult{
		DungeonID:              dungeonID,
		PreviousHighestCleared: prevHighest,
	}
	if floor := BastetOrdealTutorialFloor(dungeonID); floor > 0 {
		res.TutorialFloor = floor
		if state.TutorialDay != day {
			state.TutorialDay = day
			state.TutorialClearsToday = 0
		}
		state.TutorialClearsToday++
		if floor > state.HighestTutorialCleared {
			state.HighestTutorialCleared = floor
		}
		res.HighestTutorialCleared = state.HighestTutorialCleared
		res.UnlockedRepeatable = prevHighest < BastetOrdealTutorialCount && state.HighestTutorialCleared == BastetOrdealTutorialCount
		res.TutorialClearsToday = state.TutorialClearsToday
		res.RepeatClearsToday = state.RepeatClearsOn(now)
		return res, nil
	}

	// Repeatable dungeon (4986 / 4987)
	res.Repeatable = true
	if state.RepeatDay != day {
		state.RepeatDay = day
		state.RepeatClearsToday = 0
	}
	state.RepeatClearsToday++
	res.HighestTutorialCleared = state.HighestTutorialCleared
	res.TutorialClearsToday = state.TutorialClearsOn(now)
	res.RepeatClearsToday = state.RepeatClearsToday
	return res, nil
}
