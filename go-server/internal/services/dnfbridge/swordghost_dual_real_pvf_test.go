package dnfbridge

import (
	"context"
	"fmt"
	"log/slog"
	"longheng.io/server/internal/modules/dnf/profession"
	"longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	"os"
	"reflect"
	"testing"
	"time"
)

// Pair DNFBRIDGE_REAL_PVF_SMOKE with DNF_SWORD_GHOST_EXPECT=0 or 1. Neither
// archive is shipped in the repository; both expectations use the same tests.
func realSwordGhostExpectation(t *testing.T) bool {
	t.Helper()
	value := os.Getenv("DNF_SWORD_GHOST_EXPECT")
	if os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE") == "" || value == "" {
		t.Skip("set real PVF and DNF_SWORD_GHOST_EXPECT=0|1")
	}
	if value != "0" && value != "1" {
		t.Fatal("DNF_SWORD_GHOST_EXPECT must be 0 or 1")
	}
	return value == "1"
}

func TestRealPVFSwordGhostCapabilityAndChains(t *testing.T) {
	ctx := context.Background()
	want := realSwordGhostExpectation(t)
	s := New(nil)
	s.options.pvfPath = os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	s.options.lowMemory = true
	s.options.mapDefinitionCache = true
	s.options.currentClientVersion = "official-24.9"
	s.logger = slog.New(slog.NewJSONHandler(os.Stdout, nil))
	s.packetLogDisabled.Store(true)
	stages := []struct {
		name string
		run  func(context.Context) error
	}{
		{"initial equipment", s.preloadInitialEquipmentIndex}, {"item catalog", s.preloadPVFItemCatalog},
		{"skill", s.preloadSkillCatalog}, {"profession", s.preloadProfessionProfiles}, {"quest", s.preloadQuestCatalog},
	}
	results := []map[string]any{}
	for _, stage := range stages {
		start := time.Now()
		err := stage.run(ctx)
		row := map[string]any{"stage": stage.name, "passed": err == nil, "seconds": time.Since(start).Seconds()}
		if err != nil {
			row["error"] = err.Error()
			t.Errorf("startup %s: %v", stage.name, err)
		}
		results = append(results, row)
		t.Logf("startup stage=%s passed=%t seconds=%.3f error=%v", stage.name, err == nil, time.Since(start).Seconds(), err)
		s.releaseStartupPVFStageCaches()
	}
	state := map[string]any{"expected_sword_ghost_enabled": want, "stages": results}
	if s.skillCatalog != nil {
		state["skills"] = s.skillCatalog.Snapshot()
		state["skill_capability"] = s.skillCatalog.SwordGhostEnabled()
	}
	if s.professionProfiles != nil {
		state["profiles"] = s.professionProfiles.Snapshot()
		state["profile_capability"] = s.professionProfiles.SwordGhostEnabled()
	}
	if s.questCatalog != nil {
		state["quests"] = s.questCatalog.Snapshot()
		state["quest_capability"] = s.questCatalog.SwordGhostEnabled()
	}
	t.Logf("catalog state: %+v", state)
	if s.skillCatalog == nil || s.professionProfiles == nil || s.questCatalog == nil {
		t.Fatal("required catalog failed; see startup JSON")
	}
	for name, got := range map[string]bool{"skill": s.skillCatalog.SwordGhostEnabled(), "profession": s.professionProfiles.SwordGhostEnabled(), "quest": s.questCatalog.SwordGhostEnabled()} {
		if got != want {
			t.Errorf("%s capability=%t want=%t", name, got, want)
		}
	}
	s.releaseStartupPVFReadCaches()
	t.Run("branch_and_free_grants", func(t *testing.T) {
		for b := byte(1); b <= 4; b++ {
			if _, err := s.professionProfiles.PlanTransition(0, 0, profession.Request{Kind: profession.KindClassChange, ChainType: 1, GrowNumber: b}); err != nil {
				t.Errorf("old branch %d: %v", b, err)
			}
		}
		transition, err := s.professionProfiles.PlanTransition(0, 0, profession.Request{Kind: profession.KindClassChange, ChainType: 1, GrowNumber: 5})
		if !want {
			if err == nil {
				t.Error("Pack A accepted fifth branch")
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			if transition.NewGrowType != 5 {
				t.Fatal(transition)
			}
			for _, v := range []struct{ current, target byte }{{5, 1}, {0x15, 2}} {
				if _, err = s.professionProfiles.PlanTransition(0, v.current, profession.Request{Kind: profession.KindAwakening, ChainType: 2, GrowNumber: v.target}); err != nil {
					t.Errorf("awakening %d: %v", v.target, err)
				}
			}
		}
		r := memory.NewMemoryGroup()
		before := repo.SkillRecord{CharacterID: "19", Skills: map[int64]repo.SkillState{46: {Level: 1, Enabled: true}}, Points: repo.SkillPointState{TotalSP: 100, RemainingSP: 30}, Layouts: map[int]repo.SkillLayout{0: {0: 46}}}
		if err = r.Skill.Save(ctx, before); err != nil {
			t.Fatal(err)
		}
		ch := repo.CharacterRecord{CharacterID: "19", AccountID: "audit", Job: "0", Level: 90, Stats: map[string]int64{"grow_type": 0x25}}
		after, err := s.repairCurrentSwordGhostFreeGrants(ctx, r, ch, 0, before)
		if err != nil {
			t.Fatal(err)
		}
		if !want && !reflect.DeepEqual(after, before) {
			t.Error("Pack A free grant hook mutated skills")
		}
		if want {
			count := 0
			for id := int64(281); id <= 317; id++ {
				if after.Skills[id].Level > 0 {
					count++
				}
			}
			if count == 0 {
				t.Error("no sword ghost free grants")
			}
			t.Logf("sword free skills=%d", count)
		}
		if after.Points != before.Points || !reflect.DeepEqual(after.Layouts, before.Layouts) {
			t.Error("free grants changed points/layout")
		}
		replay, err := s.repairCurrentSwordGhostFreeGrants(ctx, r, ch, 0, after)
		if err != nil || !reflect.DeepEqual(after, replay) {
			t.Errorf("free grant replay: %v", err)
		}
		ids := []int{}
		for id := uint16(281); id <= 317; id++ {
			if _, ok := s.skillCatalog.Find(0, id); ok {
				ids = append(ids, int(id))
			}
		}
		t.Logf("job0 IDs281-317=%v", ids)
		if !want && len(ids) != 0 {
			t.Error("Pack A has sword ghost skills")
		}
		if want && len(ids) != 37 {
			t.Errorf("Pack B sword skills=%d want37", len(ids))
		}
	})
	t.Run("forest_and_awakening", func(t *testing.T) {
		r := repo.QuestRecord{CharacterID: "19", States: map[int64]repo.QuestState{3153: {Status: "completed"}, 3155: {Status: "completed"}, 3427: {Status: "completed"}}}
		ch := quest.CharacterEligibility{Level: 90, Job: 0}
		for _, id := range []int64{7803, 7807, 7810, 7814} {
			decision, err := s.questCatalog.DecideAccept(ch, r, id)
			t.Logf("old forest=%d decision=%v err=%v", id, decision, err)
			if want && err == nil {
				t.Errorf("enabled legacy forest %d offered", id)
			}
			if !want && err != nil {
				t.Errorf("disabled legacy forest %d rejected: %v", id, err)
			}
		}
		for _, id := range []int64{6931, 6932, 6933, 6934, 7104} {
			decision, err := s.questCatalog.DecideAccept(ch, r, id)
			t.Logf("new forest=%d decision=%v err=%v", id, decision, err)
			if want && err != nil {
				t.Errorf("new forest %d rejected: %v", id, err)
			}
			if !want && err == nil {
				t.Errorf("disabled new forest %d accepted", id)
			}
		}
		if want {
			r.States[3356] = repo.QuestState{Status: "completed"}
			r.States[3367] = repo.QuestState{Status: "completed"}
			ch.GrowType = 5
			if _, err := s.questCatalog.DecideAccept(ch, r, 7102); err != nil {
				t.Errorf("new awakening: %v", err)
			}
			if _, err := s.questCatalog.DecideAccept(ch, r, 5153); err == nil {
				t.Error("duplicate old awakening offered")
			}
		}
	})
	t.Run("practice", func(t *testing.T) {
		for _, id := range []int64{2672, 2673, 2674, 2676, 2677, 2678} {
			t.Run(fmt.Sprint(id), func(t *testing.T) {
				d, ok := s.questCatalog.Find(id)
				if !ok {
					t.Fatalf("missing quest %d", id)
				}
				if len(d.IntData) != 4 {
					t.Fatalf("unexpected conditions %v", d.IntData)
				}
				initial := d.IntData[0] | d.IntData[1]<<9 | d.IntData[2]<<18
				if initial != 1 {
					initial &^= 1
				}
				r := memory.NewMemoryGroup()
				ch := repo.CharacterRecord{CharacterID: "19", AccountID: "audit", Job: "0", Level: 90, Stats: map[string]int64{"grow_type": 0x25}}
				if err := r.Character.Save(ctx, ch); err != nil {
					t.Fatal(err)
				}
				before := repo.QuestRecord{CharacterID: "19", States: map[int64]repo.QuestState{id: {Status: "active", ProgressValue: initial, Extra: map[string]string{"pvf_path": d.Path}}}}
				if err := r.Quest.Save(ctx, before); err != nil {
					t.Fatal(err)
				}
				owner, err := quest.NewOwner(r)
				if err != nil {
					t.Fatal(err)
				}
				items, err := s.currentPVFItemCatalog()
				if err != nil {
					t.Fatal(err)
				}
				got, err := owner.ApplySwordGhostPVPPractice(ctx, s.questCatalog, "audit", "19", time.Now(), currentQuestFinishItemAllocator(items))
				if err != nil {
					t.Fatal(err)
				}
				after, _, err := r.Quest.Load(ctx, "19")
				if err != nil {
					t.Fatal(err)
				}
				if want && (len(got.Ready) != 1 || after.States[id].ProgressValue != 0) {
					t.Errorf("practice failed: %+v", got)
				}
				if !want && (len(got.Ready) != 0 || !reflect.DeepEqual(before, after)) {
					t.Error("Pack A practice hook changed state")
				}
				replay, err := owner.ApplySwordGhostPVPPractice(ctx, s.questCatalog, "audit", "19", time.Now(), currentQuestFinishItemAllocator(items))
				if err != nil || len(replay.Ready) != 0 || replay.Book.Granted {
					t.Errorf("practice replay: %+v %v", replay, err)
				}
			})
		}
	})
}
