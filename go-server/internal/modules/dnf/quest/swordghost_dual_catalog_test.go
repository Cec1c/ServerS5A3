package quest

import (
	"context"
	"reflect"
	"strconv"
	"testing"
	"time"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

func loadWithoutSwordGhost(t *testing.T, source catalogTestSource) *Catalog {
	t.Helper()
	source[dnfpvf.CharacterList] = "0 `male.chr`\n1 `other.chr`\n"
	source["character/male.chr"] = "[growtype 2]\n[growtype 3]\n[growtype 4]\n[growtype 5]\n"
	source["character/other.chr"] = "[growtype 6]\n"
	index, err := dnfpvf.Build(context.Background(), source, dnfpvf.BuildOptions{Lists: []string{DefaultList, dnfpvf.CharacterList}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := Load(context.Background(), index)
	if err != nil {
		t.Fatal(err)
	}
	if c.SwordGhostEnabled() {
		t.Fatal("other job enabled sword ghost")
	}
	return c
}

func TestSwordGhostAbsentKeepsFourLegacyForestChoices(t *testing.T) {
	c := loadWithoutSwordGhost(t, swordmanForestDedupeSource())
	record := swordmanForest3155Record()
	before := repo.CloneQuest(record)
	character := CharacterEligibility{Level: 90, Job: 0}
	for branch, id := range forestDedupeOldIDs[:4] {
		if decision, err := c.DecideAccept(character, record, id); err != nil || decision != AcceptNew {
			t.Fatalf("old branch %d rejected: %v %v", branch+1, decision, err)
		}
		assertForestChoiceRejected(t, c, character, record, forestDedupeNewIDs[branch])
	}
	if !reflect.DeepEqual(record, before) {
		t.Fatal("eligibility mutated quest record")
	}
}

func TestSwordGhostAbsentLeavesAwakeningEntryAndPracticeUnchanged(t *testing.T) {
	c := loadWithoutSwordGhost(t, swordmanAwakeningSource())
	character := CharacterEligibility{Level: 90, Job: 0, GrowType: 5}
	record := swordmanAwakeningRecord()
	if decision, err := c.DecideAccept(character, record, 5153); err != nil || decision != AcceptNew {
		t.Fatalf("legacy awakening filtered without CHR: %v %v", decision, err)
	}
	for job := 0; job < 18; job++ {
		for grow := int64(0); grow < 16; grow++ {
			ch := repo.CharacterRecord{Job: strconv.Itoa(job), Stats: map[string]int64{"grow_type": grow}}
			if c.IsSwordGhostPVPTrainingQuest(ch, 2672) {
				t.Fatal("missing branch enabled practice")
			}
		}
	}
	// No settlement, allocator, or repository can be touched in the disabled mode.
	var owner *Owner
	got, err := owner.ApplySwordGhostPVPPractice(context.Background(), c, "account", "character", time.Now(), nil)
	if err != nil || len(got.Ready) != 0 || got.Book.Granted {
		t.Fatalf("disabled hook performed work: %+v %v", got, err)
	}
}
