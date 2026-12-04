package dnfbridge

import (
	"context"
	"fmt"
	"testing"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

type countingKillQuestPlanning struct {
	dnfrepo.QuestRepository
	reads        int
	fullReads    int
	readsAtWrite []int
}

func (r *countingKillQuestPlanning) Load(ctx context.Context, id string) (dnfrepo.QuestRecord, bool, error) {
	r.fullReads++
	return r.QuestRepository.Load(ctx, id)
}

func (r *countingKillQuestPlanning) LoadQuestPlanning(ctx context.Context, id string) (dnfrepo.QuestRecord, bool, error) {
	r.reads++
	return r.QuestRepository.Load(ctx, id)
}

func (r *countingKillQuestPlanning) SaveQuestChanges(ctx context.Context, before, after dnfrepo.QuestRecord, fields ...dnfrepo.QuestField) error {
	r.readsAtWrite = append(r.readsAtWrite, r.reads)
	return dnfrepo.SaveQuestChanges(ctx, r.QuestRepository, before, after, fields...)
}

func TestDungeonKillSharesQuestPlanningOnlyWithinOneRequest(t *testing.T) {
	for _, padded := range []bool{false, true} {
		t.Run(fmt.Sprint("padded=", padded), func(t *testing.T) {
			s, session, repos, first := qst017Fixture(t, 3, 3)
			if padded {
				session.dungeon.runtime.Character.CharacterID = " " + session.dungeon.runtime.Character.CharacterID + " "
			}
			counter := &countingKillQuestPlanning{QuestRepository: repos.Quest}
			repos.Quest = counter
			s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }
			monsters := session.dungeon.runtime.Room.Snapshot().Monsters
			var second uint32
			for _, monster := range monsters {
				if monster.ObjectKey != first {
					second = monster.ObjectKey
					break
				}
			}
			if second == 0 {
				t.Fatal("fixture requires two separate kills")
			}
			for index, key := range []uint32{first, second} {
				if err := qst017Death(s, session, key); err != nil {
					t.Fatal(err)
				}
				// Enemy planning and drop matching make no quest write in this
				// fixture. Monster planning must reuse their snapshot, then commit.
				// The final active-list response reads fresh state after invalidation.
				if len(counter.readsAtWrite) != index+1 || counter.readsAtWrite[index] != index*2+1 {
					t.Fatalf("planning before writes=%v", counter.readsAtWrite)
				}
				if counter.reads != (index+1)*2 {
					t.Fatalf("kill %d planning reads=%d want=%d", index, counter.reads, (index+1)*2)
				}
				if got := qst017State(t, repos).ProgressValue; got != int64(2-index) {
					t.Fatalf("kill %d progress=%d", index, got)
				}
			}
		})
	}
}

func TestDungeonTerminalKillQuestPlanningBudget(t *testing.T) {
	s, session, repos, _ := qst017Fixture(t, 3, 3)
	counter := &countingKillQuestPlanning{QuestRepository: repos.Quest}
	repos.Quest = counter
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }
	monsters := session.dungeon.runtime.Room.Snapshot().Monsters
	if len(monsters) != 3 {
		t.Fatalf("monsters=%d", len(monsters))
	}
	for index, monster := range monsters {
		if err := qst017Death(s, session, monster.ObjectKey); err != nil {
			t.Fatal(err)
		}
		if want := []int{2, 4, 7}[index]; counter.reads != want {
			t.Fatalf("kill %d planning=%d want=%d", index, counter.reads, want)
		}
		// Active/header fallbacks use one full read per kill; terminal
		// clear-map verification adds one more. Count both capabilities.
		if want := []int{1, 2, 4}[index]; counter.fullReads != want {
			t.Fatalf("kill %d full=%d want=%d (planning=%d)", index, counter.fullReads, want, counter.reads)
		}
	}
	// The terminal room-clear reconciliation adds a separate planning read.
	if len(counter.readsAtWrite) != 3 || counter.readsAtWrite[0] != 1 || counter.readsAtWrite[1] != 3 || counter.readsAtWrite[2] != 5 {
		t.Fatalf("planning before writes=%v", counter.readsAtWrite)
	}
	if got := qst017State(t, repos).ProgressValue; got != 0 {
		t.Fatalf("progress=%d", got)
	}
}
