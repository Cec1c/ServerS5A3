package profession

import (
	"context"
	"fmt"
	"testing"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/skill"
)

func TestSwordGhostDualProfilesKeepExistingBranchesAndGrantAwakenings(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			source := profileSource{
				skill.DefaultList: "1 `base.skl`\n2 `first.skl`\n3 `awake.skl`\n281 `base.skl`\n282 `base.skl`\n283 `base.skl`\n305 `base.skl`\n",
				"skill/base.skl":  "[name]\n`base`\n",
				"skill/first.skl": "[name]\n`first`\n",
				"skill/awake.skl": "[name]\n`awake`\n",
			}
			for job := 0; job < 18; job++ {
				name := fmt.Sprintf("job%d.chr", job)
				source[DefaultCharacterList] += fmt.Sprintf("%d `%s`\n", job, name)
				text := "[initial value]\n[skill]\n1 1\n[/skill]\n"
				for section := 1; section <= 5; section++ {
					text += fmt.Sprintf("[growtype %d]\n", section)
				}
				if job == 0 && enabled {
					text += "[growtype 6]\n[skill]\n2 1 305 1 281 1 282 1 283 1\n[/skill]\n[awakening 1]\n[awakening skill]\n3 1\n[/awakening skill]\n"
				}
				source["character/"+name] = text
			}
			index, err := dnfpvf.Build(context.Background(), source, dnfpvf.BuildOptions{Lists: []string{skill.DefaultList, DefaultCharacterList}})
			if err != nil {
				t.Fatal(err)
			}
			catalog, err := skill.Load(context.Background(), index, skill.Options{})
			if err != nil {
				t.Fatal(err)
			}
			profiles, err := LoadProfiles(context.Background(), source, catalog)
			if err != nil {
				t.Fatal(err)
			}
			if profiles.SwordGhostEnabled() != enabled || catalog.SwordGhostEnabled() != enabled {
				t.Fatal("catalogs disagree about PVF branch")
			}
			for job := byte(0); job < 18; job++ {
				for branch := byte(1); branch <= 4; branch++ {
					transition, err := profiles.PlanTransition(job, 0, Request{Kind: KindClassChange, ChainType: 1, GrowNumber: branch})
					if err != nil || transition.NewGrowType != branch {
						t.Fatalf("old job=%d branch=%d changed: %+v %v", job, branch, transition, err)
					}
				}
			}
			transition, err := profiles.PlanTransition(0, 0, Request{Kind: KindClassChange, ChainType: 1, GrowNumber: 5})
			if !enabled {
				if err == nil {
					t.Fatal("missing branch accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			points := repo.SkillPointState{TotalSP: 100, RemainingSP: 70}
			record, err := profiles.ApplySkillTransition(catalog, 0, 50, transition, repo.SkillRecord{CharacterID: "1"}, points)
			if err != nil || record.Skills[1].Level != 1 || record.Skills[2].Level != 1 {
				t.Fatalf("class grants: %+v %v", record, err)
			}
			awakening, err := profiles.PlanTransition(0, 5, Request{Kind: KindAwakening, ChainType: 2, GrowNumber: 1})
			if err != nil || awakening.NewGrowType != 0x15 {
				t.Fatalf("awakening: %+v %v", awakening, err)
			}
			record, err = profiles.ApplySkillTransition(catalog, 0, 50, awakening, record, record.Points)
			if err != nil || record.Skills[3].Level != 1 || record.Skills[2].Level != 1 {
				t.Fatalf("awakening grants: %+v %v", record, err)
			}
		})
	}
}

func TestSwordGhostProfileCapabilityIgnoresCommentSections(t *testing.T) {
	for _, suffix := range []string{
		"// [growtype 6]\n",
		"// optional fifth branch: [growtype 6]\n",
		// Exact base grants of the legacy Asura section retained in Pack A.
		"[growtype 6]\n[skill]\n8 1 25 1 65 1 20 1 94 1 27 1 33 1 37 1 56 1 187 1\n[/skill]\n[awakening 1]\n",
	} {
		source := profileSource{
			skill.DefaultList:    "1 `base.skl`\n",
			"skill/base.skl":     "[name]\n`base`\n",
			DefaultCharacterList: "0 `male.chr`\n",
			"character/male.chr": "[initial value]\n[skill]\n1 1\n[/skill]\n[growtype 5]\n" + suffix,
		}
		index, err := dnfpvf.Build(context.Background(), source, dnfpvf.BuildOptions{Lists: []string{skill.DefaultList, DefaultCharacterList}})
		if err != nil {
			t.Fatal(err)
		}
		catalog, err := skill.Load(context.Background(), index, skill.Options{})
		if err != nil {
			t.Fatal(err)
		}
		profiles, err := LoadProfiles(context.Background(), source, catalog)
		if err != nil {
			t.Fatal(err)
		}
		if profiles.SwordGhostEnabled() || catalog.SwordGhostEnabled() {
			t.Fatalf("non-section enabled Sword Ghost: %q", suffix)
		}
		if _, err := profiles.PlanTransition(0, 0, Request{Kind: KindClassChange, ChainType: 1, GrowNumber: 5}); err == nil {
			t.Fatalf("unsupported fifth branch accepted: %q", suffix)
		}
		if _, err := profiles.PlanTransition(0, 5, Request{Kind: KindAwakening, ChainType: 2, GrowNumber: 1}); err == nil {
			t.Fatalf("unsupported fifth branch awakening accepted: %q", suffix)
		}
	}
}
