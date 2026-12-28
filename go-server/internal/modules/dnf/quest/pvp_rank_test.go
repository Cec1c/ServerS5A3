package quest

import (
	"context"
	"errors"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

func TestPVPRankAcceptTriggerFinishAndDemotion(t *testing.T) {
	for _, id := range []int64{349, 4744} {
		for _, grade := range []int64{0, 2} {
			ctx := context.Background()
			repos := finishOwnerSeed(t, ctx)
			owner, err := NewOwner(repos)
			if err != nil {
				t.Fatal(err)
			}
			def := finishOwnerCatalog().byID[3145]
			def.ExposedByNPC = 1
			def.Grade = "[achievement]"
			def.ID, def.Type, def.IntData = id, "[pvp rank]", []int64{2}
			if id == 4744 {
				def.Type, def.SubType = "[pvp quest]", 8
			}
			catalog := &Catalog{ordered: []Definition{def}, byID: map[int64]Definition{id: def}}
			ch, _, _ := repos.Character.Load(ctx, "19")
			ch.Stats["pvp_grade"], ch.Stats["pvp_max_grade"] = grade, 19
			if err := repos.Character.Save(ctx, ch); err != nil {
				t.Fatal(err)
			}
			cmd := Command{AccountID: "acc", SelectedCharacterID: 19, QuestID: uint16(id), Operation: "accept_quest"}
			result, err := owner.ApplyAccept(ctx, catalog, CharacterEligibility{Level: 1, Job: 2, PVPGrade: 19}, cmd)
			if err != nil || result.InitTrigger != uint32(1-grade/2) {
				t.Fatalf("accept %d grade=%d: %+v %v", id, grade, result, err)
			}
			input := finishOwnerInput(finishOwnerProgression(t), finishOwnerAllocator(nil))
			input.QuestID, input.ExpectedCompletionKey = id, ""
			cmd.Operation = "set_quest_trigger"
			if _, err := owner.ApplySetTrigger(ctx, cmd); !errors.Is(err, ErrPVPRankRequired) {
				t.Fatalf("missing catalog accepted: %v", err)
			}
			if grade == 0 {
				if _, err := owner.ApplySetTriggerWithCatalog(ctx, cmd, catalog); !errors.Is(err, ErrPVPRankRequired) {
					t.Fatalf("forged op33: %v", err)
				}
				row, _, _ := repos.Quest.Load(ctx, "19")
				row.States[id] = repo.QuestState{Status: "active", ProgressValue: 0, Extra: map[string]string{"reward_state": "pending", "completion_key": "forged"}}
				if err := repos.Quest.Save(ctx, row); err != nil {
					t.Fatal(err)
				}
				if _, err := owner.ApplyFinishSettlement(ctx, catalog, input); !errors.Is(err, ErrFinishQuestNotPending) {
					t.Fatalf("forged op34: %v", err)
				}
			}
			syncGrade := func(g int64) {
				t.Helper()
				ch.Stats["pvp_grade"] = g
				if err := repos.CharacterSettlement.WithinCharacterSettlement(ctx, "19", func(tx repo.Group) error {
					if err := tx.Character.Save(ctx, ch); err != nil {
						return err
					}
					return SyncPVPRank(ctx, tx, ch, time.Now(), func(context.Context) (*Catalog, error) { return catalog, nil })
				}); err != nil {
					t.Fatal(err)
				}
				row, _, _ := repos.Quest.Load(ctx, "19")
				if row.States[id].ProgressValue != 1-g/2 || (row.States[id].Extra["reward_state"] == "pending") != (g == 2) {
					t.Fatalf("sync grade=%d state=%+v", g, row.States[id])
				}
			}
			syncGrade(0)
			syncGrade(2)
			if got, err := owner.ApplySetTriggerWithCatalog(ctx, cmd, catalog); err != nil || got.ProgressValue != 0 {
				t.Fatalf("valid trigger %+v %v", got, err)
			}
			finished, err := owner.ApplyFinishSettlement(ctx, catalog, input)
			if err != nil || !finished.AtomicCommitted {
				t.Fatalf("finish %d err=%v", id, err)
			}
			if again, err := owner.ApplyFinishSettlement(ctx, catalog, input); err != nil || !again.Replayed {
				t.Fatalf("finish replay err=%v", err)
			}
		}
	}
}
