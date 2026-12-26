package dnfbridge

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"

	job "longheng.io/server/internal/modules/dnf/expertjob"
)

// Measure the real planner against the NPC rows, not the planner's internal
// probabilities. The system rounds both counts stochastically.
func testGroupDisjointerMonteCarlo(t *testing.T, jobs *job.Catalog, town currentDisjointPVFConfig) {
	const samples = 100_000
	for _, tc := range []struct {
		name       string
		item, core int64
		target     float64
	}{
		{"white", 101000723, 0, 0}, {"blue", 101000722, 3033, 1.24},
		{"purple", 101000721, 3166, 1.21}, {"artifact", 101000724, 3167, 1.24},
		{"meteor", 101000724, 10099777, 1.24}, {"epic", 101000720, 0, 0},
		{"chronicle", 500072, 3300, 1.205}, {"legendary", 101000719, 3332, 1.24},
		{"aiken", 100050746, 3332, 1.21},
	} {
		eq, err := jobs.Equipment(tc.item)
		if err != nil {
			t.Fatal(err)
		}
		if tc.name == "meteor" {
			eq.State = 2
		}
		if eq.DisjointForbidden || (tc.name == "aiken") != eq.WarriorsDungeon || (tc.name == "chronicle" && eq.Level != 70) || tc.name != "chronicle" && eq.Level != 90 {
			t.Fatalf("sample %s: %+v", tc.name, eq)
		}
		sysClear := math.Max(1, math.Floor(float64(eq.SellGold)*town.CubeMultipliers[eq.Rarity]/town.CubeBase))
		var sysCore, sysSD, big float64
		if tc.core != 0 {
			row := town.AdditionalConsts[eq.Rarity]
			normal := float64(eq.Level) / row.NormalDivisor
			big = float64(eq.Level) / row.GreatDivisor
			p := row.GreatChance / 100
			if eq.WarriorsDungeon {
				p = 0
			}
			sysCore = (1-p)*normal + p*big
			rounding := func(x float64) float64 { f := x - math.Floor(x); return f * (1 - f) }
			sysSD = math.Sqrt(p*(1-p)*(big-normal)*(big-normal) + (1-p)*rounding(normal) + p*rounding(big))
			if eq.Rarity == 2 && (normal != 1.8 || big != 1.8) {
				t.Fatalf("purple row drift: %+v", row)
			}
		}
		// Previous EXJ used 9% + four percentage points at Lv.11.
		var oldGold float64
		switch eq.Rarity {
		case 2:
			oldGold = .13 * math.Floor(float64(eq.Grade)/3.10)
		case 3, 6:
			p := .13
			if eq.WarriorsDungeon {
				p = 0
			}
			oldGold = (1-p)*.50*math.Floor(float64(eq.Grade)/14.72) + p*.40*math.Floor(float64(eq.Grade)/.77)
		}
		for _, grade := range []int{4, 11} {
			t.Run(fmt.Sprintf("MC/%s/Lv%d", tc.name, grade), func(t *testing.T) {
				rng := rand.New(rand.NewPCG(3618, uint64(grade)))
				var clear, core, coreSq, gold float64
				var jackpots, clearJackpots int
				threshold := big * 2
				if eq.Rarity == 2 {
					threshold = 6 * sysCore * float64(88+3*grade) / 100
				}
				for range samples {
					p, err := jobs.PlanDisjointer(0, grade, eq, false, rng.IntN)
					if err != nil {
						t.Fatal(err)
					}
					var c, m, g float64
					for _, entry := range p.Materials {
						switch {
						case entry.ItemID == 3037:
							c += float64(entry.Count)
						case entry.ItemID == 3262:
							g += float64(entry.Count)
						case entry.ItemID == tc.core || eq.Rarity == 1 && entry.ItemID >= 3033 && entry.ItemID <= 3036:
							m += float64(entry.Count)
						default:
							t.Fatalf("unexpected reward: %+v", p)
						}
					}
					if c == 0 || tc.core != 0 && m == 0 {
						t.Fatalf("missing core or clear: %+v", p)
					}
					if c > sysClear*2.5 {
						clearJackpots++
					}
					if m > threshold {
						jackpots++
						if eq.Rarity == 2 && g < 3*float64(eq.Grade)/3.10*float64(34+6*grade)/100-1 {
							t.Fatal("purple jackpot did not grant triple gold")
						}
					}
					if eq.WarriorsDungeon && (c != math.Floor(sysClear*float64(88+3*grade)/100) || m > math.Ceil(sysCore*1.21*1.15)) {
						t.Fatal("aiken critical")
					}
					clear += c
					core += m
					coreSq += m * m
					gold += g
				}
				clear /= samples
				core /= samples
				gold /= samples
				sd := math.Sqrt(coreSq/samples - core*core)
				ratio := 0.0
				if tc.core != 0 {
					ratio = core / sysCore
				}
				t.Logf("MC %s Lv%d clear %.4f/%.0f %.3f%% core %.5f/%.5f %.3f%% sd %.4f/%.4f jackpots %d clearJackpots %d gold %.5f old11 %.5f", tc.name, grade, clear, sysClear, 100*clear/sysClear, core, sysCore, 100*ratio, sd, sysSD, jackpots, clearJackpots, gold, oldGold)
				wantClear, wantCore := 1.0, 1.0
				if grade == 11 {
					wantClear, wantCore = 1.21, tc.target
				}
				if math.Abs(clear/sysClear-wantClear) > .015 || tc.core != 0 && math.Abs(ratio-wantCore) > .025 {
					t.Error("mean outside target")
				}
				if !eq.WarriorsDungeon && (clearJackpots == 0 || tc.core != 0 && (jackpots == 0 || sd <= 1.05*sysSD)) {
					t.Error("missing jackpot or insufficient variance")
				}
				if oldGold == 0 && gold != 0 {
					t.Error("unexpected gold")
				}
				if grade == 11 && oldGold > 0 {
					if eq.WarriorsDungeon {
						if oldGold != 3 || math.Abs(gold-oldGold) > .05 {
							t.Error("Aiken gold should be unchanged")
						}
					} else if gold >= oldGold {
						t.Error("gold did not decrease")
					}
				}
			})
		}
	}
}
