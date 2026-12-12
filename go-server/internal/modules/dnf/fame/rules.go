// Package fame calculates character fame from an equipped-item snapshot.
package fame

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
)

var RankThresholds = [6]int{2500, 5000, 7500, 10000, 12500, 14500}
var RankNames = [7]string{"探索", "开拓", "无畏", "征服", "战绝", "英杰", "武炼"}

type Rules struct {
	Version            int
	RankThresholds     []int
	RankNames          []string
	ExcludedAccountIDs []string
	Equipment          EquipmentRules
	Craft              CraftRules
	Enchant            EnchantRules
	Emblem             EmblemRules
	Avatar             AvatarRules
	Pet                PetRules
	Medal              MedalRules
	CollectBox         CollectBoxRules
}
type EquipmentRules struct {
	RarityBase         map[int]int
	TitleRarityBase    map[int]int
	TitleItemOverrides map[uint32]int
	LevelMinFactor     float64
	LevelCap           int
	GradeWeight        float64
	GradeCap           int
	SetBonusByPieces   map[int]int
}
type CraftRules struct {
	ArmorReinforce           []int
	ArmorReinforceStepAfter  int
	WeaponReinforce          []int
	WeaponReinforceStepAfter int
	ArmorAmplify             []int
	ArmorAmplifyStepAfter    int
	WeaponAmplify            []int
	WeaponAmplifyStepAfter   int
	WeaponForge              []int
	WeaponForgeStepAfter     int
}

// EnchantRules 按附魔实际属性计分：
// 1. 属强附魔（单属强/全属强）严格高于全部非属强附魔（ElementalBase > NonElementalCap）。
// 2. 同为属强附魔时，属强属性值越高名望越高（AllElementalBonus < ElementalPerPoint）。
// 3. 不再以卡牌稀有度或升级次数直接加分；升级仅在属性数值实际提升时通过属性生效。
type EnchantRules struct {
	ElementalBase         int
	ElementalPerPoint     int
	AllElementalBonus     int
	DualElementalBonus    int
	NonElementalMin       int
	NonElementalCap       int
	EquipAttackWeight     float64
	PrimaryStatWeight     float64
	CriticalWeight        float64
	SkillLevelBase        int
	SkillLevelPerLevel    int
	ElementalInflictScore int
	UtilityBase           int
	FallbackScore         int
}
type EmblemRules struct {
	RarityBase    map[int]int
	PlatinumScore int
}
type AvatarRules struct {
	NormalSlot         int
	AdvancedSlot       int
	RareSkySlot        int
	SkinNormal         int
	SkinRare           int
	AuraRarityBase     map[int]int
	WeaponAvatarNormal int
	WeaponAvatarRare   int
	Sky8SetBonus       int
	Full8SetBonus      int
	Part5SetBonus      int
}
type PetRules struct {
	RarityBase         map[int]int
	LevelWeight        int
	LevelCap           int
	ArtifactRarityBase map[int]int
}
type MedalRules struct {
	RarityBase         map[int]int
	Reinforce          []int
	ReinforceStepAfter int
	GemRarityBase      map[int]int
}
type CollectBoxRules struct {
	BeadRarityBase map[int]int
	MaxBeadsPerBox int
}

func DefaultRules() Rules {
	return Rules{
		Version:            2,
		RankThresholds:     slices.Clone(RankThresholds[:]),
		RankNames:          slices.Clone(RankNames[:]),
		ExcludedAccountIDs: []string{},
		Equipment: EquipmentRules{
			RarityBase:      map[int]int{0: 105, 1: 185, 2: 275, 3: 375, 4: 555, 5: 415, 6: 485},
			TitleRarityBase: map[int]int{0: 90, 1: 165, 2: 270, 3: 420, 4: 600, 5: 420, 6: 525},
			// 艾肯守护者（400339004/400339005）为无常驻面板属性的艾肯专用功能称号，避免因 PVF rarity=3 虚高为 420。
			TitleItemOverrides: map[uint32]int{400339004: 90, 400339005: 90},
			LevelMinFactor:     0.4,
			LevelCap:           90,
			GradeWeight:        0.5,
			GradeCap:           100,
			SetBonusByPieces:   map[int]int{2: 90, 3: 210, 5: 420, 6: 480, 9: 630},
		},
		Craft: CraftRules{
			ArmorReinforce:           []int{0, 8, 16, 25, 35, 46, 58, 72, 88, 106, 125, 155, 195, 240, 290, 345},
			ArmorReinforceStepAfter:  60,
			WeaponReinforce:          []int{0, 12, 24, 38, 54, 72, 92, 115, 145, 180, 220, 280, 360, 455, 560, 675},
			WeaponReinforceStepAfter: 120,
			ArmorAmplify:             []int{0, 14, 28, 44, 62, 82, 104, 128, 154, 182, 210, 260, 320, 390, 470, 560},
			ArmorAmplifyStepAfter:    95,
			WeaponAmplify:            []int{0, 18, 36, 56, 78, 104, 132, 164, 200, 240, 285, 360, 450, 555, 670, 800},
			WeaponAmplifyStepAfter:   135,
			WeaponForge:              []int{0, 20, 42, 68, 98, 132, 170, 215, 270},
			WeaponForgeStepAfter:     55,
		},
		Enchant: EnchantRules{
			ElementalBase:         100,
			ElementalPerPoint:     6,
			AllElementalBonus:     3,
			DualElementalBonus:    1,
			NonElementalMin:       15,
			NonElementalCap:       95,
			EquipAttackWeight:     1.4,
			PrimaryStatWeight:     1.05,
			CriticalWeight:        6.5,
			SkillLevelBase:        50,
			SkillLevelPerLevel:    15,
			ElementalInflictScore: 45,
			UtilityBase:           25,
			FallbackScore:         30,
		},
		Emblem: EmblemRules{
			RarityBase:    map[int]int{0: 15, 1: 25, 2: 40, 3: 60, 4: 80, 5: 60, 6: 80},
			PlatinumScore: 115,
		},
		Avatar: AvatarRules{
			NormalSlot:         8,
			AdvancedSlot:       14,
			RareSkySlot:        22,
			SkinNormal:         14,
			SkinRare:           20,
			AuraRarityBase:     map[int]int{0: 12, 1: 18, 2: 24, 3: 30, 4: 30, 5: 30, 6: 30},
			WeaponAvatarNormal: 16,
			WeaponAvatarRare:   22,
			Sky8SetBonus:       50,
			Full8SetBonus:      25,
			Part5SetBonus:      12,
		},
		Pet: PetRules{
			RarityBase:         map[int]int{0: 25, 1: 40, 2: 70, 3: 95, 4: 120, 5: 95, 6: 110},
			LevelWeight:        0,
			LevelCap:           0,
			ArtifactRarityBase: map[int]int{0: 8, 1: 14, 2: 22, 3: 32, 4: 44, 5: 32, 6: 40},
		},
		Medal: MedalRules{
			RarityBase:         map[int]int{0: 8, 1: 15, 2: 24, 3: 36, 4: 60, 5: 36, 6: 52},
			Reinforce:          []int{0, 2, 5, 8, 12, 16, 22, 28, 36, 44, 54, 64, 76},
			ReinforceStepAfter: 12,
			GemRarityBase:      map[int]int{0: 5, 1: 9, 2: 14, 3: 20, 4: 28, 5: 20, 6: 25},
		},
		CollectBox: CollectBoxRules{
			BeadRarityBase: map[int]int{0: 5, 1: 7, 2: 9, 3: 12, 4: 17, 5: 12, 6: 15},
			MaxBeadsPerBox: 10,
		},
	}
}

func (r Rules) IsAccountExcluded(accountID string) bool {
	want := strings.TrimSpace(accountID)
	if want == "" {
		return false
	}
	for _, id := range r.ExcludedAccountIDs {
		if strings.EqualFold(strings.TrimSpace(id), want) {
			return true
		}
	}
	return false
}

func LoadRules(path string) (Rules, error) {
	r := DefaultRules()
	if strings.TrimSpace(path) == "" {
		return r, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return Rules{}, err
	}
	if err = json.Unmarshal(b, &r); err != nil {
		return Rules{}, err
	}
	return r.Normalize(), nil
}
func scoreMap(values, defaults map[int]int, sets bool) map[int]int {
	for k, v := range values {
		if sets && k > 0 || !sets && k >= 0 && k <= 6 {
			defaults[k] = max(0, v)
		}
	}
	return defaults
}
func titleOverrideMap(values, defaults map[uint32]int) map[uint32]int {
	out := make(map[uint32]int, len(defaults)+len(values))
	for k, v := range defaults {
		out[k] = max(0, v)
	}
	for k, v := range values {
		if k > 0 {
			out[k] = max(0, v)
		}
	}
	return out
}
func scoreTable(values, defaults []int) []int {
	if len(values) == 0 {
		return defaults
	}
	out := slices.Clone(values)
	for i := range out {
		out[i] = max(0, out[i])
	}
	out[0] = 0
	return out
}
func normalizeAccountIDs(values []string) []string {
	if values == nil {
		return nil
	}
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, v := range values {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}
func sanitizeWeight(v, fallback float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return fallback
	}
	return v
}
func (r Rules) Normalize() Rules {
	d := DefaultRules()
	if reflect.DeepEqual(r, Rules{}) {
		return d
	}
	if r.Version <= 0 {
		r.Version = d.Version
	}
	t := r.RankThresholds
	valid := len(t) == 6
	for i, v := range t {
		if v <= 0 || i > 0 && v <= t[i-1] {
			valid = false
		}
	}
	if valid {
		r.RankThresholds = slices.Clone(t)
	} else {
		r.RankThresholds = d.RankThresholds
	}
	valid = len(r.RankNames) == 7
	for _, v := range r.RankNames {
		if strings.TrimSpace(v) == "" {
			valid = false
		}
	}
	if valid {
		r.RankNames = slices.Clone(r.RankNames)
	} else {
		r.RankNames = d.RankNames
	}
	if r.ExcludedAccountIDs != nil {
		r.ExcludedAccountIDs = normalizeAccountIDs(r.ExcludedAccountIDs)
	} else {
		r.ExcludedAccountIDs = d.ExcludedAccountIDs
	}
	r.Equipment.RarityBase = scoreMap(r.Equipment.RarityBase, d.Equipment.RarityBase, false)
	r.Equipment.TitleRarityBase = scoreMap(r.Equipment.TitleRarityBase, d.Equipment.TitleRarityBase, false)
	r.Equipment.TitleItemOverrides = titleOverrideMap(r.Equipment.TitleItemOverrides, d.Equipment.TitleItemOverrides)
	if math.IsNaN(r.Equipment.LevelMinFactor) || math.IsInf(r.Equipment.LevelMinFactor, 0) {
		r.Equipment.LevelMinFactor = d.Equipment.LevelMinFactor
	}
	r.Equipment.LevelMinFactor = max(0, min(1, r.Equipment.LevelMinFactor))
	if r.Equipment.LevelCap <= 0 {
		r.Equipment.LevelCap = d.Equipment.LevelCap
	}
	if math.IsNaN(r.Equipment.GradeWeight) || math.IsInf(r.Equipment.GradeWeight, 0) {
		r.Equipment.GradeWeight = d.Equipment.GradeWeight
	}
	r.Equipment.GradeWeight = max(0, r.Equipment.GradeWeight)
	r.Equipment.GradeCap = max(0, r.Equipment.GradeCap)
	r.Equipment.SetBonusByPieces = scoreMap(r.Equipment.SetBonusByPieces, d.Equipment.SetBonusByPieces, true)
	r.Craft.ArmorReinforce = scoreTable(r.Craft.ArmorReinforce, d.Craft.ArmorReinforce)
	r.Craft.ArmorReinforceStepAfter = max(0, r.Craft.ArmorReinforceStepAfter)
	r.Craft.WeaponReinforce = scoreTable(r.Craft.WeaponReinforce, d.Craft.WeaponReinforce)
	r.Craft.WeaponReinforceStepAfter = max(0, r.Craft.WeaponReinforceStepAfter)
	r.Craft.ArmorAmplify = scoreTable(r.Craft.ArmorAmplify, d.Craft.ArmorAmplify)
	r.Craft.ArmorAmplifyStepAfter = max(0, r.Craft.ArmorAmplifyStepAfter)
	r.Craft.WeaponAmplify = scoreTable(r.Craft.WeaponAmplify, d.Craft.WeaponAmplify)
	r.Craft.WeaponAmplifyStepAfter = max(0, r.Craft.WeaponAmplifyStepAfter)
	r.Craft.WeaponForge = scoreTable(r.Craft.WeaponForge, d.Craft.WeaponForge)
	r.Craft.WeaponForgeStepAfter = max(0, r.Craft.WeaponForgeStepAfter)
	if r.Enchant.ElementalBase <= 0 {
		r.Enchant = d.Enchant
	}
	if r.Enchant.ElementalPerPoint <= 0 {
		r.Enchant.ElementalPerPoint = d.Enchant.ElementalPerPoint
	}
	r.Enchant.AllElementalBonus = max(0, min(r.Enchant.AllElementalBonus, r.Enchant.ElementalPerPoint-1))
	r.Enchant.DualElementalBonus = max(0, min(r.Enchant.DualElementalBonus, max(0, r.Enchant.AllElementalBonus-1)))
	if r.Enchant.NonElementalCap <= 0 {
		r.Enchant.NonElementalCap = d.Enchant.NonElementalCap
	}
	if r.Enchant.NonElementalCap >= r.Enchant.ElementalBase {
		r.Enchant.NonElementalCap = max(1, r.Enchant.ElementalBase-1)
	}
	if r.Enchant.NonElementalMin <= 0 {
		r.Enchant.NonElementalMin = d.Enchant.NonElementalMin
	}
	r.Enchant.NonElementalMin = min(r.Enchant.NonElementalMin, r.Enchant.NonElementalCap)
	r.Enchant.EquipAttackWeight = sanitizeWeight(r.Enchant.EquipAttackWeight, d.Enchant.EquipAttackWeight)
	r.Enchant.PrimaryStatWeight = sanitizeWeight(r.Enchant.PrimaryStatWeight, d.Enchant.PrimaryStatWeight)
	r.Enchant.CriticalWeight = sanitizeWeight(r.Enchant.CriticalWeight, d.Enchant.CriticalWeight)
	if r.Enchant.SkillLevelBase <= 0 {
		r.Enchant.SkillLevelBase = d.Enchant.SkillLevelBase
	}
	if r.Enchant.SkillLevelPerLevel <= 0 {
		r.Enchant.SkillLevelPerLevel = d.Enchant.SkillLevelPerLevel
	}
	if r.Enchant.ElementalInflictScore <= 0 {
		r.Enchant.ElementalInflictScore = d.Enchant.ElementalInflictScore
	}
	if r.Enchant.UtilityBase <= 0 {
		r.Enchant.UtilityBase = d.Enchant.UtilityBase
	}
	if r.Enchant.FallbackScore <= 0 {
		r.Enchant.FallbackScore = d.Enchant.FallbackScore
	}
	r.Enchant.FallbackScore = min(r.Enchant.FallbackScore, r.Enchant.NonElementalCap)
	r.Emblem.RarityBase = scoreMap(r.Emblem.RarityBase, d.Emblem.RarityBase, false)
	r.Emblem.PlatinumScore = max(0, r.Emblem.PlatinumScore)
	r.Avatar.NormalSlot = max(0, r.Avatar.NormalSlot)
	r.Avatar.AdvancedSlot = max(0, r.Avatar.AdvancedSlot)
	r.Avatar.RareSkySlot = max(0, r.Avatar.RareSkySlot)
	r.Avatar.SkinNormal = max(0, r.Avatar.SkinNormal)
	r.Avatar.SkinRare = max(0, r.Avatar.SkinRare)
	r.Avatar.AuraRarityBase = scoreMap(r.Avatar.AuraRarityBase, d.Avatar.AuraRarityBase, false)
	r.Avatar.WeaponAvatarNormal = max(0, r.Avatar.WeaponAvatarNormal)
	r.Avatar.WeaponAvatarRare = max(0, r.Avatar.WeaponAvatarRare)
	r.Avatar.Sky8SetBonus = max(0, r.Avatar.Sky8SetBonus)
	r.Avatar.Full8SetBonus = max(0, r.Avatar.Full8SetBonus)
	r.Avatar.Part5SetBonus = max(0, r.Avatar.Part5SetBonus)
	r.Pet.RarityBase = scoreMap(r.Pet.RarityBase, d.Pet.RarityBase, false)
	r.Pet.LevelWeight = max(0, r.Pet.LevelWeight)
	r.Pet.LevelCap = max(0, r.Pet.LevelCap)
	r.Pet.ArtifactRarityBase = scoreMap(r.Pet.ArtifactRarityBase, d.Pet.ArtifactRarityBase, false)
	r.Medal.RarityBase = scoreMap(r.Medal.RarityBase, d.Medal.RarityBase, false)
	r.Medal.Reinforce = scoreTable(r.Medal.Reinforce, d.Medal.Reinforce)
	r.Medal.ReinforceStepAfter = max(0, r.Medal.ReinforceStepAfter)
	r.Medal.GemRarityBase = scoreMap(r.Medal.GemRarityBase, d.Medal.GemRarityBase, false)
	r.CollectBox.BeadRarityBase = scoreMap(r.CollectBox.BeadRarityBase, d.CollectBox.BeadRarityBase, false)
	r.CollectBox.MaxBeadsPerBox = max(0, r.CollectBox.MaxBeadsPerBox)
	return r
}
