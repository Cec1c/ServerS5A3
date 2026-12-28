package dnfbridge

import (
	"context"
	"fmt"
	pvf "longheng.io/server/internal/modules/dnf/pvf"
	quest "longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
	platformpvf "longheng.io/server/internal/platform/pvf"
	"os"
	"testing"
)

func TestRealPVFPVPTrainingInitialGoals(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("需要指定本机真实PVF")
	}
	archive, err := platformpvf.LoadArchive(platformpvf.Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	source := questListTestSource{}
	list := ""
	chains := []struct {
		name  string
		first int64
		last  int64
	}{
		{"tookuk", 2670, 2674},
		{"poonwoona", 2675, 2678},
	}
	for _, chain := range chains {
		for id := chain.first; id <= chain.last; id++ {
			p := fmt.Sprintf("pvp/pvp_%s_%02d.qst", chain.name, id-chain.first+1)
			list += fmt.Sprintf("%d `%s`\n", id, p)
			source["n_quest/"+p], err = archive.ReadText("n_quest/" + p)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	source[quest.DefaultList] = list
	index, err := pvf.Build(context.Background(), source, pvf.BuildOptions{Lists: []string{quest.DefaultList}})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := quest.Load(context.Background(), index)
	if err != nil {
		t.Fatal(err)
	}
	for id := int64(2670); id <= 2678; id++ {
		d, ok := catalog.Find(id)
		if !ok || (d.PVPPrivateExpose == 1) != (id >= 2675) {
			t.Fatalf("训练任务%d的专用标记=%d", id, d.PVPPrivateExpose)
		}
	}
	for id, want := range map[int64]uint32{2672: 0x40201, 2673: 1, 2674: 0x40201, 2676: 0x40201, 2677: 1, 2678: 0x40201} {
		states := map[int64]repo.QuestState{}
		first := chains[0].first
		if id >= chains[1].first {
			first = chains[1].first
		}
		for prev := first; prev < id; prev++ {
			states[prev] = repo.QuestState{Status: "completed"}
		}
		plan, err := catalog.PlanAccept(quest.CharacterEligibility{Level: 90, Job: 0, GrowType: 37, PVPPrivate: first == 2675}, repo.QuestRecord{States: states}, id)
		if err != nil || plan.InitTrigger != want {
			t.Fatalf("真实PVF训练%d：初始值%d，期望%d，错误%v", id, plan.InitTrigger, want, err)
		}
	}
}
