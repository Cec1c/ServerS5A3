package fiendwar

import (
	"testing"
	"time"
)

func sameProjectionBattleFixture() *FiendWarBattle {
	now := time.Unix(1800000000, 0)
	return &FiendWarBattle{
		Config:            &FiendWarBattleConfig{},
		Symbols:           map[uint32]int{81: 1, 92: 5},
		Areas:             map[int]FiendWarAreaState{1: {Enemy: FiendWarUnit{ID: 11, Type: 2}, Group: 1, Warning: true, Deadline: now.Add(time.Minute)}},
		Timers:            map[FiendWarTimerKey]FiendWarTimer{{Area: 1, Kind: "move_enemy"}: {StartedAt: now, Deadline: now.Add(30 * time.Second)}},
		DungeonStates:     map[int]string{1: "open"},
		GroupAreas:        map[byte]int{1: 1},
		MemberAreas:       map[uint16]int{19: 1},
		RecoveryUntil:     map[uint16]time.Time{20: now.Add(time.Minute)},
		ImprisonCounts:    map[uint16]int{21: 2},
		MerchantArea:      3,
		MerchantKind:      1,
		MerchantDuration:  time.Minute,
		MerchantExpiresAt: now.Add(time.Minute),
		NextUnitID:        42,
		BossWindowDone:    [2]bool{true, false},
		Retreats:          map[byte]int{2: 1},
		FixtureMazes:      map[int]int{1: 2},
	}
}

func TestFiendWarBattleSameProjectionCoversClientAndLifecycleState(t *testing.T) {
	base := sameProjectionBattleFixture()
	clone := base.Clone()
	clone.pending = []FiendWarEvent{{Kind: "transient"}}
	if !base.SameProjection(clone) {
		t.Fatal("clone differed before mutation")
	}
	for name, mutate := range map[string]func(*FiendWarBattle){
		"symbol": func(b *FiendWarBattle) { b.Symbols[81] = 2 },
		"area_deadline": func(b *FiendWarBattle) {
			a := b.Areas[1]
			a.Deadline = a.Deadline.Add(time.Second)
			b.Areas[1] = a
		},
		"timer_deadline": func(b *FiendWarBattle) {
			key := FiendWarTimerKey{Area: 1, Kind: "move_enemy"}
			timer := b.Timers[key]
			timer.Deadline = timer.Deadline.Add(time.Second)
			b.Timers[key] = timer
		},
		"dungeon_state": func(b *FiendWarBattle) { b.DungeonStates[1] = "closed" },
		"group_area":    func(b *FiendWarBattle) { b.GroupAreas[1] = 2 },
		"member_area":   func(b *FiendWarBattle) { b.MemberAreas[19] = 2 },
		"recovery":      func(b *FiendWarBattle) { b.RecoveryUntil[20] = b.RecoveryUntil[20].Add(time.Second) },
		"imprison":      func(b *FiendWarBattle) { b.ImprisonCounts[21]++ },
		"merchant":      func(b *FiendWarBattle) { b.MerchantArea = 0 },
		"merchant_expiry": func(b *FiendWarBattle) {
			b.MerchantExpiresAt = b.MerchantExpiresAt.Add(time.Second)
		},
		"next_unit":    func(b *FiendWarBattle) { b.NextUnitID++ },
		"boss_window":  func(b *FiendWarBattle) { b.BossWindowDone[0] = false },
		"retreat":      func(b *FiendWarBattle) { b.Retreats[2] = 2 },
		"fixture_maze": func(b *FiendWarBattle) { b.FixtureMazes[1] = 0 },
		"complete":     func(b *FiendWarBattle) { b.Complete = true },
		"failure":      func(b *FiendWarBattle) { b.Failed = true },
	} {
		t.Run(name, func(t *testing.T) {
			changed := base.Clone()
			mutate(changed)
			if base.SameProjection(changed) {
				t.Fatal("client-visible mutation was treated as equivalent")
			}
		})
	}
}

func BenchmarkFiendWarBattleSameProjection(b *testing.B) {
	base := sameProjectionBattleFixture()
	peer := base.Clone()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if !base.SameProjection(peer) {
			b.Fatal("equivalent battle reported a change")
		}
	}
}
