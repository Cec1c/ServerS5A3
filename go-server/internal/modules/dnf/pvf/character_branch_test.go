package pvf

import (
	"context"
	"fmt"
	"testing"
)

type characterBranchSource map[string]string

func (s characterBranchSource) ReadText(name string) (string, error) {
	text, ok := s[name]
	if !ok {
		return "", fmt.Errorf("missing fixture %s", name)
	}
	return text, nil
}

func TestCharacterBranchUsesListedJobAndOneBasedSection(t *testing.T) {
	for _, tc := range []struct {
		name, list, text string
		want             bool
	}{
		{"four branches", "0 `male.chr`", "[growtype 5]\n", false},
		{"fifth branch", "0 `male.chr`", "[growtype 6]\n[skill]\n305 1 281 1 282 1 283 1\n[/skill]\n", true},
		{"empty sixth section", "0 `male.chr`", "[growtype 6]\n", false},
		// The real Pack A sixth section contains these old Asura grants.
		{"legacy Asura", "0 `male.chr`", "[growtype 6]\n[skill]\n8 1 25 1 65 1 20 1 94 1 27 1 33 1 37 1 56 1 187 1\n[/skill]\n", false},
		{"other branch grants", "0 `male.chr`", "[growtype 5]\n[skill]\n305 1 281 1 282 1 283 1\n[/skill]\n[growtype 6]\n", false},
		{"awakening only", "0 `male.chr`", "[growtype 6]\n[awakening 1]\n[skill]\n305 1 281 1 282 1 283 1\n[/skill]\n", false},
		{"display only", "0 `male.chr`", "[growtype 6]\n[show skill]\n305 1 281 1 282 1 283 1\n[/show skill]\n", false},
		{"quoted grants", "0 `male.chr`", "[growtype 6]\n[skill]\n`305 1 281 1 282 1 283 1`\n[/skill]\n", false},
		{"zero grant", "0 `male.chr`", "[growtype 6]\n[skill]\n305 1 281 0 282 1 283 1\n[/skill]\n", false},
		{"IDs in level slots", "0 `male.chr`", "[growtype 6]\n[skill]\n1 305 2 281 3 282 4 283\n[/skill]\n", false},
		{"incomplete signature", "0 `male.chr`", "[growtype 6]\n[skill]\n305 1 281 1 282 1\n[/skill]\n", false},
		{"other job", "1 `male.chr`", "[growtype 6]\n", false},
		{"comment", "0 `male.chr`", "// [growtype 6]\n[growtype 5]\n", false},
		{"name only", "0 `male.chr`", "[growtype name]\n`[growtype 6]`\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := characterBranchSource{CharacterList: tc.list, "character/male.chr": tc.text}
			index, err := Build(context.Background(), source, BuildOptions{Lists: []string{CharacterList}})
			if err != nil {
				t.Fatal(err)
			}
			if got := index.HasCharacterBranch(0, 5); got != tc.want {
				t.Fatalf("branch=%t want=%t", got, tc.want)
			}
		})
	}
	var missing *Index
	if missing.HasCharacterBranch(0, 5) || (&Index{}).HasCharacterBranch(0, 5) {
		t.Fatal("missing catalog enabled branch")
	}
}
