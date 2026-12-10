package dnfbridge

import (
	"context"
	"os"
	"reflect"
	"testing"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

// 「满级胶囊」990029201 的真档行为验收：一次使用会把角色抬到 90，并且必须
//   - 补左右槽/魔法石/耳环（ex_equip_slot_stat 三位都置）；
//   - 归档主线（远超保守剧情跳过的 32 条）；
//   - 归档左右槽/耳环/深渊任务链；
//   - **不**动转职/觉醒任务（这枚券不改成长段，标完成会堵死转职路）；
//   - 不改 job / grow_type。
//
// 复用 012 的原生 fixture（真档 PVF + 真档 STK）：
//
//	PRIVATE_CAPSULE012_CANDIDATE_PVF=<Script.pvf> \
//	PRIVATE_CAPSULE012_CANDIDATE_STK=<990029201.stk> \
//	go test ./internal/services/dnfbridge -run TestMaxLevelCapsuleFillsQuestsAndSlots -v
func TestMaxLevelCapsuleFillsQuestsAndSlots(t *testing.T) {
	if os.Getenv("PRIVATE_CAPSULE012_CANDIDATE_PVF") == "" {
		t.Skip("012 full PVF fixture required")
	}
	ctx := context.Background()
	s, p, g, _ := privateCapsule012CandidateFixture(t, 30, "middle")
	before, _, _ := g.Character.Load(ctx, "29")
	handled, err := currentGameplayModules.DispatchUpper(s, p, 418, 1, []byte{4, 0, 0})
	if err != nil || !handled {
		t.Fatalf("dispatch op418: handled=%v err=%v", handled, err)
	}
	c, _, _ := g.Character.Load(ctx, "29")
	if c.Level != 90 {
		t.Fatalf("level = %d, want 90", c.Level)
	}
	if c.Job != before.Job || c.Stats["grow_type"] != before.Stats["grow_type"] {
		t.Fatalf("capsule must not change job/grow_type: job %q->%q grow %d->%d",
			before.Job, c.Job, before.Stats["grow_type"], c.Stats["grow_type"])
	}
	// 0x01 辅助装备 + 0x02 魔法石 + 0x10 耳环
	if got := c.Stats["ex_equip_slot_stat"]; got != 19 {
		t.Fatalf("ex_equip_slot_stat = %d, want 19 (support|magic stone|earring)", got)
	}
	record, found, err := g.Quest.Load(ctx, "29")
	if err != nil || !found {
		t.Fatalf("load quest record: found=%v err=%v", found, err)
	}
	for id, label := range map[int64]string{
		649:  "辅助装备(左槽)",
		650:  "魔法石(右槽)",
		2635: "耳环链第一环",
		2636: "耳环槽位",
	} {
		if !maxLevelCapsuleQuestDone(record, id) {
			t.Fatalf("%s quest %d not archived", label, id)
		}
	}
	// 转职任务必须保持未完成：这枚券不落地成长段，玩家仍要能自己转职。
	for _, id := range []int64{7803, 7807, 7810, 7814} {
		if maxLevelCapsuleQuestDone(record, id) {
			t.Fatalf("job change quest %d was archived; profession path would be blocked", id)
		}
	}
	// 主线要远超保守剧情跳过的 ~32 条（真档 774 条候选里保守只完成 32）。
	completed := 0
	for _, state := range record.States {
		if state.Status == "completed" {
			completed++
		}
	}
	for _, state := range record.Progress {
		if state.Status == "completed" {
			completed++
		}
	}
	if completed < 200 {
		t.Fatalf("only %d quests archived; main story was not fully cleared", completed)
	}
	// 再点一次（同槽位）：角色已 90，应当被拒且不重复改任务账。
	snapshot := levelUpTicketBridgeSnapshot(t, g)
	handled, err = currentGameplayModules.DispatchUpper(s, p, 418, 1, []byte{4, 0, 0})
	if err != nil || !handled {
		t.Fatalf("second dispatch: handled=%v err=%v", handled, err)
	}
	if after := levelUpTicketBridgeSnapshot(t, g); !reflect.DeepEqual(after, snapshot) {
		t.Fatalf("second use must not change state")
	}
}

func maxLevelCapsuleQuestDone(record repo.QuestRecord, id int64) bool {
	if state, ok := record.States[id]; ok && state.Status == "completed" {
		return true
	}
	if state, ok := record.Progress[id]; ok && state.Status == "completed" {
		return true
	}
	return false
}
