package dnfbridge

import (
	"context"
	"os"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/quest"
)

// 二次觉醒 + 觉醒任务补齐的真档验收：模拟一个「已用胶囊到 90、分支 3、一觉已落地」
// 的老角色（DB 里 123/124 就是这个状态），跑一次登录历史修复，要求：
//
//   - 成长段从 0x13 推进到 0x23（二觉）；
//
//   - 本分支的二觉任务链（5301..4937）被归档；
//
//   - 耳环收尾任务 2711 一并归档（真档是 `[attribute] slot expansion` 的第三条）。
//
//     PRIVATE_CAPSULE012_CANDIDATE_PVF=<Script.pvf> DNFBRIDGE_REAL_PVF_SMOKE=<Script.pvf> \
//     go test ./internal/services/dnfbridge -run TestGoldenGrowthRepairAwakensToStageTwo -v
func TestGoldenGrowthRepairAwakensToStageTwo(t *testing.T) {
	if os.Getenv("PRIVATE_CAPSULE012_CANDIDATE_PVF") == "" || os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE") == "" {
		t.Skip("real PVF fixture required")
	}
	ctx := context.Background()
	s, p, g, _ := privateCapsule012CandidateFixture(t, 30, "middle")
	catalog, err := s.loadQuestCatalog(ctx)
	if err != nil {
		t.Fatalf("load quest catalog: %v", err)
	}
	character, found, err := g.Character.Load(ctx, "29")
	if err != nil || !found {
		t.Fatalf("load character: found=%v err=%v", found, err)
	}
	// 摆成「胶囊已用、分支 3、一觉已落地」的既有角色。
	accountID := s.accountIDForSession(p)
	character.AccountID = accountID
	character.Level = 90
	if character.Stats == nil {
		character.Stats = map[string]int64{}
	}
	character.Stats["grow_type"] = 0x13
	character.Stats["delete_flag"] = 0
	character.Stats["story_ticket_v1_version"] = 1
	character.Stats["story_ticket_v1_cutoff"] = 89
	character.Stats["story_ticket_v1_generation"] = 1
	character.Stats["story_ticket_v1_revision"] = 1
	character.Stats["story_ticket_v1_source_item"] = 490702738
	character.Stats["story_ticket_v1_granted_at"] = time.Now().Unix()
	if err := g.Character.Save(ctx, character); err != nil {
		t.Fatalf("save character: %v", err)
	}
	record, _, err := g.Quest.Load(ctx, "29")
	if err != nil {
		t.Fatalf("load quest: %v", err)
	}
	repaired, applied, err := s.reconcileCurrentGoldenGrowthCapsuleQuests(ctx, p, g, catalog, character, record)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if !applied {
		t.Fatalf("repair did not apply")
	}
	// 诊断：同一份输入直接跑一次规划，确认本分支的二觉任务被选中（这里角色是 job 2）。
	direct, err := catalog.PlanQuestFamilyAutoClear(record, &character, quest.QuestFamilyAutoClearRequest{
		CutoffLevel: 89, Families: quest.GoldenGrowthQuestFamilies(), CompleteAll: true,
		IncludeProfessionQuests: true, Now: time.Now(),
	})
	if err != nil {
		t.Fatalf("direct plan: %v", err)
	}
	t.Logf("direct plan cleared=%d stages=%v job=%q grow=0x%02x",
		len(direct.ChangedQuestIDs), direct.AwakeningStages, character.Job, character.Stats["grow_type"])
	after, _, err := g.Character.Load(ctx, "29")
	if err != nil {
		t.Fatalf("reload character: %v", err)
	}
	if got := after.Stats["grow_type"]; got != 0x23 {
		t.Fatalf("grow_type = %#x, want 0x23 (branch 3 + 2nd awakening)", got)
	}
	for _, id := range []int64{2635, 2636, 2711} {
		if !maxLevelCapsuleQuestDone(repaired, id) {
			t.Fatalf("quest %d not archived by repair", id)
		}
	}
	if _, ok := after.Stats["golden_growth_quest_families_v4"]; !ok {
		t.Fatalf("v4 marker missing")
	}
	_ = quest.DefaultList
}
