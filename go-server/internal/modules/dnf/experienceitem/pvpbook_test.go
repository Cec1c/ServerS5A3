package experienceitem

import (
	"testing"

	"longheng.io/server/internal/modules/dnf/pvf"
)

func pvpBookDocument(t *testing.T, explain string) *pvf.Document {
	t.Helper()
	doc, err := pvf.Parse("stackable/10093001/10093724.stk", "[name]\n`经验值之书 (50000点)`\n[explain]\n`"+explain+"`\n[use wav]\n`ABILITY_UP_ITEM`\n[stackable type]\n`[etc]`\t1\n")
	if err != nil {
		t.Fatalf("parse pvp book: %v", err)
	}
	return doc
}

func TestParsePVPBookAmount(t *testing.T) {
	doc := pvpBookDocument(t, "使用后， 可以增加50000点决斗经验值。")
	amount, found, err := ParsePVPBook(10093724, doc)
	if err != nil || !found {
		t.Fatalf("ParsePVPBook found=%v err=%v", found, err)
	}
	if amount != 50000 {
		t.Fatalf("amount = %d, want 50000", amount)
	}
}

func TestParsePVPBookRejectsCharacterAndGuildBooks(t *testing.T) {
	character, err := pvf.Parse("stackable/book_exp6.stk", "[name]\n`增加10000000经验值的书`\n[explain]\n`使用后， 可以增加10000000点经验值。`\n[use wav]\n`EXPERIENCE_UP_ITEM`\n")
	if err != nil {
		t.Fatalf("parse character book: %v", err)
	}
	if _, found, _ := ParsePVPBook(1232, character); found {
		t.Fatal("character book must not be recognized as a duel book")
	}
	guild := pvpBookDocument(t, "使用后， 可以增加500点公会经验值。")
	if _, found, _ := ParsePVPBook(1200, guild); found {
		t.Fatal("guild wording must not be recognized as a duel book")
	}
}

func TestDuelGradeForLadder(t *testing.T) {
	bounds := []uint32{0, 12000, 27000, 60000}
	cases := []struct{ exp, want int64 }{{0, 0}, {11999, 0}, {12000, 1}, {26999, 1}, {27000, 2}, {59_999, 2}, {60_000, 2}, {9_999_999, 2}}
	for _, c := range cases {
		if got := duelGradeFor(bounds, c.exp); got != c.want {
			t.Fatalf("duelGradeFor(%d) = %d, want %d", c.exp, got, c.want)
		}
	}
}
