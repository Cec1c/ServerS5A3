package expertjob

import (
	"math"
	"slices"
)

const goldCubeID = 3262

type disjointerTier struct {
	normalPct, targetBps, superBps, goldPct int
}

func disjointerTierFor(grade, rarity int) disjointerTier {
	step := grade - 1
	t := disjointerTier{91 + 3*step, 710 + 30*step, 40 + 5*step, 40 + 6*step}
	if rarity == 5 {
		t.targetBps = t.targetBps * 6 / 8
		t.superBps = 30 + 4*step
	}
	return t
}

// Round the fractional part before merging a batch. Guard the wire width
// before converting to an integer, including after a jackpot multiplier.
func disjointerQuantity(value float64, random RandomFunc) (int64, error) {
	if math.IsNaN(value) || value < 0 || value > math.MaxUint32 {
		return 0, ErrExtractionInvalid
	}
	whole, frac := math.Modf(value)
	if frac > 0 && float64(random.Intn(1<<30)) < frac*(1<<30) {
		whole++
	}
	return max(1, int64(whole)), nil
}

func (c *DisjointerConfig) clearQuantity(eq EquipmentMetadata, rule DisjointerResultRule, t disjointerTier, random RandomFunc) (int64, error) {
	multiplier := rule.Multiplier
	if c.systemMultipliers != nil {
		if eq.Rarity < 0 || eq.Rarity >= len(c.systemMultipliers) {
			return 0, ErrExtractionInvalid
		}
		multiplier = c.systemMultipliers[eq.Rarity]
	}
	system := math.Max(1, math.Floor(float64(max(1, eq.SellGold))*multiplier/c.BaseConst))
	if system > math.MaxUint32 {
		return 0, ErrExtractionInvalid
	}
	if rule.ItemID != 3037 {
		return disjointerQuantity(system, random)
	}
	base := system * float64(t.normalPct) / 100
	if eq.WarriorsDungeon {
		return disjointerQuantity(math.Floor(base), random)
	}
	switch r := random.Intn(10000); {
	case r < 30:
		base *= 3
	case r < 200:
		base *= 1.8
	default:
		base *= .98
	}
	return disjointerQuantity(base, random)
}

type disjointerDistribution struct {
	normal, big, super float64
	pBig, pSuper       float64
}

func (t disjointerTier) coreDistribution(level int, normalDiv, greatDiv float64, aiken bool) disjointerDistribution {
	n := math.Max(1, float64(level)/normalDiv*float64(t.normalPct)/100)
	d := disjointerDistribution{normal: n}
	if aiken || greatDiv <= 0 {
		return d
	}
	target := float64(t.targetBps) / 10000
	d.pSuper = float64(t.superBps) / 10000
	if greatDiv >= normalDiv {
		// Purple has 50/50 in the system table. Fund 3x and 9x awards
		// out of ordinary drops while keeping the gold trigger expectation.
		d.pBig = float64(t.targetBps-3*t.superBps) / 10000
		d.big, d.super = 3*n, 9*n
		d.normal = n * (1 - 3*d.pBig - 9*d.pSuper) / (1 - d.pBig - d.pSuper)
		return d
	}
	d.big = math.Max(1, float64(level)/greatDiv)
	d.super = 3 * d.big
	if d.big <= n {
		d.pBig, d.pSuper = target, 0
		return d
	}
	// Each jackpot replaces ratio big wins at equal expected output.
	ratio := (d.super - n) / (d.big - n)
	d.pSuper = math.Min(d.pSuper, target/ratio)
	d.pBig = math.Max(0, target-ratio*d.pSuper)
	return d
}

type disjointerWin byte

const (
	normalWin disjointerWin = iota
	bigWin
	superJackpot
)

func (d disjointerDistribution) roll(random RandomFunc) (disjointerWin, float64) {
	if d.pBig+d.pSuper > 0 {
		const scale = 100_000_000
		roll := random.Intn(scale)
		if roll < int(math.Round(d.pSuper*scale)) {
			return superJackpot, d.super
		}
		if roll < int(math.Round((d.pSuper+d.pBig)*scale)) {
			return bigWin, d.big
		}
	}
	value := d.normal
	if value*.85 >= 1 {
		value *= float64(85+5*random.Intn(7)) / 100
	}
	return normalWin, value
}

// EXJ provides the grade-specific material weights (notably table 8).
// Removing gold before drawing leaves every eligible core pool at 100%.
func selectDisjointerCore(rows []DisjointerSelectionRule, grade int, random RandomFunc) (DisjointerSelectionRule, bool) {
	total := 0
	for _, row := range rows {
		if row.ItemID != goldCubeID && grade >= row.MinimumGrade && grade <= row.MaximumGrade {
			total += row.Weight
		}
	}
	if total <= 0 {
		return DisjointerSelectionRule{}, false
	}
	roll := random.Intn(total)
	for _, row := range rows {
		if row.ItemID == goldCubeID || grade < row.MinimumGrade || grade > row.MaximumGrade {
			continue
		}
		if roll < row.Weight {
			return row, true
		}
		roll -= row.Weight
	}
	return DisjointerSelectionRule{}, false
}

func disjointerDivisor(rows []DisjointerSelectionRule, grade int, itemID int64) float64 {
	for _, row := range rows {
		if row.ItemID == itemID && grade >= row.MinimumGrade && grade <= row.MaximumGrade {
			return row.CountDivisor
		}
	}
	return 0
}

func (c *DisjointerConfig) addCoreAndGold(plan *DisjointerPlan, eq EquipmentMetadata, rule DisjointerResultRule, t disjointerTier, random RandomFunc) error {
	grade := eq.Grade
	if grade <= 0 {
		grade = eq.Level
	}
	ordinary, critical := c.AdditionalResults[rule.AdditionalTable], c.BigWinResults[rule.BigWinTable]
	selected, ok := selectDisjointerCore(ordinary, grade, random)
	normalDiv := selected.CountDivisor
	greatDiv := disjointerDivisor(critical, grade, selected.ItemID)
	if c.systemConsts != nil {
		ids := c.systemItems[eq.Rarity]
		if len(ids) == 0 {
			return nil
		}
		// Preserve the artifact meteor for the equipment's EXJ grade range.
		// Ordinary cores follow the system IDs, including chronicle 3300.
		if rule.AdditionalTable != 8 && (!ok || !slices.Contains(ids, uint32(selected.ItemID))) {
			selected.ItemID = int64(ids[random.Intn(len(ids))])
			ok = true
		}
		constants := c.systemConsts[eq.Rarity]
		normalDiv, greatDiv = constants.NormalDivisor, constants.GreatDivisor
	} else if rule.BigWinChancePercent <= 0 {
		greatDiv = 0
	}
	if !ok {
		if rule.AdditionalTable == 0 {
			return nil
		}
		return ErrExtractionInvalid
	}
	if normalDiv <= 0 || selected.ItemID == goldCubeID {
		return ErrExtractionInvalid
	}
	dist := t.coreDistribution(eq.Level, normalDiv, greatDiv, eq.WarriorsDungeon)
	win, quantity := dist.roll(random)
	count, err := disjointerQuantity(quantity, random)
	if err != nil {
		return err
	}
	plan.Materials = mergeEntry(plan.Materials, RecipeEntry{selected.ItemID, count})
	goldDiv := disjointerDivisor(ordinary, grade, goldCubeID)
	if win != normalWin {
		goldDiv = disjointerDivisor(critical, grade, goldCubeID)
	}
	if goldDiv <= 0 {
		return nil
	}
	gold := float64(grade) / goldDiv
	if win == superJackpot {
		gold *= 3
	}
	switch eq.Rarity {
	case 2:
		if win == normalWin {
			return nil
		}
		gold *= float64(t.goldPct) / 100
	case 3, 6:
		chance := 50
		if win != normalWin {
			chance = 40
		}
		if random.Intn(10000) >= chance*t.goldPct {
			return nil
		}
		gold = math.Floor(gold)
	default:
		return nil
	}
	count, err = disjointerQuantity(gold, random)
	if err != nil {
		return err
	}
	plan.Materials = mergeEntry(plan.Materials, RecipeEntry{goldCubeID, count})
	return nil
}
