package darkknightcombo

import (
	"context"
	"testing"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfskill "longheng.io/server/internal/modules/dnf/skill"
)

type comboTestSource map[string]string

func (source comboTestSource) ReadText(name string) (string, error) { return source[name], nil }

func TestBuildDefaultPagesUsesOnlyPVFLearnedSkillsAndDynamicRoots(t *testing.T) {
	source := comboTestSource{
		"skill/skilllist.lst":                 "9 `demonicswordman/skilllist.lst`\n",
		"skill/demonicswordman/skilllist.lst": "1 `attack.skl`\n100 `comboset1.skl`\n101 `comboset2.skl`\n",
		"skill/demonicswordman/attack.skl":    "[name] `attack`\n[type] `active`",
		"skill/demonicswordman/comboset1.skl": "[name] `combo 1`\n[combo set]\n1 2 3\n[/combo set]",
		"skill/demonicswordman/comboset2.skl": "[name] `combo 2`\n[combo set]\n3 4\n[/combo set]",
	}
	index, err := dnfpvf.Build(context.Background(), source, dnfpvf.BuildOptions{Lists: []string{dnfskill.DefaultList}})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := dnfskill.Load(context.Background(), index, dnfskill.Options{})
	if err != nil {
		t.Fatal(err)
	}
	record := dnfrepo.SkillRecord{
		CharacterID: "77",
		Skills: map[int64]dnfrepo.SkillState{
			1: {Level: 1, Enabled: true}, 2: {Level: 1, Enabled: true},
			100: {Level: 1, Enabled: true}, 101: {Level: 1, Enabled: true},
		},
		Layouts: map[int]dnfrepo.SkillLayout{0: {0: 100, 1: 1, 2: 101, 3: 2}},
	}
	pages, err := BuildDefaultPages(source, catalog, record)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 1 || len(pages[0].Roots) != 2 {
		t.Fatalf("pages=%+v", pages)
	}
	if got := pages[0].Roots[0].Children; !equalUint16s(got, []uint16{1, 2}) {
		t.Fatalf("first children=%v", got)
	}
	if got := pages[0].Roots[1].Children; len(got) != 0 {
		t.Fatalf("second children=%v", got)
	}
}

func TestBuildDefaultPagesCapsChildrenAtMaximumStageCount(t *testing.T) {
	source := comboTestSource{
		"skill/skilllist.lst":                 "9 `demonicswordman/skilllist.lst`\n",
		"skill/demonicswordman/skilllist.lst": "1 `a.skl`\n2 `b.skl`\n3 `c.skl`\n4 `d.skl`\n5 `e.skl`\n6 `f.skl`\n7 `g.skl`\n118 `comboset0.skl`\n",
		"skill/demonicswordman/a.skl":         "[name] `a`\n[type] `active`",
		"skill/demonicswordman/b.skl":         "[name] `b`\n[type] `active`",
		"skill/demonicswordman/c.skl":         "[name] `c`\n[type] `active`",
		"skill/demonicswordman/d.skl":         "[name] `d`\n[type] `active`",
		"skill/demonicswordman/e.skl":         "[name] `e`\n[type] `active`",
		"skill/demonicswordman/f.skl":         "[name] `f`\n[type] `active`",
		"skill/demonicswordman/g.skl":         "[name] `g`\n[type] `active`",
		"skill/demonicswordman/comboset0.skl": "[name] `combo 0`\n[combo set]\n1 2 2 3 4 5 6 7\n[/combo set]",
	}
	index, err := dnfpvf.Build(context.Background(), source, dnfpvf.BuildOptions{Lists: []string{dnfskill.DefaultList}})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := dnfskill.Load(context.Background(), index, dnfskill.Options{})
	if err != nil {
		t.Fatal(err)
	}
	learnedAll := map[int64]dnfrepo.SkillState{
		1: {Level: 10, Enabled: true}, 2: {Level: 10, Enabled: true}, 3: {Level: 10, Enabled: true},
		4: {Level: 10, Enabled: true}, 5: {Level: 10, Enabled: true}, 6: {Level: 10, Enabled: true},
		7: {Level: 10, Enabled: true}, 118: {Level: 1, Enabled: true},
	}
	record := dnfrepo.SkillRecord{
		CharacterID: "9739",
		Skills:      map[int64]dnfrepo.SkillState{118: {Level: 1, Enabled: true}, 1: {Level: 1, Enabled: true}},
		Trees: dnfrepo.SkillTreeState{
			Expanded: true,
			Active:   1,
			Other:    dnfrepo.SkillProfile{Skills: learnedAll},
		},
		Layouts: map[int]dnfrepo.SkillLayout{0: {0: 118}},
	}
	pages, err := BuildDefaultPages(source, catalog, record)
	if err != nil {
		t.Fatalf("BuildDefaultPages failed on >5 learned combo skills: %v", err)
	}
	if len(pages) != 2 {
		t.Fatalf("pages=%+v want 2", pages)
	}
	if got := pages[0].Roots[0].Children; !equalUint16s(got, []uint16{1, 2, 3, 4, 5}) {
		t.Fatalf("page0 children=%v want [1 2 3 4 5]", got)
	}
	if got := pages[1].Roots[0].Children; !equalUint16s(got, []uint16{1}) {
		t.Fatalf("page1 children=%v want [1]", got)
	}
	for _, page := range pages {
		block, err := EncodePageBlock(page)
		if err != nil {
			t.Fatalf("EncodePageBlock(page=%d): %v", page.Index, err)
		}
		if _, err := ParsePageBlock(block); err != nil {
			t.Fatalf("ParsePageBlock(page=%d): %v", page.Index, err)
		}
	}
	page1, ok, err := BuildDefaultPage(source, catalog, record, 1)
	if err != nil || !ok || page1.Index != 1 || !equalUint16s(page1.Roots[0].Children, []uint16{1}) {
		t.Fatalf("BuildDefaultPage(1)=(%+v, %v, %v)", page1, ok, err)
	}
	record.Trees.Expanded = false
	record.Trees.Active = 0
	if _, ok, err := BuildDefaultPage(source, catalog, record, 1); err != nil || ok {
		t.Fatalf("unexpanded BuildDefaultPage(1) expected (_, false, nil), got ok=%v err=%v", ok, err)
	}
}

func equalUint16s(left, right []uint16) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
