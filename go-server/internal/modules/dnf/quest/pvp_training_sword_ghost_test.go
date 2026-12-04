package quest

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestPVPTrainingSwordGhostPracticeAdvancesEachActiveStage(t *testing.T) {
	ctx := context.Background()
	catalog := trainingRewardCatalog(t)
	catalog.swordGhostEnabled = true
	for _, d := range []Definition{
		{ID: 2672, Path: "n_quest/pvp/pvp_tookuk_03.qst", IntData: []int64{1, 1, 1, 0}},
		{ID: 2673, Path: "n_quest/pvp/pvp_tookuk_04.qst", IntData: []int64{1, 0, 0, 2}},
		{ID: 2676, Path: "n_quest/pvp/pvp_poonwoona_02.qst", IntData: []int64{1, 1, 1, 0}},
		{ID: 2677, Path: "n_quest/pvp/pvp_poonwoona_03.qst", IntData: []int64{1, 0, 0, 2}},
		{ID: 2678, Path: "n_quest/pvp/pvp_poonwoona_04.qst", IntData: []int64{1, 1, 1, 0}},
	} {
		d.Type = "custom multi condition"
		catalog.byID[d.ID] = d
	}
	for _, tc := range []struct {
		name, job string
		grow      int64
		phases    []int64
		setup     bool
		want      []int64
	}{
		{"两条首段", "0", 5, []int64{2672, 2676}, true, []int64{2672, 2676}},
		{"两条中段", "0", 21, []int64{2673, 2677}, false, []int64{2673, 2677}},
		{"两条末段", "0", 37, []int64{2674, 2678}, true, []int64{2674, 2678}},
		{"尚未自动加点", "0", 37, []int64{2672, 2676}, false, nil},
		{"其他男鬼", "0", 36, []int64{2672, 2676}, true, nil},
		{"其他职业同分支编号", "1", 37, []int64{2672, 2676}, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := memory.NewMemoryGroup()
			character := repo.CharacterRecord{CharacterID: "18", AccountID: "owner", Job: tc.job, Stats: map[string]int64{"grow_type": tc.grow}}
			if err := r.Character.Save(ctx, character); err != nil {
				t.Fatal(err)
			}
			q := repo.QuestRecord{
				CharacterID: "18",
				States:      map[int64]repo.QuestState{2671: {Status: "completed"}},
				Progress:    make(map[int64]repo.QuestState),
			}
			for i, id := range tc.phases {
				d := catalog.byID[id]
				initial, _ := pvpTrainingInitialTrigger(d)
				if tc.setup && initial != 1 {
					initial = decrementPackedTriggerChannel(initial, 0)
				}
				group := q.States
				if i == 1 {
					group = q.Progress
				}
				group[id] = repo.QuestState{Status: "active", ProgressValue: int64(initial), Extra: map[string]string{"pvf_path": d.Path}}
			}
			if err := r.Quest.Save(ctx, q); err != nil {
				t.Fatal(err)
			}
			owner, err := NewOwner(r)
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(tc.want, int64(2674)) {
				// 末步无法领秘籍时，两条进度都须保留，下一次返场可重试。
				_, err := owner.ApplySwordGhostPVPPractice(ctx, catalog, "owner", "18", time.Now(), finishOwnerAllocator(errors.New("背包已满")))
				if err == nil {
					t.Fatal("秘籍分配失败却报告成功")
				}
				current, _, _ := r.Quest.Load(ctx, "18")
				if current.States[2674].ProgressValue != q.States[2674].ProgressValue ||
					current.Progress[2678].ProgressValue != q.Progress[2678].ProgressValue {
					t.Fatal("秘籍分配失败却提前推进任务")
				}
			}
			got, err := owner.ApplySwordGhostPVPPractice(ctx, catalog, "owner", "18", time.Now(), finishOwnerAllocator(nil))
			if err != nil || !slices.Equal(got.Ready, tc.want) {
				t.Fatalf("返场结果 %+v，错误 %v", got, err)
			}
			current, _, _ := r.Quest.Load(ctx, "18")
			for _, id := range tc.phases {
				old, _ := questStateFor(q, id)
				state, _ := questStateFor(current, id)
				want := old.ProgressValue
				if slices.Contains(tc.want, id) {
					want = 0
				}
				if state.Status != "active" || state.ProgressValue != want {
					t.Fatalf("任务 %d 进度或状态不符: %+v", id, state)
				}
			}
			inv, _, _ := r.Inventory.Load(ctx, "18")
			if slices.Contains(tc.want, int64(2674)) && (!got.Book.Granted || inv.Slots["0:65"].ItemID != 10158452 || inv.Slots["0:65"].Count != 1) {
				t.Fatal("TP末步没有正常发放原秘籍")
			}
			replay, err := owner.ApplySwordGhostPVPPractice(ctx, catalog, "owner", "18", time.Now(), finishOwnerAllocator(nil))
			stored, _, _ := r.Character.Load(ctx, "18")
			if err != nil || len(replay.Ready) != 0 || replay.Book.Granted || stored.Stats["bonus_tp"] != 0 {
				t.Fatalf("重复返场再次发放或提前加TP：%+v，错误 %v", replay, err)
			}
		})
	}
}
