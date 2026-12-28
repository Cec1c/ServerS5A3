package pvp_test

import (
	"context"
	"fmt"
	"longheng.io/server/internal/modules/dnf/experienceitem"
	"longheng.io/server/internal/modules/dnf/pvf"
	"longheng.io/server/internal/modules/dnf/pvp"
	"longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/skill"
	archive "longheng.io/server/internal/platform/pvf"
	"os"
	"path"
	"strings"
	"testing"
)

type rankQuestSource map[string]string

func (s rankQuestSource) ReadText(p string) (string, error) {
	v, ok := s[p]
	if !ok {
		return "", fmt.Errorf("missing %s", p)
	}
	return v, nil
}

func TestRealPVFSteelAndRank(t *testing.T) {
	file := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if file == "" {
		t.Skip("set DNFBRIDGE_REAL_PVF_SMOKE to the release candidate")
	}
	a, err := archive.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	index, err := pvf.Build(ctx, a, pvf.BuildOptions{Lists: []string{skill.DefaultList, pvf.CharacterList}})
	if err != nil {
		t.Fatal(err)
	}
	table, err := skill.Load(ctx, index, skill.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[skill.Key]bool{}
	for job, ids := range map[byte][]uint16{0: {7, 31, 35, 50, 165}, 1: {11, 38, 80, 81, 161}, 7: {11, 38, 80, 81, 134}, 2: {11, 40, 42}, 5: {11, 40, 42}} {
		for _, id := range ids {
			want[skill.Key{Job: job, ID: id}] = true
		}
	}
	for _, def := range table.Skills() {
		row := def.SteelLearning
		if !row.Enabled {
			continue
		}
		percent, reserved := 200, 50
		if def.Job == 0 && def.ID == 35 {
			percent, reserved = 300, 25
		}
		if !want[def.Key()] || row.SPPercent != percent || row.Reserved != reserved || row.RequiredLevelOffset != 4 {
			t.Errorf("unexpected steel %s %+v", def.Path, row)
		}
		delete(want, def.Key())
	}
	if len(want) != 0 {
		t.Fatalf("missing steel skills: %v", want)
	}
	t.Log("verified 21 indexed steel skills across five jobs")
	c, err := pvp.Load(a)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.MissionRewardExperience) != 21 {
		t.Fatal(c.MissionRewardExperience)
	}
	for _, v := range c.MissionRewardExperience {
		if v != 10000 {
			t.Fatal(v)
		}
	}
	t.Logf("mission experience %v, grade bounds %v", c.MissionRewardExperience, c.ExperienceBounds)
	doc := func(p string) *pvf.Document {
		s, err := a.ReadText(p)
		if err != nil {
			t.Fatal(err)
		}
		d, err := pvf.Parse(p, s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	amounts := map[int64]uint32{1121: 1000, 1122: 10000, 1123: 100000, 10093708: 8000, 10093709: 14000, 10093719: 21000, 10093720: 28000, 10093721: 35000, 10093722: 40000, 10093723: 45000, 10093724: 50000}
	for _, it := range pvf.ParseList(doc("stackable/stackable.lst")) {
		if amounts[it.ID] == 0 {
			continue
		}
		p := path.Join("stackable", strings.ToLower(strings.ReplaceAll(it.Path, "\\", "/")))
		n, ok, err := experienceitem.ParsePVPBook(it.ID, doc(p))
		if err != nil || !ok || n != amounts[it.ID] {
			t.Errorf("book %d %s: %d %v %v", it.ID, p, n, ok, err)
		}
		delete(amounts, it.ID)
	}
	if len(amounts) > 0 {
		t.Fatal(amounts)
	}
	t.Log("verified 11 duel experience books")
	ranks := map[int64]int64{349: 2, 4742: 1, 4744: 2, 6663: 3, 6664: 5, 6665: 7, 6666: 9, 6667: 11, 6668: 13, 6669: 15, 6670: 17, 6671: 20}
	src := rankQuestSource{}
	for _, it := range pvf.ParseList(doc(quest.DefaultList)) {
		if ranks[it.ID] == 0 {
			continue
		}
		ref := strings.ToLower(strings.ReplaceAll(it.Path, "\\", "/"))
		p := path.Join("n_quest", ref)
		src[quest.DefaultList] += fmt.Sprintf("%d `%s`\n", it.ID, ref)
		src[p], err = a.ReadText(p)
		if err != nil {
			t.Fatal(err)
		}
	}
	qi, err := pvf.Build(ctx, src, pvf.BuildOptions{Lists: []string{quest.DefaultList}})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := quest.Load(ctx, qi)
	if err != nil {
		t.Fatal(err)
	}
	for id, required := range ranks {
		d, ok := catalog.Find(id)
		if !ok || len(d.IntData) != 1 || d.IntData[0] != required || id == 349 && d.Type != "[pvp rank]" || id != 349 && (d.Type != "[pvp quest]" || d.SubType != 8) {
			t.Fatalf("quest %d: %q %d %v", id, d.Type, d.SubType, d.IntData)
		}
	}
	for grade := int64(0); grade <= 2; grade++ {
		plan, err := catalog.PlanAccept(quest.CharacterEligibility{Level: 90, Job: 0, GrowType: 1, PVPGrade: grade}, repo.QuestRecord{}, 349)
		if err != nil || plan.InitTrigger != uint32(1-grade/2) {
			t.Fatalf("349 grade %d: %+v %v", grade, plan, err)
		}
	}
	t.Logf("verified rank thresholds %v", ranks)
}
