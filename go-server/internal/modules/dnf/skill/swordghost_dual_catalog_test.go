package skill

import (
	"context"
	"fmt"
	"testing"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

type dualSkillSource map[string]string

func (s dualSkillSource) ReadText(name string) (string, error) {
	text, ok := s[name]
	if !ok {
		return "", fmt.Errorf("missing fixture %s", name)
	}
	return text, nil
}

func TestSwordGhostDualCatalogLearningIntervals(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			source := dualSkillSource{
				DefaultList:           "0 `male.lst`\n1 `other.lst`\n",
				"skill/male.lst":      "280 `old.skl`\n281 `new.skl`\n282 `explicit.skl`\n",
				"skill/other.lst":     "281 `new.skl`\n",
				"skill/old.skl":       "[required level range]\n3\n",
				"skill/new.skl":       "[required level range]\n3\n",
				"skill/explicit.skl":  "[required level range]\n3\n[level interval]\n4\n",
				dnfpvf.CharacterList:  "0 `male.chr`\n1 `other.chr`\n",
				"character/male.chr":  "[growtype 5]\n",
				"character/other.chr": "[growtype 6]\n",
			}
			if enabled {
				source["character/male.chr"] += "[growtype 6]\n[skill]\n305 1 281 1 282 1 283 1\n[/skill]\n"
			}
			index, err := dnfpvf.Build(context.Background(), source, dnfpvf.BuildOptions{Lists: []string{DefaultList, dnfpvf.CharacterList}})
			if err != nil {
				t.Fatal(err)
			}
			catalog, err := Load(context.Background(), index, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if catalog.SwordGhostEnabled() != enabled {
				t.Fatal("wrong PVF capability")
			}
			for _, tc := range []struct {
				job  byte
				id   uint16
				want int
			}{{0, 280, 0}, {0, 281, 0}, {0, 282, 4}, {1, 281, 0}} {
				want := tc.want
				if enabled && tc.job == 0 && tc.id == 281 {
					want = 3
				}
				skill, ok := catalog.Find(tc.job, tc.id)
				if !ok || skill.LevelInterval != want {
					t.Fatalf("job=%d id=%d interval=%d want=%d", tc.job, tc.id, skill.LevelInterval, want)
				}
			}
		})
	}
}
