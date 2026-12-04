package adventuregroup

import (
	"math"
	"testing"
)

func TestCapsuleClaimOneCapsuleOrAllCompletePartialSteps(t *testing.T) {
	config := RuntimeConfig{Capsule: CapsuleConfig{MinimumExperience: 11_691_495, MaximumExperience: 116_914_950, MaximumCount: 10, GrantedExperience: 1_000_000}}
	for _, tc := range []struct {
		name             string
		stock, remaining uint64
		award            uint32
	}{
		{"empty", 0, 0, 0},
		{"below_step", 11_691_494, 11_691_494, 0},
		{"one_step", 11_691_495, 0, 1_000_000},
		{"three_steps_and_remainder", 35_074_492, 7, 3_000_000},
		{"almost_full", 116_914_949, 11_691_494, 9_000_000},
		{"one_full", 116_914_950, 0, 10_000_000},
		{"full_plus_partial", 151_989_442, 35_074_492, 10_000_000},
		{"ten_full", 1_169_149_500, 1_052_234_550, 10_000_000},
		{"reported_stuck_balance", 1_157_458_005, 1_040_543_055, 10_000_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := RuntimeState{GrowthExperience: tc.stock}
			if preview := CapsuleClaimExperience(config.Capsule, tc.stock); preview != tc.award {
				t.Fatalf("preview=%d want=%d", preview, tc.award)
			}
			if ok := state.ConsumeCapsule(config); ok != (tc.award > 0) || state.GrowthExperience != tc.remaining {
				t.Fatalf("consume=%v stock=%d want=%d", ok, state.GrowthExperience, tc.remaining)
			}
		})
	}
	state := RuntimeState{GrowthExperience: 1_169_149_500}
	for i := 1; i <= 10; i++ {
		if CapsuleClaimExperience(config.Capsule, state.GrowthExperience) != 10_000_000 || !state.ConsumeCapsule(config) ||
			state.GrowthExperience != uint64(10-i)*116_914_950 {
			t.Fatalf("claim %d stock=%d", i, state.GrowthExperience)
		}
	}
	if state.ConsumeCapsule(config) || CapsuleClaimExperience(config.Capsule, state.GrowthExperience) != 0 {
		t.Fatal("empty stock can still be claimed")
	}
}

func TestCapsuleClaimInvalidOrUnrepresentableRewardDoesNotConsume(t *testing.T) {
	for _, capsule := range []CapsuleConfig{
		{},
		{MinimumExperience: 20, MaximumExperience: 10, GrantedExperience: 1},
		{MinimumExperience: 1, MaximumExperience: 10, GrantedExperience: 0},
		{MinimumExperience: 1, MaximumExperience: math.MaxUint64, GrantedExperience: math.MaxUint32},
	} {
		state := RuntimeState{GrowthExperience: math.MaxUint64}
		if CapsuleClaimExperience(capsule, state.GrowthExperience) != 0 || state.ConsumeCapsule(RuntimeConfig{Capsule: capsule}) || state.GrowthExperience != math.MaxUint64 {
			t.Fatalf("invalid reward consumed stock: %+v %+v", capsule, state)
		}
	}
}
