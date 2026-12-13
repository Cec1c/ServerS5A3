package worldmap

import (
	"testing"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

func TestParseDungeonRecognizesNoExperienceAndDisableClearRewardFlags(t *testing.T) {
	raw := `
[name]
` + "`王室陵墓 第1层`" + `
[basis level]
50
[experience increasing point]
0
[no experience monster and result]
[maze info]
[size]
2 1
[greed]
` + "`BBEE`" + `
[map specification]
` + "`map`" + ` 0 0 1001 ` + "`boss`" + ` 1 0 1002
[/map specification]
[start map]
0 0
[/start map]
[boss map]
1 0
[/boss map]
[gold card use]
0
[disable clear reward]
`
	doc, err := dnfpvf.Parse("dungeon/gcontents/180918_bastetordeal/tuto_01.dgn", raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	dungeon := ParseDungeon(4979, "dungeon/gcontents/180918_bastetordeal/tuto_01.dgn", doc)
	if !dungeon.Metadata.Flags[DungeonNoExperienceMonsterAndResultKey] {
		t.Fatalf("expected %q flag to be set, flags=%+v", DungeonNoExperienceMonsterAndResultKey, dungeon.Metadata.Flags)
	}
	if !dungeon.Metadata.Flags[DungeonDisableClearRewardKey] {
		t.Fatalf("expected %q flag to be set, flags=%+v", DungeonDisableClearRewardKey, dungeon.Metadata.Flags)
	}
	if len(dungeon.Mazes) != 1 {
		t.Fatalf("mazes=%d want 1", len(dungeon.Mazes))
	}
	for _, sec := range dungeon.Mazes[0].UnknownSections {
		if sectionKey(sec.Name) == DungeonDisableClearRewardKey {
			t.Fatalf("%q leaked into maze unknown sections: %+v", DungeonDisableClearRewardKey, dungeon.Mazes[0].UnknownSections)
		}
	}
}
