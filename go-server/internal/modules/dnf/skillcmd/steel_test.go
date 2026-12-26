package skillcmd

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/pvf"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/skill"
)

func steelFixture(t *testing.T, level, grow int) (repo.Group, OwnerOptions) {
	t.Helper()
	ctx := context.Background()
	r := seededSkillOwnerRepositories(t, ctx)
	s := skillRuleTextSource{
		skill.DefaultList: "31 `a.skl`\n35 `b.skl`\n161 `c.skl`\n134 `d.skl`\n",
	}
	const common = "[maximum level] 10\n[level interval] 2\n[skill fitness growtype] 3\n[/skill fitness growtype]\n[skill fitness second growtype] 2\n[/skill fitness second growtype]\n"
	s["skill/a.skl"] = common + "[required level] 25\n[purchase cost] 25\n[steel learning skill] 1 50 200 4\n"
	s["skill/b.skl"] = common + "[required level] 15\n[purchase cost] 10\n[steel learning skill] 1 25 300 4\n"
	s["skill/c.skl"] = common + "[required level] 55\n[special purchase cost] 2\n[steel learning skill] 1 50 200 4\n"
	s["skill/d.skl"] = s["skill/c.skl"]
	index, err := pvf.Build(ctx, s, pvf.BuildOptions{Lists: []string{skill.DefaultList}})
	if err != nil {
		t.Fatal(err)
	}
	table, err := skill.Load(ctx, index, skill.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ch, _, _ := r.Character.Load(ctx, "31")
	ch.Level = level
	ch.Stats["grow_type"] = int64(grow)
	if err := r.Character.Save(ctx, ch); err != nil {
		t.Fatal(err)
	}
	points := repo.SkillPointState{TotalSP: 300, RemainingSP: 300, TotalTP: 10, RemainingTP: 10, SyncedLevel: level}
	if err := r.Skill.Save(ctx, repo.SkillRecord{CharacterID: "31", Points: points}); err != nil {
		t.Fatal(err)
	}
	return r, OwnerOptions{Catalog: table, InitialLevels: map[uint16]int{}, PointBaseline: &points}
}

func steelUnlock(t *testing.T, r repo.Group) {
	t.Helper()
	if err := r.Quest.Save(context.Background(), repo.QuestRecord{CharacterID: "31", States: map[int64]repo.QuestState{355: {Status: "completed"}}}); err != nil {
		t.Fatal(err)
	}
}

func steelBuy(t *testing.T, r repo.Group, opts OwnerOptions, id uint16, delta int) (MutationResult, error) {
	t.Helper()
	owner, err := NewOwner(r, opts)
	if err != nil {
		t.Fatal(err)
	}
	entry := BuySkillEntry{SkillID: id, LevelDelta: byte(delta)}
	if delta < 0 {
		entry.RefundFlag = 1
		entry.LevelDelta = byte(-delta)
	}
	return owner.ApplyBuy(context.Background(), NewBuyCommand(alignedRequest("acc-skill", 31), BuySkillRequest{Count: 1, Entries: []BuySkillEntry{entry}}))
}

func TestSteelGatePricingRefundAndIndependentPVP(t *testing.T) {
	ctx := context.Background()
	r, opts := steelFixture(t, 90, 0x21)
	pk := PVPRepositories(r, "acc-skill", "31")
	if _, err := PreparePVPSkills(ctx, r, "acc-skill", "31"); err != nil {
		t.Fatal(err)
	}
	if err := r.Quest.Save(ctx, repo.QuestRecord{CharacterID: "31", States: map[int64]repo.QuestState{355: {Status: "active", ProgressValue: 0}}}); err != nil {
		t.Fatal(err)
	}
	for _, view := range []repo.Group{r, pk} {
		for _, id := range []uint16{31, 35, 161, 134} {
			if _, err := steelBuy(t, view, opts, id, 1); !errors.Is(err, ErrSteelQuestRequired) {
				t.Fatalf("locked %d: %v", id, err)
			}
		}
	}
	steelUnlock(t, r)
	for _, step := range []struct {
		id            uint16
		delta, sp, tp int
	}{{31, 2, 200, 10}, {35, 1, 170, 10}, {161, 1, 170, 8}, {134, 1, 170, 6}, {35, -1, 200, 6}, {31, -1, 250, 6}} {
		result, err := steelBuy(t, r, opts, step.id, step.delta)
		if err != nil || result.Points.RemainingSP != step.sp || result.Points.RemainingTP != step.tp {
			t.Fatalf("step %+v points %+v err %v", step, result.Points, err)
		}
	}
	if got, err := steelBuy(t, pk, opts, 35, 2); err != nil || got.Points.RemainingSP != 240 {
		t.Fatalf("PK %v %v", got.Points, err)
	}
	page, err := PrepareDojoSkills(ctx, r, "acc-skill", "31")
	if err != nil || page.Skills[35].SteelPaidFrom != 1 || page.Skills[35].Level != 2 || len(page.Trees.Other.Skills) != 0 || page.Points.RemainingSP != 240 {
		t.Fatalf("dojo persisted %+v %v", page, err)
	}
	ordinary, _, _ := r.Skill.Load(ctx, "31")
	if ordinary.Skills[31].Level != 1 || ordinary.Skills[35].Level != 0 || ordinary.Points.RemainingSP != 250 {
		t.Fatal("PK changed ordinary page")
	}
	t.Setenv(skillRefundRequireWaterEnv, "1")
	if err := r.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: "31", Slots: map[string]repo.ItemStack{"0:5": {ItemID: forgetRiverWaterItemID, Count: 1}}}); err != nil {
		t.Fatal(err)
	}
	if got, err := steelBuy(t, pk, opts, 35, -1); err != nil || !got.ConsumedRefundItem || got.Points.RemainingSP != 270 {
		t.Fatalf("water %+v %v", got, err)
	}
	for _, view := range []repo.Group{pk, r} {
		o, err := NewOwner(view, opts)
		if err != nil {
			t.Fatal(err)
		}
		got, err := o.ApplyReset(ctx, NewResetCommand(alignedRequest("acc-skill", 31), SkillInitRequest{}))
		if err != nil || got.Points != *opts.PointBaseline || got.SkillCount != 0 {
			t.Fatalf("op491: %+v %v", got, err)
		}
	}
}

func TestSteelLegacyMixedLevelsRebuildCapAndRefund(t *testing.T) {
	ctx := context.Background()
	r, opts := steelFixture(t, 90, 1)
	steelUnlock(t, r)
	row, _, _ := r.Skill.Load(ctx, "31")
	row.Skills = map[int64]repo.SkillState{31: {Level: 2, Enabled: true}}
	row.Points.RemainingSP = 250
	if err := r.Skill.Save(ctx, row); err != nil {
		t.Fatal(err)
	}
	if got, err := steelBuy(t, r, opts, 31, 2); err != nil || got.Points.RemainingSP != 150 {
		t.Fatalf("mixed %+v %v", got, err)
	}
	row, _, _ = r.Skill.Load(ctx, "31")
	if row.Skills[31].SteelPaidFrom != 3 {
		t.Fatal(row.Skills)
	}
	rebuilt, err := synchronizePointLedger(repo.SkillPointState{}, opts.PointBaseline, 90, opts.Catalog, 0, opts.InitialLevels, row.Skills)
	if err != nil || rebuilt != row.Points {
		t.Fatalf("rebuild %+v %v", rebuilt, err)
	}
	if got, err := steelBuy(t, r, opts, 31, -1); err != nil || got.Points.RemainingSP != 200 {
		t.Fatalf("new price %+v %v", got, err)
	}
	scene, err := skill.NewSceneOwner(r)
	if err != nil {
		t.Fatal(err)
	}
	repaired, _, err := scene.RepairLevelCaps(ctx, opts.Catalog, skill.LevelCapRepairCommand{CharacterID: "31", GrowType: 1, CharacterLevel: 27})
	if err != nil || repaired.Skills[31].Level != 2 || repaired.Skills[31].SteelPaidFrom != 0 || repaired.Points.RemainingSP != 250 {
		t.Fatalf("repair %+v %v", repaired, err)
	}
	if got, err := steelBuy(t, r, opts, 31, -1); err != nil || got.Points.RemainingSP != 275 {
		t.Fatalf("old price %+v %v", got, err)
	}
	owner, _ := NewOwner(r, opts)
	if got, err := owner.ApplyReset(ctx, NewResetCommand(alignedRequest("acc-skill", 31), SkillInitRequest{})); err != nil || got.Points.RemainingSP != 300 {
		t.Fatalf("legacy reset %+v %v", got, err)
	}
}

func TestSteelNativeAndContractThresholds(t *testing.T) {
	for _, grow := range []int{0x23, 2} {
		r, opts := steelFixture(t, 25, grow)
		if got, err := steelBuy(t, r, opts, 31, 1); err != nil || got.Points.RemainingSP != 275 {
			t.Fatalf("native %x %+v %v", grow, got, err)
		}
	}
	for _, level := range []int{23, 24, 28, 29} {
		r, opts := steelFixture(t, level, 1)
		steelUnlock(t, r)
		if level < 25 {
			if err := r.Account.Save(context.Background(), repo.AccountRecord{AccountID: "acc-skill", Metadata: map[string]string{"premium_expire_27": strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)}}); err != nil {
				t.Fatal(err)
			}
		}
		_, err := steelBuy(t, r, opts, 31, 1)
		if level == 23 || level == 28 {
			if !errors.Is(err, ErrSkillLevel) {
				t.Fatalf("level %d accepted: %v", level, err)
			}
		} else if err != nil {
			t.Fatalf("level %d rejected: %v", level, err)
		}
	}
}

func TestSteelLoginAndPKCopyLegacySpend(t *testing.T) {
	ctx := context.Background()
	r, opts := steelFixture(t, 90, 1)
	row, _, _ := r.Skill.Load(ctx, "31")
	row.Skills = map[int64]repo.SkillState{31: {Level: 2, Enabled: true}}
	row.Layouts = map[int]repo.SkillLayout{0: {3: 31}}
	row.Points.RemainingSP = 250
	row.Points.SyncedLevel = 89
	if err := r.Skill.Save(ctx, row); err != nil {
		t.Fatal(err)
	}
	scene, err := skill.NewSceneOwner(r)
	if err != nil {
		t.Fatal(err)
	}
	live, _, err := scene.SyncPoints(ctx, skill.SyncPointsCommand{CharacterID: "31", Target: *opts.PointBaseline})
	if err != nil || live.Points.RemainingSP != 250 || live.Skills[31].Level != 2 || live.Layouts[0][3] != 31 {
		t.Fatalf("login %+v %v", live, err)
	}
	pk, err := PreparePVPSkills(ctx, r, "acc-skill", "31")
	if err != nil || pk.Points.RemainingSP != 250 || pk.Trees.Other.Points.RemainingSP != 250 || pk.Skills[31].SteelPaidFrom != 0 || pk.Skills[31].Level != 2 || pk.Layouts[0][3] != 31 {
		t.Fatalf("PK copy %+v %v", pk, err)
	}
	for _, grow := range []int{1, 0x11, 0x21} {
		def, _ := opts.Catalog.Find(0, 31)
		if !def.IsSteelLearningForGrowType(grow) || def.MaxLearnableLevel(grow, 28) != 0 || def.MaxLearnableLevel(grow, 31) != 2 {
			t.Fatalf("branch %x", grow)
		}
	}
	def, _ := opts.Catalog.Find(0, 31)
	def.SteelLearning.SPPercent = 135
	if got := def.PaidLevelCost(0, 1); got != 33 {
		t.Fatalf("float32 truncate = %d", got)
	}
	def.SteelLearning.SPPercent = 0
	if got := def.PaidLevelCost(0, 1); got != 1 {
		t.Fatalf("minimum = %d", got)
	}
}
