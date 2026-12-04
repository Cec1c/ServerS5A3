package skill

import (
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	"testing"
)

func TestImportedSwordmanRequiredLevelRangeCompatibility(t *testing.T) {
	cases := []struct {
		name  string
		job   byte
		id    uint16
		extra string
		want  int
	}{
		{"剑影282来源2", 0, 282, "[required level range]\n2\n", 2},
		{"剑影296来源3", 0, 296, "[required level range]\n3\n", 3},
		{"显式优先", 0, 282, "[level interval]\n4\n[required level range]\n2\n", 4},
		{"显式零优先", 0, 282, "[level interval]\n0\n[required level range]\n2\n", 0},
		{"显式空段优先", 0, 282, "[level interval]\n[/level interval]\n[required level range]\n2\n", 0},
		{"旧鬼剑技能保持", 0, 280, "[required level range]\n2\n", 0},
		{"其它job保持", 11, 282, "[required level range]\n2\n", 0},
		{"范围外新ID保持", 0, 318, "[required level range]\n2\n", 0},
		{"多值不猜", 0, 282, "[required level range]\n2 3\n", 0},
		{"零值不采用", 0, 282, "[required level range]\n0\n", 0},
		{"负值不采用", 0, 282, "[required level range]\n-2\n", 0},
		{"缺段保持", 0, 282, "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := dnfpvf.Parse("skill/test.skl", "[type]\n`[active]`\n[required level]\n15\n[maximum level]\n60\n[growtype maximum level]\n0 0 0 0 0 50\n"+tc.extra)
			if err != nil {
				t.Fatal(err)
			}
			s, err := parseSkill(tc.job, tc.id, doc.Path, doc, true)
			if err != nil {
				t.Fatal(err)
			}
			if s.LevelInterval != tc.want {
				t.Errorf("interval=%d want=%d", s.LevelInterval, tc.want)
			}
		})
	}
}

func TestImportedSwordmanIntervalKeepsFixedGrowthIndependent(t *testing.T) {
	doc, err := dnfpvf.Parse("skill/fixed.skl", "[required level]\n50\n[maximum level]\n40\n[required level range]\n3\n[fixed level skill]\n1\n[interval level]\n5\n[add level per interval]\n1\n")
	if err != nil {
		t.Fatal(err)
	}
	s, err := parseSkill(0, 297, doc.Path, doc, true)
	if err != nil {
		t.Fatal(err)
	}
	if s.LevelInterval != 3 || s.FixedLevelInterval != 5 || s.FixedLevelForCharacter(90) != 9 {
		t.Fatalf("automatic growth changed: %+v", s)
	}
}
