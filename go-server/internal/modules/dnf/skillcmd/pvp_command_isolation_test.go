package skillcmd

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

func TestPVPRequestedPageSurvivesReturneeProgression(t *testing.T) {
	ctx := context.Background()
	base := seededSkillOwnerRepositories(t, ctx)
	c, _, _ := base.Character.Load(ctx, "31")
	c.Stats["is_return_user"] = 1
	c.Stats["seria_returnee_active_until"] = time.Now().Add(time.Hour).Unix()
	if err := base.Character.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	original, _, _ := base.Skill.Load(ctx, "31")
	if _, err := PreparePVPSkills(ctx, base, c.AccountID, "31"); err != nil {
		t.Fatal(err)
	}
	owner, err := NewOwner(PVPRepositories(base, c.AccountID, "31", 1), OwnerOptions{Catalog: skillRuleCatalog(t), InitialLevels: map[uint16]int{46: 1}, PointBaseline: &original.Points})
	if err != nil {
		t.Fatal(err)
	}
	_, err = owner.ApplyBuy(ctx, NewBuyCommand(alignedRequest(c.AccountID, 31), BuySkillRequest{RawSkillTree: 1, Count: 1, Entries: []BuySkillEntry{{SkillID: 46, LevelDelta: 2}}}))
	if err != nil {
		t.Fatal(err)
	}
	pk, err := PreparePVPSkills(ctx, base, c.AccountID, "31")
	zero, _ := repo.SkillTree(pk, 0)
	one, _ := repo.SkillTree(pk, 1)
	pve, _, _ := base.Skill.Load(ctx, "31")
	if err != nil || one.Skills[46].Level != 3 || one.Points.RemainingSP != 60 || zero.Skills[46].Level != 1 || zero.Points.RemainingSP != 100 || !reflect.DeepEqual(pve, original) {
		t.Fatalf("wrong progression: %+v %v", pk, err)
	}
}

func TestPVPOnlySteelCommandDoesNotWriteOrdinaryOrBypass355(t *testing.T) {
	ctx := context.Background()
	base, opts := steelFixture(t, 90, 0x21)
	pk := PVPRepositories(base, "acc-skill", "31")
	if _, err := PreparePVPSkills(ctx, base, "acc-skill", "31"); err != nil {
		t.Fatal(err)
	}
	owner, err := NewOwner(pk)
	if err != nil {
		t.Fatal(err)
	}
	cmd := NewSkillCommand(alignedRequest("acc-skill", 31), SkillCommandRequest{DeclaredCount: 1, Records: []SkillCommandRecord{{SkillID: 35, CommandBytes: []byte{3, 4}}}})
	if _, err = steelBuy(t, pk, opts, 35, 1); !errors.Is(err, ErrSteelQuestRequired) {
		t.Fatalf("gate: %v", err)
	}
	if _, err = owner.ApplySkillCommands(ctx, cmd); !errors.Is(err, ErrSkillCommandUnlearned) {
		t.Fatalf("unlearned: %v", err)
	}
	steelUnlock(t, base)
	if _, err = steelBuy(t, pk, opts, 35, 1); err != nil {
		t.Fatal(err)
	}
	if _, err = owner.ApplySkillCommands(ctx, cmd); err != nil {
		t.Fatal(err)
	}
	got, found, err := LoadSkillCommands(ctx, DojoRepositories(base, "acc-skill", "31"), "31")
	if err != nil || !found || !reflect.DeepEqual(got.Trees[0][35], []byte{3, 4}) {
		t.Fatalf("dojo reload: %+v %v", got, err)
	}
	record, err := PreparePVPSkills(ctx, base, "acc-skill", "31")
	if err != nil || record.Skills[35].SteelPaidFrom != 1 {
		t.Fatalf("steel price changed: %+v %v", record, err)
	}
	if _, found, err := LoadSkillCommands(ctx, base, "31"); err != nil || found {
		t.Fatalf("ordinary commands changed: %t %v", found, err)
	}
}

func TestCommandSettingsScopeAndTransactionRollback(t *testing.T) {
	ctx := context.Background()
	base := seededSkillOwnerRepositories(t, ctx)
	pk := PVPRepositories(base, "acc-skill", "31")
	abort := errors.New("abort")
	err := pk.CharacterSettlement.WithinCharacterSettlement(ctx, "31", func(tx repo.Group) error {
		for _, scope := range []string{SkillCommandScope("31"), "character:31:pvp_skill_option_v1", "character:31:character_option"} {
			if err := repo.SaveSettingsFields(ctx, tx.Settings, repo.SettingsRecord{Scope: scope, Values: map[string]string{"command_46": "01"}}, repo.SettingsFieldValues); err != nil {
				return err
			}
		}
		for _, scope := range []string{SkillCommandScope("32"), "character:31:character_option_extra", "character:32:pvp_skill_option_v1"} {
			if _, _, err := tx.Settings.Load(ctx, scope); err == nil {
				t.Fatalf("unexpected scope %s", scope)
			}
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	for _, scope := range []string{SkillCommandScope("31"), PVPSkillCommandScope("31"), "character:31:pvp_skill_option_v1", "character:31:character_option"} {
		if _, found, err := base.Settings.Load(ctx, scope); err != nil || found {
			t.Fatalf("rollback %s: found=%t err=%v", scope, found, err)
		}
	}
}
