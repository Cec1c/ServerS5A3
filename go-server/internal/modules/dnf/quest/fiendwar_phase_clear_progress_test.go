package quest

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func fiendWarPhaseClearFixture(t *testing.T) (dnfrepo.Group, *Catalog, FiendWarPhaseClear) {
	t.Helper()
	r := memory.NewMemoryGroup()
	ctx := context.Background()
	input := FiendWarPhaseClear{
		CharacterID: "19",
		AccountID:   "account-19",
		InstanceID:  "112233445566778899aabbccddeeff00",
		CompletedAt: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC),
		ResetHour:   6,
	}
	if err := r.Character.Save(ctx, dnfrepo.CharacterRecord{CharacterID: "19", AccountID: input.AccountID}); err != nil {
		t.Fatal(err)
	}
	if err := r.Quest.Save(ctx, dnfrepo.QuestRecord{
		CharacterID: "19",
		States: map[int64]dnfrepo.QuestState{
			8643:  {Status: "active", ProgressValue: 10, UpdatedAt: input.CompletedAt.Add(-time.Hour)},
			99901: {Status: "active", ProgressValue: 10, UpdatedAt: input.CompletedAt.Add(-time.Hour)}, // role=11 title quest (must be untouched)
			12830: {Status: "active", ProgressValue: int64(packTriggerChannels(5, 5)), UpdatedAt: input.CompletedAt.Add(-time.Hour)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	c := &Catalog{byID: map[int64]Definition{
		8643:  {Type: "[raid phase clear]", SubType: 0, IntData: []int64{0, 2, 10, -1}},
		99901: {Type: "[raid phase clear]", SubType: 0, IntData: []int64{0, 2, 10, 11}},
		12830: {Type: "[raid phase clear]", SubType: 0, IntData: []int64{0, 0, 5, -1, 1, 0, 5, -1}},
	}}
	return r, c, input
}

func TestFiendWarPhaseClearRequiresTenDistinctServiceDaysAndExcludesRoleTitle(t *testing.T) {
	r, c, input := fiendWarPhaseClearFixture(t)
	o, _ := NewOwner(r)
	ctx := context.Background()
	for day := 0; day < 10; day++ {
		input.InstanceID = fmt.Sprintf("%032x", day+100)
		got, err := o.ApplyFiendWarPhaseClear(ctx, c, input)
		if err != nil || len(got) != 1 || got[0].QuestID != 8643 || !got[0].Changed || got[0].ProgressValue != int64(9-day) {
			t.Fatalf("day %d: got=%+v err=%v", day, got, err)
		}
		// Replay of same instance or a second clear on the same service day must not decrement again.
		for _, instance := range []string{input.InstanceID, fmt.Sprintf("%032x", day+200)} {
			replay := input
			replay.InstanceID = instance
			again, err := o.ApplyFiendWarPhaseClear(ctx, c, replay)
			if err != nil || len(again) != 0 {
				t.Fatalf("day %d replay %s: got=%+v err=%v", day, instance, again, err)
			}
		}
		input.CompletedAt = input.CompletedAt.Add(24 * time.Hour)
	}
	record, _, _ := r.Quest.Load(ctx, "19")
	if st := record.States[8643]; st.Status != "active" || st.ProgressValue != 0 || st.Extra["reward_state"] != "" {
		t.Fatalf("quest 8643 should reach 0 without auto-completing: %+v", st)
	}
	if st := record.States[99901]; st.ProgressValue != 10 {
		t.Fatalf("role-restricted Fiend War title quest must stay untouched: %+v", st)
	}
	if st := record.States[12830]; st.ProgressValue != int64(packTriggerChannels(5, 5)) {
		t.Fatalf("Anton quest must stay untouched: %+v", st)
	}
	// Already at 0 must not underflow.
	input.InstanceID = fmt.Sprintf("%032x", 999)
	got, err := o.ApplyFiendWarPhaseClear(ctx, c, input)
	if err != nil || len(got) != 0 {
		t.Fatalf("zero counter advanced: got=%+v err=%v", got, err)
	}
}

func TestFiendWarPhaseClearServiceDayBoundaryProgressFieldAndConcurrency(t *testing.T) {
	r, c, input := fiendWarPhaseClearFixture(t)
	ctx := context.Background()
	// Also verify a quest stored in record.Progress (not record.States) updates cleanly.
	if err := r.Quest.Save(ctx, dnfrepo.QuestRecord{
		CharacterID: "19",
		Progress: map[int64]dnfrepo.QuestState{
			8643: {Status: "active", ProgressValue: 10, UpdatedAt: input.CompletedAt.Add(-48 * time.Hour)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	o, _ := NewOwner(r)
	// 05:59:59 UTC+8 (21:59:59 UTC)
	input.CompletedAt = time.Date(2026, 11, 28, 21, 59, 59, 0, time.UTC)
	got, err := o.ApplyFiendWarPhaseClear(ctx, c, input)
	if err != nil || len(got) != 1 || got[0].ProgressValue != 9 {
		t.Fatalf("before 06:00 boundary failed: got=%+v err=%v", got, err)
	}
	// 06:00:00 UTC+8 (22:00:00 UTC) rolls into next service day
	input.CompletedAt = input.CompletedAt.Add(time.Second)
	var wg sync.WaitGroup
	changedCount := 0
	var mu sync.Mutex
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			attempt := input
			attempt.InstanceID = fmt.Sprintf("%032x", 500+idx)
			res, err := o.ApplyFiendWarPhaseClear(ctx, c, attempt)
			if err != nil {
				t.Errorf("concurrent attempt %d err=%v", idx, err)
				return
			}
			mu.Lock()
			changedCount += len(res)
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if changedCount != 1 {
		t.Fatalf("expected exactly 1 credit across concurrent clears on same service day, got %d", changedCount)
	}
	after, _, _ := r.Quest.Load(ctx, "19")
	if after.Progress[8643].ProgressValue != 8 {
		t.Fatalf("expected progress 8 in Progress field, got %+v", after.Progress[8643])
	}
	// Quest accepted after CompletedAt must not be credited.
	before := dnfrepo.CloneQuest(after)
	late := input
	late.CompletedAt = after.Progress[8643].UpdatedAt.Add(-time.Minute)
	late.InstanceID = fmt.Sprintf("%032x", 700)
	if res, err := o.ApplyFiendWarPhaseClear(ctx, c, late); err != nil || len(res) != 0 {
		t.Fatalf("backdated clear modified quest: res=%+v err=%v", res, err)
	}
	check, _, _ := r.Quest.Load(ctx, "19")
	if !reflect.DeepEqual(before, check) {
		t.Fatal("backdated clear mutated repository")
	}
}
