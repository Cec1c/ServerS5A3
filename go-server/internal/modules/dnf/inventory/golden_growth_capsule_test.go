package inventory

import (
	"context"
	"strings"
	"testing"
	"time"

	dnfquest "longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestGoldenGrowthCapsuleDefinitionValidate(t *testing.T) {
	valid := GoldenGrowthCapsuleDefinition{
		ItemID: 490702738, PVFPath: "stackable/cash/chn_490702738.stk",
		MinimumLevel: 1, MaximumLevel: 10, TargetLevel: 85,
		Jobs: []string{"[all]"}, Places: []string{"[seria room]"},
	}
	if err := valid.Validate(90); err != nil {
		t.Fatalf("audited definition rejected: %v", err)
	}
	// 目标必须高于使用区间上限：把目标压到区间里就不是「绝对目标」了。
	targetInBand := valid
	targetInBand.TargetLevel = 10
	if err := targetInBand.Validate(90); err == nil {
		t.Fatalf("target inside the usable band was accepted")
	}
	// 目标不能超过本服等级上限。
	targetOverCap := valid
	targetOverCap.TargetLevel = 91
	if err := targetOverCap.Validate(90); err == nil {
		t.Fatalf("target above the level cap was accepted")
	}
	// 90 级目标在 90 级上限下仍必须满足「高于区间上限」。
	target90 := valid
	target90.TargetLevel = 90
	if err := target90.Validate(90); err != nil {
		t.Fatalf("90 target with 90 cap rejected: %v", err)
	}
	noJobs := valid
	noJobs.Jobs = nil
	if err := noJobs.Validate(90); err == nil {
		t.Fatalf("definition without usable jobs was accepted")
	}
	noPlaces := valid
	noPlaces.Places = nil
	if err := noPlaces.Validate(90); err == nil {
		t.Fatalf("definition without usable places was accepted")
	}
	badPlace := valid
	badPlace.Places = []string{"[dungeon]"}
	if err := badPlace.Validate(90); err == nil {
		t.Fatalf("unsupported usable place was accepted")
	}
	badItem := valid
	badItem.ItemID = 0
	if err := badItem.Validate(90); err == nil {
		t.Fatalf("definition without item id was accepted")
	}
	emptyPath := valid
	emptyPath.PVFPath = " "
	if err := emptyPath.Validate(90); err == nil {
		t.Fatalf("definition without PVF path was accepted")
	}
}

// 历史修复只认两种已核实的授权截止等级：84（旧 PVF 的 85 级目标）与 89（90 级目标）。
func TestGoldenGrowthCapsuleRepairBoundary(t *testing.T) {
	cases := []struct {
		cutoff, level int
		want          bool
	}{
		{84, 85, true},
		{84, 90, true},
		{89, 90, true},
		{84, 84, false},
		{89, 89, false},
		{83, 90, false},
		{88, 90, false},
		{90, 91, false},
		{0, 90, false},
	}
	for _, tc := range cases {
		if got := goldenGrowthCapsuleRepairBoundary(tc.cutoff, tc.level); got != tc.want {
			t.Fatalf("boundary cutoff=%d level=%d got %v want %v", tc.cutoff, tc.level, got, tc.want)
		}
	}
}

func goldenGrowthCapsuleAuthorizationStats(cutoff int) map[string]int64 {
	return map[string]int64{
		"delete_flag":                      0,
		"story_ticket_v1_version":          1,
		"story_ticket_v1_cutoff":           int64(cutoff),
		"story_ticket_v1_generation":       1,
		"story_ticket_v1_revision":         1,
		"story_ticket_v1_source_item":      GoldenGrowthCapsuleAuditedItemID,
		"story_ticket_v1_granted_at":       1700000000,
		"story_ticket_v1_question_1000001": 1,
	}
}

func seedGoldenGrowthRepairCharacter(t *testing.T, ctx context.Context, g repo.Group, characterID, accountID string, stats map[string]int64) {
	t.Helper()
	err := g.CharacterSettlement.WithinCharacterSettlement(ctx, characterID, func(tx repo.Group) error {
		character := repo.CharacterRecord{
			CharacterID: characterID, AccountID: accountID, Job: "0",
			Level: int(stats["story_ticket_v1_cutoff"]) + 1,
			Stats: map[string]int64{}, UpdatedAt: time.Unix(1700000000, 0).UTC(),
		}
		for key, value := range stats {
			character.Stats[key] = value
		}
		if err := tx.Character.Save(ctx, character); err != nil {
			return err
		}
		return tx.Quest.Save(ctx, repo.QuestRecord{CharacterID: characterID, UpdatedAt: time.Unix(1700000000, 0).UTC()})
	})
	if err != nil {
		t.Fatalf("seed character: %v", err)
	}
}

// 没有真实胶囊授权记录的角色连事务都不开：等级不是授权。
func TestReconcileGoldenGrowthCapsuleQuestsWithoutAuthorization(t *testing.T) {
	ctx := context.Background()
	g := memory.NewMemoryGroup()
	result, err := ReconcileGoldenGrowthCapsuleQuests(ctx, g, GoldenGrowthQuestRepairRequest{
		AccountID: "acc-1", CharacterID: "77", Catalog: &dnfquest.Catalog{},
		Character: repo.CharacterRecord{CharacterID: "77", AccountID: "acc-1", Level: 90, Stats: map[string]int64{"delete_flag": 0}},
		Now:       time.Unix(1700000000, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("reconcile without authorization: %v", err)
	}
	if result.Applied || result.Reason != "no_authorization" {
		t.Fatalf("unexpected result %+v", result)
	}
}

// 修复标记存在时幂等：不再改任务账，也不再开事务。
func TestReconcileGoldenGrowthCapsuleQuestsIdempotentMarker(t *testing.T) {
	ctx := context.Background()
	g := memory.NewMemoryGroup()
	stats := goldenGrowthCapsuleAuthorizationStats(84)
	// 两件事各带一个标记：职业选择任务修复、三族自动完成。
	stats[GoldenGrowthProfessionChoicesMarker] = 1
	stats[GoldenGrowthQuestFamiliesMarker] = 1
	record := repo.CharacterRecord{CharacterID: "77", AccountID: "acc-1", Job: "0", Level: 85, Stats: stats}
	result, err := ReconcileGoldenGrowthCapsuleQuests(ctx, g, GoldenGrowthQuestRepairRequest{
		AccountID: "acc-1", CharacterID: "77", Catalog: &dnfquest.Catalog{},
		Character: record, Now: time.Unix(1700000000, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("reconcile with marker: %v", err)
	}
	if result.Applied || result.Reason != "already_reconciled" {
		t.Fatalf("unexpected result %+v", result)
	}
}

// 未核实的授权截止等级不修：只有 84/89 两条已审计边界。
func TestReconcileGoldenGrowthCapsuleQuestsRejectsUnauditedCutoff(t *testing.T) {
	ctx := context.Background()
	g := memory.NewMemoryGroup()
	stats := goldenGrowthCapsuleAuthorizationStats(60)
	seedGoldenGrowthRepairCharacter(t, ctx, g, "77", "acc-1", stats)
	result, err := ReconcileGoldenGrowthCapsuleQuests(ctx, g, GoldenGrowthQuestRepairRequest{
		AccountID: "acc-1", CharacterID: "77", Catalog: &dnfquest.Catalog{},
		Character: repo.CharacterRecord{CharacterID: "77", AccountID: "acc-1", Level: 85, Stats: stats},
		Now:       time.Unix(1700000000, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("reconcile with unaudited cutoff: %v", err)
	}
	if result.Applied || !strings.Contains(result.Reason, "not audited") {
		t.Fatalf("unexpected result %+v", result)
	}
}

// 账号归属不符必须拒绝，不能因为授权看起来合法就改别人的任务账。
func TestReconcileGoldenGrowthCapsuleQuestsRejectsForeignAccount(t *testing.T) {
	ctx := context.Background()
	g := memory.NewMemoryGroup()
	stats := goldenGrowthCapsuleAuthorizationStats(84)
	seedGoldenGrowthRepairCharacter(t, ctx, g, "77", "acc-1", stats)
	_, err := ReconcileGoldenGrowthCapsuleQuests(ctx, g, GoldenGrowthQuestRepairRequest{
		AccountID: "acc-2", CharacterID: "77", Catalog: &dnfquest.Catalog{},
		Character: repo.CharacterRecord{CharacterID: "77", AccountID: "acc-2", Level: 85, Stats: stats},
		Now:       time.Unix(1700000000, 0).UTC(),
	})
	if err == nil {
		t.Fatalf("foreign account was allowed to repair another account's quests")
	}
}
