package fiendwar

import (
	"reflect"
	"testing"
	"time"
)

func TestFiendWarReservationRestoresTimersAndPreservesOtherSide(t *testing.T) {
	b, now := newFixtureBossBattle(t)
	b.Areas[30] = FiendWarAreaState{}
	b.Symbols[200] = 1
	b.GroupAreas[1] = 4
	key := FiendWarTimerKey{30, "move_enemy"}
	timer := FiendWarTimer{now, now.Add(time.Minute)}
	b.Timers[key] = timer
	b.DungeonStates[4978] = "old"
	b.Retreats[1] = 4978
	original := b.Clone()
	next, reservation, err := b.ReserveEntry(1, 4978, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := next.Timers[key]; ok {
		t.Fatal("entry did not remove timer")
	}
	other := next.Areas[31]
	other.Deadline = now.Add(time.Hour)
	next.Areas[31] = other
	next.Symbols[203] = 42
	restored, err := next.CancelEntry(reservation)
	if err != nil {
		t.Fatal(err)
	}
	original.Areas[31] = other
	original.Symbols[203] = 42
	if !reflect.DeepEqual(restored, original) {
		t.Fatal("rollback lost preimage or another side's progress")
	}
}

func TestFiendWarReservationConflictIsAtomic(t *testing.T) {
	b, now := newFixtureBossBattle(t)
	b.Areas[30] = FiendWarAreaState{}
	b.Symbols[200] = 1
	key := FiendWarTimerKey{30, "move_enemy"}
	b.Timers[key] = FiendWarTimer{now, now.Add(time.Minute)}
	next, reservation, err := b.ReserveEntry(1, 4978, now)
	if err != nil {
		t.Fatal(err)
	}
	next.Timers[key] = FiendWarTimer{now, now.Add(time.Hour)}
	original := next.Clone()
	if restored, err := next.CancelEntry(reservation); err == nil || restored != nil {
		t.Fatal("replaced timer accepted")
	}
	if !reflect.DeepEqual(next.Clone(), original) {
		t.Fatal("conflicting cancellation partially mutated state")
	}
}

func TestFiendWarBossAbandonDrainsPendingAndAllowsImmediateReentry(t *testing.T) {
	b, now := newFixtureBossBattle(t)
	b.Areas[30] = FiendWarAreaState{}
	b.Areas[31] = FiendWarAreaState{}
	b.GroupAreas[1] = 30
	b.GroupAreas[2] = 31
	b.Symbols[200] = 1
	b.Symbols[201] = 1
	// 两侧同时进图：4978 (area 30) 与 4953 (area 31)
	if err := b.Enter(1, 4978, now); err != nil {
		t.Fatalf("enter 4978: %v", err)
	}
	if err := b.Enter(2, 4953, now); err != nil {
		t.Fatalf("enter 4953: %v", err)
	}
	// 模拟一侧撤退，触发双侧 BOSS 连带 Abandon
	if err := b.Abandon(4978, now.Add(5*time.Second)); err != nil {
		t.Fatalf("abandon 4978: %v", err)
	}
	if len(b.pending) != 0 {
		t.Fatalf("boss abandon left %d undrained pending events: %+v", len(b.pending), b.pending)
	}
	// 立即重新 ReserveEntry 两侧 BOSS，不得触发 "fiendwar reservation boundary unavailable"
	b.Symbols[200] = 1
	b.Symbols[201] = 1
	next, _, err := b.ReserveEntry(1, 4978, now.Add(6*time.Second))
	if err != nil {
		t.Fatalf("immediate ReserveEntry 4978 after boss abandon failed: %v", err)
	}
	if _, _, err := next.ReserveEntry(2, 4953, now.Add(6*time.Second)); err != nil {
		t.Fatalf("immediate ReserveEntry 4953 after boss abandon failed: %v", err)
	}
}
