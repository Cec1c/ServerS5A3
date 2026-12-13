package quest

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestBastetOrdealQuestIDsRequireMatchingEventResources(t *testing.T) {
	catalog := &Catalog{byID: map[int64]Definition{
		8914: {ID: 8914, Path: "n_quest/ordinary.qst", IsEvent: true, ShowQuestOnEvent: 2471},
		8918: {ID: 8918, Path: "n_quest/gcontents/180917_bastetordeal/bastetordeal_tuto_01.qst", IsEvent: true, ShowQuestOnEvent: 2471},
	}}
	if catalog.IsBastetOrdealQuest(8914) || !catalog.IsBastetOrdealQuest(8918) {
		t.Fatal("Bastet policy did not distinguish the reused ID from the event tutorial")
	}
	ch := CharacterEligibility{Level: 65, Job: 0}
	got, err := catalog.WithBastetOrdealEvent2471Eligibility(ch, false)
	if err != nil || !reflect.DeepEqual(got, ch) {
		t.Fatalf("unpatched quest availability changed: eligibility=%+v err=%v", got, err)
	}
}

func TestBastetOrdealEvent2471QuestEligibility(t *testing.T) {
	patchedPath := os.Getenv("DNFBRIDGE_BASTET_PATCHED_PVF")
	if patchedPath == "" {
		t.Skip("set DNFBRIDGE_BASTET_PATCHED_PVF to test real patched PVF quest eligibility")
	}
	archive, err := platformpvf.Open(patchedPath)
	if err != nil {
		t.Fatalf("open patched PVF: %v", err)
	}
	index, err := dnfpvf.Build(context.Background(), archive, dnfpvf.BuildOptions{Lists: []string{DefaultList}})
	if err != nil {
		t.Fatalf("build quest index: %v", err)
	}
	catalog, err := Load(context.Background(), index)
	if err != nil {
		t.Fatalf("load quest catalog: %v", err)
	}

	baseChar := CharacterEligibility{Level: 90, Job: 0, GrowType: 1}
	disabled, err := catalog.WithBastetOrdealEvent2471Eligibility(baseChar, false)
	if err != nil {
		t.Fatalf("disabled policy failed: %v", err)
	}
	emptyRec := dnfrepo.QuestRecord{CharacterID: "4"}
	listDisabled := catalog.QuestListAt(disabled, emptyRec, time.Now())
	for _, id := range listDisabled.IDs {
		if id == 8914 || id == 8915 {
			t.Fatalf("quest %d must not be offered when event 2471 is disabled", id)
		}
	}

	enabled, err := catalog.WithBastetOrdealEvent2471Eligibility(baseChar, true)
	if err != nil {
		t.Fatalf("enabled policy failed: %v", err)
	}
	listInitial := catalog.QuestListAt(enabled, emptyRec, time.Now())
	has8914, has8915 := false, false
	for _, id := range listInitial.IDs {
		if id == 8914 {
			has8914 = true
		}
		if id == 8915 {
			has8915 = true
		}
	}
	if !has8914 || has8915 {
		t.Fatalf("expected 8914 offered and 8915 gated before 8914 completion; got has8914=%v has8915=%v", has8914, has8915)
	}

	after8914 := dnfrepo.QuestRecord{
		CharacterID: "4",
		States: map[int64]dnfrepo.QuestState{
			8914: {Status: "completed"},
		},
	}
	listAfter := catalog.QuestListAt(enabled, after8914, time.Now())
	has8915After := false
	for _, id := range listAfter.IDs {
		if id == 8915 {
			has8915After = true
		}
	}
	if !has8915After {
		t.Fatalf("expected 8915 offered after 8914 completion")
	}
}
