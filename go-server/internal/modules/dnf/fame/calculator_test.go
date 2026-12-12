package fame

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// These synthetic loadouts use twelve equipment slots plus an optional title.
// The expected category scores below are fixed independently of the calculator.
func loadout(stage int) CharacterInput {
	var c CharacterInput
	rarity := []int{1, 6, 4, 4, 4}[stage]
	level := []int{0, 5, 8, 9, 12}[stage]
	for i := 0; i < 12; i++ {
		e := EquipmentPiece{Slot: uint16(12 + i), ItemID: uint32(100 + i), MinimumLevel: 90, Rarity: rarity, IsWeapon: i == 0, ReinforceLevel: level, IsAmplified: stage >= 3}
		if stage >= 1 {
			e.EnchantCardID = 200
			e.EnchantRarity = []int{0, 1, 3, 6, 4}[stage]
			e.EnchantUpgrade = []int{0, 0, 0, 2, 5}[stage]
			switch stage {
			case 1:
				e.EnchantStats = EnchantStats{Resolved: true, PrimaryStat: 35}
			case 2:
				if i >= 5 && i < 8 {
					e.EnchantStats = EnchantStats{Resolved: true, MaxSingleElemental: 12}
				} else {
					e.EnchantStats = EnchantStats{Resolved: true, PrimaryStat: 55}
				}
			case 3:
				if i >= 5 && i < 9 {
					e.EnchantStats = EnchantStats{Resolved: true, AllElementalAttack: 18}
				} else {
					e.EnchantStats = EnchantStats{Resolved: true, EquipAttack: 55}
				}
			case 4:
				if i >= 5 && i < 9 {
					e.EnchantStats = EnchantStats{Resolved: true, MaxSingleElemental: 20}
				} else {
					e.EnchantStats = EnchantStats{Resolved: true, EquipAttack: 65}
				}
			}
		}
		if stage >= 2 {
			e.Grade = 100
			if i < 5 {
				e.PartSetID = 1
			}
		}
		if stage >= 3 {
			if i >= 5 && i < 11 {
				e.PartSetID = int64(2 + (i-5)/3)
			}
			if e.IsWeapon {
				e.ForgeLevel = 8
			}
		}
		c.Equipment = append(c.Equipment, e)
	}
	if stage >= 1 {
		title := EquipmentPiece{Slot: 30, ItemID: 150, IsTitle: true, Rarity: 4}
		if stage == 1 {
			title.Rarity = 3
		}
		c.Equipment = append(c.Equipment, title)
	}
	if stage < 2 {
		return c
	}
	for i := 0; i < 8; i++ {
		v := AvatarPiece{Slot: uint16(i), ItemID: uint32(300 + i), Grade: 2, IsRareSky: stage >= 3, Emblems: []EmblemInput{{ItemID: 400, Rarity: 2}}}
		if stage >= 3 {
			v.Emblems = []EmblemInput{{ItemID: 401, Rarity: 3}, {ItemID: 402, Rarity: 3}}
		}
		if stage == 4 {
			v.Emblems[0].IsPlatinum = true
			v.Emblems[1].Rarity = 4
		}
		c.Avatars = append(c.Avatars, v)
	}
	c.Pet = PetInput{Equipped: true, ItemID: 500, Rarity: 2, Level: 30}
	c.Medal = MedalInput{Equipped: true, ItemID: 600, Rarity: 2}
	if stage >= 3 {
		r := 6
		sub := 3
		upgrade := 2
		reinforce := 7
		if stage == 4 {
			r = 4
			sub = 4
			upgrade = 5
			reinforce = 12
		}
		petStats := EnchantStats{Resolved: true, AllElementalAttack: 15}
		if stage == 4 {
			petStats = EnchantStats{Resolved: true, AllElementalAttack: 16}
		}
		c.Pet = PetInput{Equipped: true, ItemID: 500, Rarity: r, Level: 50, EnchantCardID: 700, EnchantRarity: r, EnchantUpgrade: upgrade, EnchantStats: petStats}
		for i, k := range []string{"red", "blue", "green"} {
			c.Pet.Artifacts = append(c.Pet.Artifacts, PetArtifactInput{k, uint32(510 + i), sub})
		}
		c.Medal.Rarity = r
		c.Medal.ReinforceLevel = reinforce
		for i := 0; i < 4; i++ {
			c.Medal.Gems = append(c.Medal.Gems, GemInput{uint32(610 + i), sub})
		}
		box := CollectBoxInput{}
		for i := 0; i < 10; i++ {
			box.Beads = append(box.Beads, CollectBeadInput{uint32(710 + i), sub})
		}
		c.CollectBoxes = []CollectBoxInput{box}
	}
	if stage == 4 {
		for i := 8; i <= 10; i++ {
			c.Avatars = append(c.Avatars, AvatarPiece{Slot: uint16(i), ItemID: uint32(300 + i), Grade: 3, Rarity: 4})
		}
	}
	return c
}
func TestLoadouts(t *testing.T) {
	for stage, tc := range []struct {
		name        string
		cat         [8]uint16
		total, rank int
	}{
		{"新满级", [8]uint16{2220}, 2220, 0},
		{"传说散搭", [8]uint16{6240, 578, 444}, 7262, 2},
		{"90A常规", [8]uint16{8280, 1113, 1038, 320, 137, 70, 24, 0}, 10982, 4},
		{"90B全毕业", [8]uint16{8700, 2512, 1653, 960, 226, 206, 160, 120}, 14537, 6},
		{"极限神豪", [8]uint16{8700, 4240, 1807, 1560, 298, 252, 248, 170}, 17275, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := Calculate(loadout(stage), DefaultRules())
			core := int(tc.cat[0]) + int(tc.cat[1]) + int(tc.cat[2]) + int(tc.cat[3])
			if b.Categories() != tc.cat || b.Core != core || b.Other != tc.total-core || b.Total != tc.total || b.RankIndex != tc.rank || b.RankName != RankNames[tc.rank] {
				t.Fatalf("%+v", b)
			}
			if stage >= 3 {
				otherRatio := float64(b.Other) / float64(b.Total)
				if otherRatio < 0.04 || otherRatio > 0.06 {
					t.Fatalf("expected Other ratio near 5%%, got %.4f (%d/%d)", otherRatio, b.Other, b.Total)
				}
			}
		})
	}
}
func TestRanks(t *testing.T) {
	if got := Calculate(CharacterInput{}, Rules{}); got != (Breakdown{RankName: "探索"}) {
		t.Fatal(got)
	}
	for i, n := range RankThresholds {
		for offset := -1; offset <= 0; offset++ {
			r := DefaultRules()
			r.Equipment.RarityBase[0] = n + offset
			b := Calculate(CharacterInput{Equipment: []EquipmentPiece{{ItemID: 1}}}, r)
			if b.RankIndex != i+1+offset {
				t.Fatal(b)
			}
		}
	}
	if got := (Breakdown{Equipment: -1, Craft: 70000, Enchant: 1, Emblem: 2, Avatar: 3, Pet: 4, Medal: 5, CollectBox: 6}).Categories(); got != ([8]uint16{0, 65535, 1, 2, 3, 4, 5, 6}) {
		t.Fatal(got)
	}
}
func TestEquipmentAndCraft(t *testing.T) {
	r := DefaultRules()
	e := EquipmentPiece{Rarity: 4, MinimumLevel: 45, Grade: 200}
	if got := r.Equipment.base(e); got != 439 {
		t.Fatal(got)
	}
	e.IsTitle = true
	if got := r.Equipment.base(e); got != 650 {
		t.Fatal(got)
	}
	for _, v := range []struct {
		weapon, amp bool
		at15, at16  int
	}{{false, false, 345, 405}, {true, false, 675, 795}, {false, true, 560, 655}, {true, true, 800, 935}} {
		e := EquipmentPiece{IsWeapon: v.weapon, IsAmplified: v.amp, ReinforceLevel: 15}
		if r.Craft.score(e) != v.at15 {
			t.Fatal(e)
		}
		e.ReinforceLevel++
		if r.Craft.score(e) != v.at16 {
			t.Fatal(e)
		}
	}
	for level, want := range []int{0, 20, 42, 68, 98, 132, 170, 215, 270, 325} {
		if r.Craft.score(EquipmentPiece{IsWeapon: true, ForgeLevel: level}) != want {
			t.Fatal(level)
		}
	}
	if r.Enchant.score(0, EnchantStats{Resolved: true, AllElementalAttack: 20}) != 0 {
		t.Fatal("zero enchant id")
	}
	// 附魔按实际属性计分：无升级粉卡（如+12属强）必须高于升2次紫卡（如+10属强或任意非属强）
	unupgradedPinkElem := r.Enchant.score(1001, EnchantStats{Resolved: true, MaxSingleElemental: 12})
	upgradedPurpleElem := r.Enchant.score(1002, EnchantStats{Resolved: true, MaxSingleElemental: 10})
	maxNonElemental := r.Enchant.score(1003, EnchantStats{Resolved: true, EquipAttack: 90, PrimaryStat: 90, Critical: 15, SkillLevelUp: 3})
	minElemental := r.Enchant.score(1004, EnchantStats{Resolved: true, MaxSingleElemental: 1})
	elem15All := r.Enchant.score(1005, EnchantStats{Resolved: true, AllElementalAttack: 15})
	elem20Single := r.Enchant.score(1006, EnchantStats{Resolved: true, MaxSingleElemental: 20})
	if !(minElemental > maxNonElemental && unupgradedPinkElem > upgradedPurpleElem && elem20Single > elem15All && elem15All > unupgradedPinkElem) {
		t.Fatalf("enchant ordering failed: minElem=%d maxNonElem=%d pink12=%d purple10=%d all15=%d single20=%d",
			minElemental, maxNonElemental, unupgradedPinkElem, upgradedPurpleElem, elem15All, elem20Single)
	}
	// 艾肯称号特例修正：低于常规节日稀有称号
	aikenTitle := EquipmentPiece{ItemID: 400339004, Rarity: 3, IsTitle: true}
	aikenTitle2 := EquipmentPiece{ItemID: 400339005, Rarity: 3, IsTitle: true}
	holidayRareTitle := EquipmentPiece{ItemID: 400339999, Rarity: 2, IsTitle: true}
	if r.Equipment.base(aikenTitle) != 90 || r.Equipment.base(aikenTitle2) != 90 || r.Equipment.base(aikenTitle) >= r.Equipment.base(holidayRareTitle) {
		t.Fatalf("aiken title override failed: aiken1=%d aiken2=%d holiday=%d",
			r.Equipment.base(aikenTitle), r.Equipment.base(aikenTitle2), r.Equipment.base(holidayRareTitle))
	}
	if r.Emblem.score([]EmblemInput{{1, 3, false}, {2, 3, true}}) != 175 {
		t.Fatal("emblems")
	}
}
func TestLimits(t *testing.T) {
	r := DefaultRules()
	c := loadout(4)
	c.Pet.Level = 1
	bLowLv := Calculate(c, r)
	c.Pet.Level = 999
	c.Pet.Artifacts = append(c.Pet.Artifacts, PetArtifactInput{"red", 999, 4})
	c.Medal.Gems = append(c.Medal.Gems, GemInput{999, 4})
	c.CollectBoxes[0].Beads = append(c.CollectBoxes[0].Beads, CollectBeadInput{999, 4})
	c.CollectBoxes = append([]CollectBoxInput{{BoxIndex: 1, Beads: []CollectBeadInput{{1, 4}}}}, c.CollectBoxes...)
	b := Calculate(c, r)
	if b.Pet != 252 || bLowLv.Pet != 252 || b.Medal != 248 || b.CollectBox != 170 {
		t.Fatalf("lowLv=%+v hiLv=%+v", bLowLv, b)
	}
	c.Pet.Equipped = false
	c.Medal.Equipped = false
	b = Calculate(c, r)
	if b.Pet != 0 || b.Medal != 0 || b.Enchant != 1608 {
		t.Fatal(b)
	}
	c = loadout(2)
	c.Sky8Complete = true
	if Calculate(c, r).Avatar != 162 {
		t.Fatal("sky flag")
	}
	c.Avatars = c.Avatars[:5]
	if Calculate(c, r).Avatar != 82 {
		t.Fatal("five distinct slots")
	}
	if growth(13, r.Medal.Reinforce, r.Medal.ReinforceStepAfter) != 88 || growth(math.MaxInt, r.Craft.WeaponForge, 55) != math.MaxInt {
		t.Fatal("growth")
	}
}
func TestRules(t *testing.T) {
	defaults := DefaultRules()
	if len(defaults.ExcludedAccountIDs) != 0 || defaults.IsAccountExcluded("dnf:99001") {
		t.Fatal("default account exclusions must be empty")
	}
	data, err := os.ReadFile("../../../../configs/fame_rules.json")
	if err != nil {
		t.Fatal(err)
	}
	var shipped Rules
	if err = json.Unmarshal(data, &shipped); err != nil || !reflect.DeepEqual(shipped, defaults) {
		t.Fatal("shipped defaults", err)
	}
	p := filepath.Join(t.TempDir(), "rules.json")
	for _, path := range []string{"", p} {
		r, err := LoadRules(path)
		if err != nil || !reflect.DeepEqual(r, defaults) {
			t.Fatal(path, err)
		}
	}
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"ExcludedAccountIDs":["dnf:99001","dnf:99002"],"Equipment":{"RarityBase":{"4":777},"GradeWeight":0,"LevelMinFactor":2},"RankThresholds":[1],"Craft":{"WeaponForge":[]}}`)
	r, err := LoadRules(p)
	if err != nil {
		t.Fatal(err)
	}
	b := Calculate(CharacterInput{Equipment: []EquipmentPiece{{ItemID: 1, Rarity: 4, Grade: 90}}}, r)
	if b.Total != 777 || r.Equipment.LevelMinFactor != 1 || r.Equipment.RarityBase[6] != 485 || !reflect.DeepEqual(r.Craft, defaults.Craft) || !reflect.DeepEqual(r.RankThresholds, defaults.RankThresholds) || !r.IsAccountExcluded("dnf:99001") || !r.IsAccountExcluded("dnf:99002") {
		t.Fatal(b, r)
	}
	n := r.Normalize()
	n.RankNames[0] = "x"
	n.Craft.WeaponForge[1] = 0
	n.Equipment.RarityBase[4] = 0
	n.ExcludedAccountIDs[0] = "other"
	if r.RankNames[0] != "探索" || r.Craft.WeaponForge[1] != 20 || r.Equipment.RarityBase[4] != 777 || r.ExcludedAccountIDs[0] != "dnf:99001" {
		t.Fatal("shared state")
	}
	write(`{"ExcludedAccountIDs":[]}`)
	rEmpty, err := LoadRules(p)
	if err != nil || rEmpty.IsAccountExcluded("dnf:99001") || rEmpty.IsAccountExcluded("dnf:99002") {
		t.Fatalf("explicit empty ExcludedAccountIDs should disable exclusions: err=%v r=%+v", err, rEmpty)
	}
	write("{")
	if _, err = LoadRules(p); err == nil {
		t.Fatal("malformed JSON accepted")
	}
}

func TestLoadV1RulesJSONUpgradesEnchantAndAikenTitle(t *testing.T) {
	defaults := DefaultRules()
	p := filepath.Join(t.TempDir(), "v1_fame_rules.json")
	v1 := `{"Version":1,"ExcludedAccountIDs":["dnf:99001","dnf:99002"],"Enchant":{"RarityBase":{"3":80,"4":120},"UpgradeStep":12,"MaxUpgrade":5}}`
	if err := os.WriteFile(p, []byte(v1), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := LoadRules(p)
	if err != nil {
		t.Fatalf("LoadRules v1 failed: %v", err)
	}
	if !reflect.DeepEqual(r.Enchant, defaults.Enchant) {
		t.Fatalf("v1 Enchant did not upgrade to full v2 defaults:\ngot:  %+v\nwant: %+v", r.Enchant, defaults.Enchant)
	}
	if r.Equipment.TitleItemOverrides[400339004] != 90 || r.Equipment.TitleItemOverrides[400339005] != 90 {
		t.Fatalf("v1 TitleItemOverrides missing Aiken title fix: %+v", r.Equipment.TitleItemOverrides)
	}
}
