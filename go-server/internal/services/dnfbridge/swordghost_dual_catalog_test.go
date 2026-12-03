package dnfbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"testing"

	"longheng.io/server/internal/modules/dnf/profession"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	"longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	"longheng.io/server/internal/modules/dnf/skill"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

// Text fixtures exercise the production loaders without shipping either import package.
func swordGhostBridgeCatalogs(t *testing.T, enabled bool) *Service {
	t.Helper()
	source := initialEquipmentMemSource{
		dnfpvf.CharacterList: "0 `male.chr`\n",
		"character/male.chr": "[initial value]\n[skill]\n1 1\n[/skill]\n[growtype 1]\n[growtype 2]\n[growtype 3]\n[growtype 4]\n[growtype 5]\n",
		skill.DefaultList:    "1 `base.skl`\n281 `grant.skl`\n282 `awake.skl`\n283 `move.skl`\n305 `mastery.skl`\n",
		"skill/base.skl":     "[name]\n`base`\n[maximum level]\n20\n",
		"skill/grant.skl":    "[name]\n`grant`\n[maximum level]\n20\n[required level range]\n2\n",
		"skill/awake.skl":    "[name]\n`awake`\n[maximum level]\n20\n",
		"skill/move.skl":     "[name]\n`move`\n[maximum level]\n20\n",
		"skill/mastery.skl":  "[name]\n`mastery`\n[maximum level]\n20\n",
		quest.DefaultList:    "3145 `story.qst`\n",
		"n_quest/story.qst":  "[grade]\n`[epic]`\n[type]\n`[meet npc]`\n[level]\n1 99\n[job]\n`[all]`\n",
	}
	if enabled {
		source["character/male.chr"] += "[growtype 6]\n[skill]\n305 1 281 1 282 1 283 1\n[/skill]\n[awakening 1]\n[awakening skill]\n282 1\n[/awakening skill]\n"
	}
	s := &Service{}
	catalog, err := s.loadSkillCatalog(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	s.professionProfiles, err = profession.LoadProfiles(context.Background(), source, catalog)
	if err != nil {
		t.Fatal(err)
	}
	index, err := dnfpvf.Build(context.Background(), source, dnfpvf.BuildOptions{Lists: []string{quest.DefaultList, dnfpvf.CharacterList}})
	if err != nil {
		t.Fatal(err)
	}
	s.questCatalog, err = quest.Load(context.Background(), index)
	if err != nil {
		t.Fatal(err)
	}
	if catalog.SwordGhostEnabled() != enabled || s.professionProfiles.SwordGhostEnabled() != enabled || s.questCatalog.SwordGhostEnabled() != enabled {
		t.Fatal("runtime catalogs disagree")
	}
	// Resource data is already loaded above; this holder prevents filesystem IO.
	s.initialEquipmentArchive = &platformpvf.Archive{}
	return s
}

func TestSwordGhostDualCatalogFreeGrantHook(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			s := swordGhostBridgeCatalogs(t, enabled)
			ctx := context.Background()
			repos := memory.NewMemoryGroup()
			before := repo.SkillRecord{CharacterID: "1", Skills: map[int64]repo.SkillState{1: {Level: 4, Enabled: true}}, Points: repo.SkillPointState{TotalSP: 100, RemainingSP: 30}, Layouts: map[int]repo.SkillLayout{0: {2: 1}}}
			if err := repos.Skill.Save(ctx, before); err != nil {
				t.Fatal(err)
			}
			character := repo.CharacterRecord{CharacterID: "1", Job: "0", Level: 50, Stats: map[string]int64{"grow_type": 0x15}}
			got, err := s.repairCurrentSwordGhostFreeGrants(ctx, repos, character, 0, before)
			if err != nil {
				t.Fatal(err)
			}
			stored, _, err := repos.Skill.Load(ctx, "1")
			if err != nil {
				t.Fatal(err)
			}
			if !enabled {
				if !reflect.DeepEqual(got, before) || !reflect.DeepEqual(stored, before) {
					t.Fatal("disabled hook changed record")
				}
				return
			}
			if got.Skills[281].Level != 1 || got.Skills[282].Level != 1 || got.Skills[1].Level != 4 || got.Points != before.Points || !reflect.DeepEqual(got.Layouts, before.Layouts) || !reflect.DeepEqual(got, stored) {
				t.Fatalf("wrong grants or unrelated mutation: %+v", got)
			}
			replayed, err := s.repairCurrentSwordGhostFreeGrants(ctx, repos, character, 0, got)
			if err != nil || !reflect.DeepEqual(replayed, got) {
				t.Fatalf("repair not idempotent: %v", err)
			}
			for job := byte(0); job < 18; job++ {
				for branch := int64(0); branch < 5; branch++ {
					character.Stats["grow_type"] = branch
					untouched, err := s.repairCurrentSwordGhostFreeGrants(ctx, repo.Group{}, character, job, before)
					if err != nil || !reflect.DeepEqual(untouched, before) {
						t.Fatalf("changed other job=%d branch=%d", job, branch)
					}
				}
			}
		})
	}
}

func TestSwordGhostStartupCapabilityLogWithoutPacketLog(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			s := swordGhostBridgeCatalogs(t, enabled)
			var output bytes.Buffer
			s.logger = slog.New(slog.NewJSONHandler(&output, nil))
			s.packetLogDisabled.Store(true)
			if err := s.preloadProfessionProfiles(context.Background()); err != nil {
				t.Fatal(err)
			}
			var event struct {
				Level   string `json:"level"`
				Enabled *bool  `json:"sword_ghost_enabled"`
			}
			if err := json.Unmarshal(output.Bytes(), &event); err != nil {
				t.Fatal(err)
			}
			if event.Level != "INFO" || event.Enabled == nil || *event.Enabled != enabled {
				t.Fatalf("missing startup capability: %s", output.String())
			}
		})
	}
}
