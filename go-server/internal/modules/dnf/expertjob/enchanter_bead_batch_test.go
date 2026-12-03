package expertjob

import (
	"math"
	"reflect"
	"testing"
)

func beadBatchCatalog() *Catalog {
	recipes := &Config{JobType: EnchanterType, ExperienceThresholds: []int64{5, 20}, Recipes: map[int64]Recipe{}}
	return &Catalog{configs: map[byte]*Config{EnchanterType: recipes}, enchanter: &EnchanterConfig{
		Recipes: recipes,
		CardRecipes: map[int64]EnchanterCardRecipe{100: {
			Qualification: 1,
			RecipeItemID:  100,
			RequiredLevel: 1,
			Materials:     []RecipeEntry{{ItemID: 300, Count: 2}},
			BeadMaterials: []RecipeEntry{{ItemID: 500, Count: 3}},
		}},
		Cards:      map[int64]EnchanterCard{200: {Qualification: 1}},
		BeadByCard: map[int64]int64{200: 400},
		CardExperienceByLevel: map[int]EnchanterCardExperienceRule{
			1: {Level: 1, SuccessRates: [5]int{100, 50}, MinimumExperienceGain: 6, MaximumExperienceGain: 6},
			2: {Level: 2, SuccessRates: [5]int{100, 100}, MinimumExperienceGain: 1, MaximumExperienceGain: 1},
		},
	}}
}

func TestEnchanterBeadBatchIndependentRollsAndOneExperienceCommit(t *testing.T) {
	c := beadBatchCatalog()
	rolls := []int{49, 50, 0}
	n := 0
	plan, err := c.PlanEnchanterBeads(0, 100, 200, 3, func(limit int) int {
		if limit != 100 {
			t.Fatal(limit)
		}
		r := rolls[n]
		n++
		return r
	})
	wantMaterials := []RecipeEntry{{ItemID: 300, Count: 6}, {ItemID: 500, Count: 9}}
	if err != nil || n != 3 || plan.SuccessCount != 2 || plan.FailureCount != 1 || plan.FinalExperience != 12 || plan.ExperienceGain != 12 || !plan.LevelChanged || plan.GoldCost != 0 || !reflect.DeepEqual(plan.Materials, wantMaterials) || !reflect.DeepEqual(plan.AttemptedOutputs, []RecipeEntry{{ItemID: 400, Count: 3}}) || !reflect.DeepEqual(plan.Rewards, []RecipeEntry{{ItemID: 400, Count: 2}}) {
		t.Fatalf("plan=%+v calls=%d err=%v", plan, n, err)
	}
}

func TestEnchanterBeadBatchMergesDuplicateBeadAndInputMaterials(t *testing.T) {
	c := beadBatchCatalog()
	r := c.enchanter.CardRecipes[100]
	r.BeadMaterials = []RecipeEntry{{ItemID: 300, Count: 1}, {ItemID: 250, Count: 4}}
	c.enchanter.CardRecipes[100] = r
	plan, err := c.PlanEnchanterBeads(0, 100, 200, 2, func(int) int { return 0 })
	wantMaterials := []RecipeEntry{{ItemID: 250, Count: 8}, {ItemID: 300, Count: 6}}
	if err != nil || !reflect.DeepEqual(plan.Materials, wantMaterials) {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
}

func TestEnchanterBeadBatchAllFailuresStillConsumesAttempts(t *testing.T) {
	plan, err := beadBatchCatalog().PlanEnchanterBeads(0, 100, 200, 4, func(int) int { return 99 })
	wantMaterials := []RecipeEntry{{ItemID: 300, Count: 8}, {ItemID: 500, Count: 12}}
	if err != nil || plan.SuccessCount != 0 || plan.FailureCount != 4 || plan.ExperienceGain != 0 || plan.FinalExperience != 0 || plan.LevelChanged || len(plan.Rewards) != 0 || !reflect.DeepEqual(plan.Materials, wantMaterials) || plan.AttemptedOutputs[0].Count != 4 {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
}

func TestEnchanterBeadBatchValidationAndMaximum(t *testing.T) {
	c := beadBatchCatalog()
	for _, count := range []int{-1, 0, 65536} {
		if _, err := c.PlanEnchanterBeads(0, 100, 200, count, nil); err == nil {
			t.Fatal(count)
		}
	}
	for _, pair := range [][2]int64{{101, 200}, {100, 201}} {
		if _, err := c.PlanEnchanterBeads(0, pair[0], pair[1], 1, nil); err == nil {
			t.Fatal(pair)
		}
	}
	p, err := c.PlanEnchanterBeads(0, 100, 200, 65535, func(int) int { return 99 })
	wantMax := []RecipeEntry{{ItemID: 300, Count: 131070}, {ItemID: 500, Count: 196605}}
	if err != nil || p.FailureCount != 65535 || !reflect.DeepEqual(p.Materials, wantMax) {
		t.Fatalf("max=%+v %v", p, err)
	}
	r := c.enchanter.CardRecipes[100]
	r.Materials[0].Count = math.MaxInt64
	c.enchanter.CardRecipes[100] = r
	if _, err := c.PlanEnchanterBeads(0, 100, 200, 2, func(int) int { return 99 }); err == nil {
		t.Fatal("material multiplication overflow accepted")
	}
}
