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
		{"fifth branch", "0 `male.chr`", "[growtype 6]\n", true},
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
