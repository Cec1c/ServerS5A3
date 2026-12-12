package dnfbridge

import (
	"context"
	"testing"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

func TestCurrentDungeonClearExperienceZeroWhenNoExperienceFlagSet(t *testing.T) {
	resources := currentDungeonSettlementTestResources(t)
	runtime := &runtimeDungeonState{}
	runtime.Dungeon.Metadata.BasisLevel.Set = true
	runtime.Dungeon.Metadata.BasisLevel.Value = 1
	runtime.Dungeon.Metadata.ExperienceIncreasingPoint.Set = true
	runtime.Dungeon.Metadata.ExperienceIncreasingPoint.Value = 1
	runtime.Dungeon.Metadata.Flags = map[string]bool{
		worldmap.DungeonNoExperienceMonsterAndResultKey: true,
	}
	runtime.Request.Difficulty = 1

	got, err := currentDungeonClearExperience(runtime, resources)
	if err != nil || got != 0 {
		t.Fatalf("got=%d err=%v want 0, nil", got, err)
	}
	delete(runtime.Dungeon.Metadata.Flags, worldmap.DungeonNoExperienceMonsterAndResultKey)
	got, err = currentDungeonClearExperience(runtime, resources)
	if err != nil || got == 0 {
		t.Fatalf("unflagged dungeon lost ordinary experience: gain=%d err=%v", got, err)
	}
}

func TestCurrentDungeonMonsterExperienceHonorsExplicitNoExperienceFlag(t *testing.T) {
	s, runtime, _ := prepareCurrentDungeonMonsterExperienceTest(t)
	catalog, err := s.dungeonMonsterCatalog()
	if err != nil {
		t.Fatal(err)
	}
	resources, err := currentDungeonMonsterExperienceResourcesForCatalog(catalog)
	if err != nil {
		t.Fatal(err)
	}
	monster := runtime.Room.Snapshot().Monsters[0]
	baseline, err := currentDungeonMonsterExperienceAwardFor(runtime, monster, resources.Sources)
	if err != nil || baseline.Gain == 0 {
		t.Fatalf("baseline award=%+v err=%v", baseline, err)
	}
	runtime.Dungeon.Metadata.Flags = map[string]bool{worldmap.DungeonNoExperienceMonsterAndResultKey: true}
	award, err := currentDungeonMonsterExperienceAwardFor(runtime, monster, resources.Sources)
	if err != nil || award.Gain != 0 || !award.BattlePassMonster {
		t.Fatalf("flagged award=%+v err=%v", award, err)
	}
}

func TestDisableClearRewardZeroExperienceSettlementAndExit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		invoke func(t *testing.T, s *Service, session *gameSession)
	}{
		{
			name: "op42 giveup return to town",
			invoke: func(t *testing.T, s *Service, session *gameSession) {
				if err := s.handleDungeonGiveupGame(session, nil); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "op132 back to village",
			invoke: func(t *testing.T, s *Service, session *gameSession) {
				if err := s.handleDungeonBackToVillage(session, nil); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "op72 return to town",
			invoke: func(t *testing.T, s *Service, session *gameSession) {
				if err := s.handleDungeonEplpCommand(session, []byte{1, 2}); err != nil {
					t.Fatal(err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, rt, session, conn := prepareOrdinaryCompletedSettlementRuntimeForExitTest(t)
			repositories, ok := s.repositoryGroup()
			if !ok {
				t.Fatal("repository group unavailable")
			}
			character, found, err := repositories.Character.Load(context.Background(), "99")
			if err != nil || !found {
				t.Fatalf("load character found=%t err=%v", found, err)
			}
			character.Level = 1
			character.Stats["exp"] = 90
			if err := repositories.Character.Save(context.Background(), character); err != nil {
				t.Fatal(err)
			}
			if err := repositories.Skill.Save(context.Background(), dnfrepo.SkillRecord{
				CharacterID: "99",
				Points:      dnfrepo.SkillPointState{TotalSP: 10, RemainingSP: 10, SyncedLevel: 1},
			}); err != nil {
				t.Fatal(err)
			}
			if err := repositories.Inventory.Save(context.Background(), dnfrepo.InventoryRecord{
				CharacterID: "99",
				Slots:       map[string]dnfrepo.ItemStack{},
			}); err != nil {
				t.Fatal(err)
			}
			rt.Character = character
			rt.Dungeon.ID = 4979
			rt.Dungeon.Metadata.BasisLevel.Set = true
			rt.Dungeon.Metadata.BasisLevel.Value = 1
			rt.Dungeon.Metadata.ExperienceIncreasingPoint.Set = true
			rt.Dungeon.Metadata.ExperienceIncreasingPoint.Value = 0
			rt.Dungeon.Metadata.Flags = map[string]bool{
				worldmap.DungeonNoExperienceMonsterAndResultKey: true,
				worldmap.DungeonDisableClearRewardKey:           true,
			}
			rt.Request.Difficulty = 1
			rt.settlementPlayResultReceived = true
			rt.settlementPlayResultBody = make([]byte, currentDungeonPlayResultBaseSize)
			rt.settlementPlayResultBody[currentDungeonPlayResultClientRankPointOffset] = 0
			rt.startedAt = time.Unix(1700000000, 0)
			rt.clearMapCompletionAt = rt.startedAt.Add(8 * time.Second)

			resources := currentDungeonSettlementTestResources(t)
			if err := s.produceCurrentDungeonSettlementPlanWithResourcesLocked(
				context.Background(), session, rt, resources,
			); err != nil {
				t.Fatalf("produce zero-exp settlement plan: %v", err)
			}
			if rt.settlementResultPlan == nil {
				t.Fatal("settlementResultPlan not frozen")
			}
			if rt.settlementCardRewardState != nil {
				t.Fatal("disable-clear-reward dungeon fabricated ordinary card state")
			}

			// Replay producer after DB commit to ensure zero-exp receipt replays idempotently.
			rt.settlementResultPlan = nil
			if err := s.produceCurrentDungeonSettlementPlanWithResourcesLocked(
				context.Background(), session, rt, resources,
			); err != nil {
				t.Fatalf("replay zero-exp settlement plan: %v", err)
			}
			if rt.settlementResultPlan == nil {
				t.Fatal("replayed settlementResultPlan not frozen")
			}

			// Deliver op34/op37/op35 via op46 and satisfy op123 statistic barrier.
			rt.settlementPlayResultReceived = false
			if err := s.handleDungeonSetPlayResult(session, rt.settlementPlayResultBody); err != nil {
				t.Fatalf("op46: %v", err)
			}
			if !rt.settlementClearRewardSent {
				t.Fatal("op35 clear reward was not sent")
			}
			if err := s.handleDungeonCharacterStatistic(session, make([]byte, currentDungeonCharacterStatisticBodySize)); err != nil {
				t.Fatalf("op123: %v", err)
			}

			conn.write.Reset()
			tc.invoke(t, s, session)
			if session.dungeon.runtime != nil || !rt.townReturnOp24Sent {
				t.Fatalf("completed disable-clear-reward dungeon failed to return to town: bytes=%d phase=%v", conn.write.Len(), rt.settlementPhase)
			}
			if rt.settlementCardLayoutSent || rt.settlementCardSelectionSent || rt.settlementCardRewardCommitted {
				t.Fatal("disable-clear-reward exit fabricated ordinary card flow")
			}
		})
	}
}
