package fame

import (
	"math"
	"strings"
)

// EnchantStats 描述附魔在当前生效档位下的实际战斗属性（由 PVF 解析）。
type EnchantStats struct {
	Resolved            bool
	AllElementalAttack  int
	MaxSingleElemental  int
	MaxSingleElemCount  int
	EquipAttack         int
	SeparateAttack      int
	SecondaryAttack     int
	PrimaryStat         int
	ExtraPrimaryStats   int
	Critical            float64
	SkillLevelUp        int
	HasElementalInflict bool
	HasUtilityStat      bool
}

type EquipmentPiece struct {
	Slot                          uint16
	ItemID                        uint32
	Rarity, MinimumLevel, Grade   int
	PartSetID                     int64
	IsWeapon, IsTitle             bool
	ReinforceLevel                int
	IsAmplified                   bool
	ForgeLevel                    int
	EnchantCardID                 uint32
	EnchantRarity, EnchantUpgrade int
	EnchantStats                  EnchantStats
	Emblems                       []EmblemInput
}
type EmblemInput struct {
	ItemID     uint32
	Rarity     int
	IsPlatinum bool
}
type AvatarPiece struct {
	Slot          uint16
	ItemID        uint32
	Rarity, Grade int
	IsRareSky     bool
	Emblems       []EmblemInput
}
type PetInput struct {
	Equipped                      bool
	ItemID                        uint32
	Rarity, Level                 int
	EnchantCardID                 uint32
	EnchantRarity, EnchantUpgrade int
	EnchantStats                  EnchantStats
	Artifacts                     []PetArtifactInput
}
type PetArtifactInput struct {
	Kind   string
	ItemID uint32
	Rarity int
}
type MedalInput struct {
	Equipped               bool
	ItemID                 uint32
	Rarity, ReinforceLevel int
	Gems                   []GemInput
}
type GemInput struct {
	ItemID uint32
	Rarity int
}
type CollectBoxInput struct {
	BoxIndex int32
	Beads    []CollectBeadInput
}
type CollectBeadInput struct {
	ItemID uint32
	Rarity int
}
type CharacterInput struct {
	Equipment    []EquipmentPiece
	Avatars      []AvatarPiece
	Sky8Complete bool
	Pet          PetInput
	Medal        MedalInput
	CollectBoxes []CollectBoxInput
}
type Breakdown struct {
	Equipment, Craft, Enchant, Emblem, Avatar, Pet, Medal, CollectBox int
	Core, Other, Total, RankIndex                                     int
	RankName                                                          string
}

func (b Breakdown) Categories() (out [8]uint16) {
	for i, v := range [...]int{b.Equipment, b.Craft, b.Enchant, b.Emblem, b.Avatar, b.Pet, b.Medal, b.CollectBox} {
		out[i] = uint16(min(65535, max(0, v)))
	}
	return
}

// Scores are nonnegative. Saturate arithmetic for unusually large custom rules.
func sum(values ...int) int {
	total := 0
	for _, v := range values {
		if v > math.MaxInt-total {
			return math.MaxInt
		}
		total += v
	}
	return total
}
func product(a, b int) int {
	if a != 0 && b > math.MaxInt/a {
		return math.MaxInt
	}
	return a * b
}
func rounded(v float64) int {
	if v >= float64(math.MaxInt) {
		return math.MaxInt
	}
	return int(math.Round(v))
}
func growth(level int, table []int, step int) int {
	level = max(0, level)
	last := len(table) - 1
	if level <= last {
		return table[level]
	}
	return sum(table[last], product(level-last, step))
}
func (r EnchantRules) score(id uint32, stats EnchantStats) int {
	if id == 0 {
		return 0
	}
	if !stats.Resolved {
		return min(r.FallbackScore, r.NonElementalCap)
	}
	allElem := max(0, stats.AllElementalAttack)
	singleElem := max(0, stats.MaxSingleElemental)
	elem := max(allElem, singleElem)
	if elem > 0 {
		score := sum(r.ElementalBase, product(elem, r.ElementalPerPoint))
		if allElem >= singleElem && allElem > 0 {
			score = sum(score, r.AllElementalBonus)
		} else if stats.MaxSingleElemCount >= 2 {
			score = sum(score, r.DualElementalBonus)
		}
		return score
	}
	atkPrimary := max(max(0, stats.EquipAttack), max(0, stats.SeparateAttack))
	atkSecondary := max(0, stats.SecondaryAttack)
	atkScore := 0
	if atkPrimary > 0 {
		atkScore = rounded(float64(atkPrimary)*r.EquipAttackWeight + float64(atkSecondary)*r.EquipAttackWeight*0.2)
	}
	statScore := 0
	if stats.PrimaryStat > 0 {
		statScore = rounded(float64(stats.PrimaryStat)*r.PrimaryStatWeight + float64(max(0, stats.ExtraPrimaryStats))*r.PrimaryStatWeight*0.15)
	}
	critScore := 0
	if stats.Critical > 0 {
		critScore = rounded(stats.Critical * r.CriticalWeight)
	}
	skillScore := 0
	if stats.SkillLevelUp > 0 {
		skillScore = sum(r.SkillLevelBase, product(stats.SkillLevelUp, r.SkillLevelPerLevel))
	}
	inflictScore := 0
	if stats.HasElementalInflict {
		inflictScore = r.ElementalInflictScore
	}
	utilScore := 0
	if stats.HasUtilityStat {
		utilScore = r.UtilityBase
	}
	first, second := 0, 0
	for _, s := range [...]int{atkScore, statScore, critScore, skillScore, inflictScore, utilScore} {
		if s >= first {
			second = first
			first = s
		} else if s > second {
			second = s
		}
	}
	if first == 0 {
		return min(r.FallbackScore, r.NonElementalCap)
	}
	combined := sum(first, rounded(float64(second)*0.2))
	if combined < r.NonElementalMin {
		combined = r.NonElementalMin
	}
	if combined > r.NonElementalCap {
		combined = r.NonElementalCap
	}
	return combined
}
func (r EmblemRules) score(items []EmblemInput) int {
	total := 0
	for _, e := range items {
		if e.ItemID == 0 {
			continue
		}
		score := r.RarityBase[e.Rarity]
		if e.IsPlatinum {
			score = r.PlatinumScore
		}
		total = sum(total, score)
	}
	return total
}
func (r EquipmentRules) base(e EquipmentPiece) int {
	if e.IsTitle {
		if override, ok := r.TitleItemOverrides[e.ItemID]; ok {
			return override
		}
		base := r.TitleRarityBase[e.Rarity]
		return sum(base, rounded(float64(min(max(0, e.Grade), r.GradeCap))*r.GradeWeight))
	}
	base := r.RarityBase[e.Rarity]
	if e.MinimumLevel > 0 {
		factor := r.LevelMinFactor + (1-r.LevelMinFactor)*float64(min(e.MinimumLevel, r.LevelCap))/float64(r.LevelCap)
		base = rounded(float64(base) * factor)
	}
	return sum(base, rounded(float64(min(max(0, e.Grade), r.GradeCap))*r.GradeWeight))
}
func (c CraftRules) score(e EquipmentPiece) int {
	table, step := c.ArmorReinforce, c.ArmorReinforceStepAfter
	switch {
	case e.IsWeapon && e.IsAmplified:
		table, step = c.WeaponAmplify, c.WeaponAmplifyStepAfter
	case e.IsWeapon:
		table, step = c.WeaponReinforce, c.WeaponReinforceStepAfter
	case e.IsAmplified:
		table, step = c.ArmorAmplify, c.ArmorAmplifyStepAfter
	}
	score := growth(e.ReinforceLevel, table, step)
	if e.IsWeapon {
		score = sum(score, growth(e.ForgeLevel, c.WeaponForge, c.WeaponForgeStepAfter))
	}
	return score
}
func (b *Breakdown) equipment(items []EquipmentPiece, r Rules) {
	sets := make(map[int64]int)
	for _, e := range items {
		if e.ItemID == 0 {
			continue
		}
		b.Equipment = sum(b.Equipment, r.Equipment.base(e))
		if e.PartSetID > 0 {
			sets[e.PartSetID]++
		}
		b.Craft = sum(b.Craft, r.Craft.score(e))
		b.Enchant = sum(b.Enchant, r.Enchant.score(e.EnchantCardID, e.EnchantStats))
		b.Emblem = sum(b.Emblem, r.Emblem.score(e.Emblems))
	}
	for _, count := range sets {
		tier, bonus := 0, 0
		for need, points := range r.Equipment.SetBonusByPieces {
			if need <= count && need > tier {
				tier, bonus = need, points
			}
		}
		b.Equipment = sum(b.Equipment, bonus)
	}
}
func (b *Breakdown) avatars(input CharacterInput, r Rules) {
	var seen [11]bool
	parts, sky := 0, 0
	a := r.Avatar
	for _, v := range input.Avatars {
		if v.ItemID == 0 || int(v.Slot) >= len(seen) || seen[v.Slot] {
			continue
		}
		seen[v.Slot] = true
		rare := v.IsRareSky || v.Grade >= 3
		score := a.NormalSlot
		switch v.Slot {
		case 8:
			score = a.SkinNormal
			if rare {
				score = a.SkinRare
			}
		case 9:
			score = a.AuraRarityBase[v.Rarity]
		case 10:
			score = a.WeaponAvatarNormal
			if rare {
				score = a.WeaponAvatarRare
			}
		default:
			parts++
			if v.IsRareSky {
				sky++
				score = a.RareSkySlot
			} else if v.Grade >= 2 {
				score = a.AdvancedSlot
			}
		}
		b.Avatar = sum(b.Avatar, score)
		b.Emblem = sum(b.Emblem, r.Emblem.score(v.Emblems))
	}
	switch {
	case parts == 8 && (input.Sky8Complete || sky == 8):
		b.Avatar = sum(b.Avatar, a.Sky8SetBonus)
	case parts == 8:
		b.Avatar = sum(b.Avatar, a.Full8SetBonus)
	case parts >= 5:
		b.Avatar = sum(b.Avatar, a.Part5SetBonus)
	}
}
func (r PetRules) score(p PetInput) int {
	score := r.RarityBase[p.Rarity]
	seen := map[string]bool{}
	for _, a := range p.Artifacts {
		k := strings.ToLower(strings.TrimSpace(a.Kind))
		if a.ItemID == 0 || seen[k] || (k != "red" && k != "green" && k != "blue") {
			continue
		}
		seen[k] = true
		score = sum(score, r.ArtifactRarityBase[a.Rarity])
	}
	return score
}
func (r MedalRules) score(m MedalInput) int {
	score := sum(r.RarityBase[m.Rarity], growth(m.ReinforceLevel, r.Reinforce, r.ReinforceStepAfter))
	count := 0
	for _, g := range m.Gems {
		if g.ItemID == 0 {
			continue
		}
		score = sum(score, r.GemRarityBase[g.Rarity])
		count++
		if count == 4 {
			break
		}
	}
	return score
}
func (r CollectBoxRules) score(boxes []CollectBoxInput) int {
	best := 0
	for _, box := range boxes {
		score, count := 0, 0
		for _, b := range box.Beads {
			if count >= r.MaxBeadsPerBox {
				break
			}
			if b.ItemID != 0 {
				score = sum(score, r.BeadRarityBase[b.Rarity])
				count++
			}
		}
		best = max(best, score)
	}
	return best
}
func Calculate(input CharacterInput, rules Rules) Breakdown {
	r := rules.Normalize()
	var b Breakdown
	b.equipment(input.Equipment, r)
	b.avatars(input, r)
	if p := input.Pet; p.Equipped && p.ItemID != 0 {
		b.Pet = r.Pet.score(p)
		b.Enchant = sum(b.Enchant, r.Enchant.score(p.EnchantCardID, p.EnchantStats))
	}
	if m := input.Medal; m.Equipped && m.ItemID != 0 {
		b.Medal = r.Medal.score(m)
	}
	b.CollectBox = r.CollectBox.score(input.CollectBoxes)
	b.Core = sum(b.Equipment, b.Craft, b.Enchant, b.Emblem)
	b.Other = sum(b.Avatar, b.Pet, b.Medal, b.CollectBox)
	b.Total = sum(b.Core, b.Other)
	for _, threshold := range r.RankThresholds {
		if b.Total < threshold {
			break
		}
		b.RankIndex++
	}
	b.RankName = r.RankNames[b.RankIndex]
	return b
}
