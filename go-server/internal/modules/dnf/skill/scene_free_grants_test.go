package skill

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestSceneFreeGrantsKeepsPurchasedLevelsPointsLayoutsAndCooldowns(t *testing.T) {
	ctx := context.Background()
	repos := dnfrepomemory.NewMemoryGroup()
	before := dnfrepo.SkillRecord{
		CharacterID: "17",
		Skills: map[int64]dnfrepo.SkillState{
			281: {Level: 1, Enabled: true}, 282: {Level: 12, Enabled: true}, 299: {Level: 2, Enabled: true},
		},
		Points:    dnfrepo.SkillPointState{TotalSP: 10460, RemainingSP: 8990, TotalTP: 36, RemainingTP: 18, SyncedLevel: 90},
		Layouts:   map[int]dnfrepo.SkillLayout{0: {3: 282, 17: 299}},
		Cooldowns: map[int64]time.Time{299: time.Unix(12345, 0).UTC()},
	}
	if err := repos.Skill.Save(ctx, before); err != nil {
		t.Fatal(err)
	}
	owner, err := NewSceneOwner(repos)
	if err != nil {
		t.Fatal(err)
	}
	after, changed, err := owner.EnsureFreeGrants(ctx, before, EnsureFreeGrantsCommand{CharacterID: "17", Grants: map[uint16]int{281: 1, 282: 1, 283: 1, 305: 1}})
	if err != nil || !changed {
		t.Fatalf("changed=%t error=%v", changed, err)
	}
	if after.Skills[282].Level != 12 || after.Skills[299].Level != 2 || after.Skills[283].Level != 1 || after.Skills[305].Level != 1 {
		t.Fatalf("skills=%v", after.Skills)
	}
	if after.Points != before.Points || !reflect.DeepEqual(after.Layouts, before.Layouts) || !reflect.DeepEqual(after.Cooldowns, before.Cooldowns) {
		t.Fatalf("未保持点数/栏位/冷却：before=%+v after=%+v", before, after)
	}
	if len(before.Skills) != 3 {
		t.Fatal("调用方输入被修改")
	}
}

func TestSceneFreeGrantsIsIdempotentAndKeepsUpdatedAt(t *testing.T) {
	ctx := context.Background()
	stamp := time.Unix(20000, 0).UTC()
	for _, expanded := range []bool{false, true} {
		repos := dnfrepomemory.NewMemoryGroup()
		before := dnfrepo.SkillRecord{
			CharacterID: "17",
			Skills:      map[int64]dnfrepo.SkillState{281: {Level: 1, Enabled: true}},
			Trees: dnfrepo.SkillTreeState{Expanded: expanded, Other: dnfrepo.SkillProfile{
				Skills: map[int64]dnfrepo.SkillState{281: {Level: 2, Enabled: true}},
			}},
			UpdatedAt: stamp,
		}
		txn := &countingFreeGrantTransactions{CharacterSkillUnitOfWork: repos.CharacterSkills}
		repos.CharacterSkills = txn
		owner, err := NewSceneOwner(repos)
		if err != nil {
			t.Fatal(err)
		}
		after, changed, err := owner.EnsureFreeGrants(ctx, before, EnsureFreeGrantsCommand{CharacterID: "17", Grants: map[uint16]int{281: 1}, UpdatedAt: time.Unix(30000, 0).UTC()})
		if err != nil || changed || !reflect.DeepEqual(after, before) || txn.calls != 0 {
			t.Fatalf("expanded=%t changed=%t transactions=%d after=%+v error=%v", expanded, changed, txn.calls, after, err)
		}
	}
}

type countingFreeGrantTransactions struct {
	dnfrepo.CharacterSkillUnitOfWork
	calls int
}

func (c *countingFreeGrantTransactions) WithinCharacterSkill(ctx context.Context, characterID string, apply func(dnfrepo.SkillRepository) error) error {
	c.calls++
	return c.CharacterSkillUnitOfWork.WithinCharacterSkill(ctx, characterID, apply)
}

func TestSceneFreeGrantsRepairsBothOwnedSkillPages(t *testing.T) {
	ctx := context.Background()
	repos := dnfrepomemory.NewMemoryGroup()
	before := dnfrepo.SkillRecord{CharacterID: "17", Skills: map[int64]dnfrepo.SkillState{281: {Level: 1, Enabled: true}, 282: {Level: 1, Enabled: true}, 305: {Level: 1, Enabled: true}}, Trees: dnfrepo.SkillTreeState{Expanded: true, Active: 1, Other: dnfrepo.SkillProfile{Skills: map[int64]dnfrepo.SkillState{282: {Level: 20, Enabled: true}, 305: {Level: 2}}, Points: dnfrepo.SkillPointState{TotalSP: 5000, RemainingSP: 4000, SyncedLevel: 90}}}, Layouts: map[int]dnfrepo.SkillLayout{0: {2: 282}, 1: {1: 281}}}
	if err := repos.Skill.Save(ctx, before); err != nil {
		t.Fatal(err)
	}
	owner, _ := NewSceneOwner(repos)
	after, changed, err := owner.EnsureFreeGrants(ctx, before, EnsureFreeGrantsCommand{CharacterID: "17", Grants: map[uint16]int{281: 1, 282: 1, 305: 1}})
	if err != nil || !changed || !reflect.DeepEqual(after.Skills, before.Skills) ||
		after.Trees.Other.Skills[281] != (dnfrepo.SkillState{Level: 1, Enabled: true}) ||
		after.Trees.Other.Skills[282] != before.Trees.Other.Skills[282] ||
		after.Trees.Other.Skills[305] != (dnfrepo.SkillState{Level: 2, Enabled: true}) {
		t.Fatalf("after=%+v changed=%t error=%v", after, changed, err)
	}
	if after.Trees.Active != 1 || after.Trees.Other.Points != before.Trees.Other.Points || !reflect.DeepEqual(after.Layouts, before.Layouts) {
		t.Fatal("技能页、点数或布局被重置")
	}
}

func TestSceneFreeGrantsCancelledAndInvalidCommandsDoNotWrite(t *testing.T) {
	ctx := context.Background()
	repos := dnfrepomemory.NewMemoryGroup()
	before := dnfrepo.SkillRecord{CharacterID: "17", Skills: map[int64]dnfrepo.SkillState{281: {Level: 1, Enabled: true}}}
	if err := repos.Skill.Save(ctx, before); err != nil {
		t.Fatal(err)
	}
	owner, _ := NewSceneOwner(repos)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := owner.EnsureFreeGrants(cancelled, before, EnsureFreeGrantsCommand{CharacterID: "17", Grants: map[uint16]int{305: 1}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
	if _, _, err := owner.EnsureFreeGrants(ctx, before, EnsureFreeGrantsCommand{CharacterID: "17", Grants: map[uint16]int{0: 1}}); err == nil {
		t.Fatal("零技能ID没有拒绝")
	}
	after, _, err := repos.Skill.Load(ctx, "17")
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("出现写入：%+v %v", after, err)
	}
}
