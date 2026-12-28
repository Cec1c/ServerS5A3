package expertjob

import (
	"errors"
	"math"
	"math/rand/v2"
	"testing"
)

func groupTierTestCatalog(t *testing.T) *Catalog {
	t.Helper()
	c := &DisjointerConfig{
		BaseConst: 150, Results: map[disjointerResultKey]DisjointerResultRule{},
		AdditionalResults: map[int][]DisjointerSelectionRule{
			1: {{0, 99, 3033, 1, 7.8}, {0, 99, 3034, 3, 7.8}},
			2: {{0, 99, 3166, 10000, 30}},
			3: {{0, 99, 3167, 5000, 5.70}, {0, 99, 3262, 5000, 14.72}},
			5: {{67, 99, 3300, 10000, 14}},
			6: {{0, 99, 3245, 3000, 100}, {0, 99, 3242, 7000, 100}},
			7: {{0, 99, 3332, 5000, 5.70}, {0, 99, 3262, 5000, 14.72}},
			8: {{60, 68, 3336, 5000, 5.70}, {85, 99, 10099777, 5000, 5.70}, {0, 99, 3262, 5000, 14.72}},
		},
		BigWinResults: map[int][]DisjointerSelectionRule{
			2: {{0, 99, 3262, 10000, 3.10}},
			3: {{0, 99, 3167, 6000, .19}, {0, 99, 3262, 4000, .77}},
			6: {{0, 99, 3332, 6000, .19}, {0, 99, 3262, 4000, .77}},
			7: {{0, 99, 10099777, 6000, .19}, {0, 99, 3262, 4000, .77}},
		},
		SelfServiceChance: 80, SelfServiceItemID: 2610045, SelfServiceItemCount: 1,
		EnduranceReduceMin: 2, EnduranceReduceMax: 2, ExperienceGainMin: 1, ExperienceGainMax: 1,
	}
	for grade := 0; grade < 11; grade++ {
		for r, table := range []int{0, 1, 2, 3, 0, 5, 7} {
			big := table
			if r == 6 {
				big = 6
			}
			c.Results[disjointerResultKey{grade, r, 0}] = DisjointerResultRule{3037, .2, table, big, 9}
		}
		c.Results[disjointerResultKey{grade, 3, 2}] = DisjointerResultRule{3037, .2, 8, 7, 9}
		if grade >= 3 {
			c.Results[disjointerResultKey{grade, 2, 1}] = DisjointerResultRule{3037, .2, 6, 2, 0}
		}
	}
	if err := c.loadSystemDisjoint(disjointerQuantityTestSource{"etc/disjoint.etc": "[cube creation const] 150 1 1 1 1 1 1 1\n" +
		"[additional result] 0 4 3033 3034 3035 3036 1 3166 1 3167 0 1 3300 1 3332\n" +
		"[additional result const] 0 0.30 8.70 8 5 50 50 8 10 0.19 5.65 8 20 0 1.30 5.50 6 15 0.19 5.65 8 20\n"}); err != nil {
		t.Fatal(err)
	}
	return &Catalog{disjointer: c}
}

func TestGroupDisjointerTierDistributions(t *testing.T) {
	for g := 1; g <= 11; g++ {
		for _, tc := range []struct {
			r             int
			normal, great float64
		}{{1, 8.7, .3}, {2, 50, 50}, {3, 5.65, .19}, {5, 5.50, 1.30}, {6, 5.65, .19}} {
			tier := disjointerTierFor(g, tc.r)
			pct, target, super := 88+3*g, 680+30*g, 35+5*g
			if tc.r == 5 {
				target = target * 6 / 8
				super = 26 + 4*g
			}
			if tier != (disjointerTier{pct, target, super, 34 + 6*g}) {
				t.Fatalf("grade %d rarity %d: %+v", g, tc.r, tier)
			}
			d := tier.coreDistribution(90, tc.normal, tc.great, false)
			mean := d.normal*(1-d.pBig-d.pSuper) + d.big*d.pBig + d.super*d.pSuper
			n := 90 / tc.normal * float64(pct) / 100
			want := n + (90/tc.great-n)*float64(target)/10000
			if tc.r == 2 {
				want = n
				if math.Abs(d.pBig+3*d.pSuper-float64(target)/10000) > 1e-12 || d.big != 3*n || d.super != 9*n {
					t.Fatal(d)
				}
			}
			if math.Abs(mean-want) > 1e-10 || d.pSuper != float64(super)/10000 {
				t.Fatalf("g=%d r=%d mean=%g want=%g dist=%+v", g, tc.r, mean, want, d)
			}
			for _, aiken := range []bool{true, false} {
				low := tier.coreDistribution(1, tc.normal, tc.great, aiken)
				if math.IsNaN(low.pBig+low.pSuper+low.normal) || low.pBig < 0 || low.pSuper < 0 || low.pBig+low.pSuper > 1 {
					t.Fatal(low)
				}
				win, v := low.roll(func(n int) int {
					if n == 7 {
						t.Fatal("jitter below floor")
					}
					return n - 1
				})
				q, err := disjointerQuantity(v, nil)
				if err != nil || q < 1 || win != normalWin || (aiken && (low.pSuper != 0 || low.pBig != 0)) {
					t.Fatal(low)
				}
			}
		}
	}
	low := disjointerTierFor(4, 5).coreDistribution(1, 5.5, 1.3, false)
	if low.pSuper != 0 || low.pBig != .06 {
		t.Fatal(low)
	}
}

func TestGroupDisjointerAllGradesKeepCoreAndParts(t *testing.T) {
	catalog := groupTierTestCatalog(t)
	for g := 1; g <= 11; g++ {
		for _, tc := range []struct {
			r, state, grade int
			aiken           bool
			core            int64
		}{
			{2, 0, 92, false, 3166}, {3, 0, 94, false, 3167}, {3, 2, 94, false, 10099777}, {3, 2, 68, false, 3336},
			{5, 0, 72, false, 3300}, {6, 0, 95, false, 3332}, {6, 0, 95, true, 3332},
		} {
			eq := EquipmentMetadata{Rarity: tc.r, State: tc.state, Level: 90, Grade: tc.grade, SellGold: 15000, WarriorsDungeon: tc.aiken}
			for _, roll := range []int{0, 1000000, 99999999} {
				random := func(n int) int {
					if n == 100000000 {
						return roll
					}
					return 0
				}
				plan, err := catalog.PlanDisjointer(500, g, eq, true, random)
				get := func(id int64) int64 { return disjointerQuantityMaterialCount(plan.Materials, id) }
				if err != nil || get(tc.core) == 0 || get(2610045) != 1 || plan.EnduranceReduction != 2 || plan.ExperienceGain != 1 || plan.FinalExperience != 501 {
					t.Fatalf("g=%d eq=%+v plan=%+v err=%v", g, eq, plan, err)
				}
				wantGold := tc.r == 3 || tc.r == 6 || (tc.r == 2 && roll != 99999999)
				if (get(3262) > 0) != wantGold {
					t.Fatalf("wrong gold g=%d eq=%+v plan=%+v", g, eq, plan)
				}
				if tc.aiken && (get(3037) != int64(88+3*g) || get(3332) > 23 || get(3262) != 6) {
					t.Fatal(plan)
				}
			}
		}
	}
}

func TestGroupDisjointerAmplification(t *testing.T) {
	c := groupTierTestCatalog(t)
	for grade := 1; grade <= 11; grade++ {
		for _, tc := range []struct {
			r, state int
			core     int64
		}{{2, 0, 0}, {2, 1, 0}, {3, 0, 3167}, {3, 2, 10099777}, {4, 0, 0}, {5, 0, 3300}, {6, 0, 3332}} {
			for _, amp := range []struct {
				state       AmplifyState
				level, roll int
				id, count   int64
			}{
				{AmplifyUnidentified, 0, 29, 3245, 1}, {AmplifyUnidentified, 0, 30, 3242, 1},
				{AmplifyPurified, 0, 0, 3242, 1}, {AmplifyPurified, 10, 0, 3242, 11}, {AmplifyPurified, 31, 0, 3242, 15},
			} {
				eq := EquipmentMetadata{Rarity: tc.r, State: tc.state, AmplifyState: amp.state, AmplifyLevel: amp.level, Level: 90, Grade: 95, SellGold: 15000}
				p, err := c.PlanDisjointer(0, grade, eq, false, func(n int) int {
					if grade < 4 {
						t.Fatal("rolled before gate")
					}
					if n == 100 {
						return amp.roll
					}
					return 0
				})
				if grade < 4 {
					if !errors.Is(err, ErrMachineGradeTooLow) || len(p.Materials) != 0 {
						t.Fatalf("grade=%d plan=%v err=%v", grade, p, err)
					}
					continue
				}
				get := func(id int64) int64 { return disjointerQuantityMaterialCount(p.Materials, id) }
				if err != nil || get(3037) == 0 || get(amp.id) != amp.count || get(3245)+get(3242) != amp.count || tc.core != 0 && get(tc.core) == 0 || tc.r == 2 && (get(3166) != 0 || get(3262) != 0) || (tc.r == 3 || tc.r == 6) && get(3262) == 0 {
					t.Fatalf("g=%d eq=%+v plan=%v err=%v", grade, eq, p, err)
				}
			}
		}
	}
	if _, err := c.PlanDisjointer(0, 3, EquipmentMetadata{State: 1, Rarity: 2}, false, nil); !errors.Is(err, ErrMachineGradeTooLow) {
		t.Fatal(err)
	}
}

func TestGroupDisjointerClearBoundariesAndOverflow(t *testing.T) {
	c := groupTierTestCatalog(t)
	eq := EquipmentMetadata{Rarity: 0, Level: 90, SellGold: 15000}
	for roll, want := range map[int]int64{0: 300, 29: 300, 30: 180, 199: 180, 200: 98, 9999: 98} {
		p, err := c.PlanDisjointer(0, 4, eq, false, func(n int) int { return roll })
		if err != nil || p.Materials[0].Count != want {
			t.Fatalf("roll=%d p=%v err=%v", roll, p, err)
		}
	}
	eq.SellGold = 150 * 2_000_000_000
	p, err := c.PlanDisjointer(0, 4, eq, true, nil)
	if !errors.Is(err, ErrExtractionInvalid) || len(p.Materials) != 0 {
		t.Fatalf("overflow: %v %v", p, err)
	}
	if _, err = c.PlanDisjointer(0, 4, eq, true, func(n int) int { return n - 1 }); err != nil {
		t.Fatal(err)
	}
	if err = c.disjointer.loadSystemDisjoint(disjointerQuantityTestSource{"etc/disjoint.etc": "[cube creation const] 150 1"}); err == nil {
		t.Fatal("malformed system data silently ignored")
	}
}

// Always run the convergence checks, including on CI without a private PVF.
// The bridge test also exercises the matching equipment from the real archive.
func TestGroupDisjointerMonteCarlo(t *testing.T) {
	c := groupTierTestCatalog(t)
	for _, test := range []struct {
		r, level, grade, state                int
		aiken                                 bool
		normalDiv, greatDiv, critical, target float64
	}{
		{1, 90, 90, 0, false, 8.70, .30, .08, 1.24},
		{2, 90, 92, 0, false, 50, 50, .08, 1.21},
		{3, 90, 94, 0, false, 5.65, .19, .08, 1.24},
		{3, 90, 94, 2, false, 5.65, .19, .08, 1.24},
		{5, 70, 72, 0, false, 5.50, 1.30, .06, 1.205},
		{6, 90, 95, 0, false, 5.65, .19, .08, 1.24},
		{6, 90, 95, 0, true, 5.65, .19, 0, 1.21},
	} {
		eq := EquipmentMetadata{Rarity: test.r, Level: test.level, Grade: test.grade, State: test.state, SellGold: 15000, WarriorsDungeon: test.aiken}
		baseline := float64(test.level) * ((1-test.critical)/test.normalDiv + test.critical/test.greatDiv)
		for _, g := range []int{4, 11} {
			const samples = 100_000
			rng := rand.New(rand.NewPCG(3618, uint64(g)))
			var clear, core int64
			for range samples {
				p, err := c.PlanDisjointer(0, g, eq, false, rng.IntN)
				if err != nil {
					t.Fatal(err)
				}
				clear += p.Materials[0].Count
				if len(p.Materials) < 2 || p.Materials[1].ItemID == 3262 {
					t.Fatalf("core displaced: %v", p)
				}
				core += p.Materials[1].Count
			}
			want := test.target
			if g == 4 {
				want = 1
			}
			ratio := float64(core) / samples / baseline
			if math.Abs(ratio-want) > .025 || math.Abs(float64(clear)/samples-float64(88+3*g)) > 1.5 {
				t.Errorf("grade=%d equipment=%+v clear=%f core/sys=%.5f want=%.5f", g, eq, float64(clear)/samples, ratio, want)
			}
		}
	}
}
