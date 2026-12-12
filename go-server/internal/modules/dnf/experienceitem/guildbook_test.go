package experienceitem

import (
	"testing"

	"longheng.io/server/internal/modules/dnf/pvf"
)

func guildBookDocument(t *testing.T, name, explain string) *pvf.Document {
	t.Helper()
	doc, err := pvf.Parse("stackable/book_expguild1.stk", "[name]\n`"+name+"`\n[explain]\n`"+explain+"`\n[stackable type]\n`[etc]`\t0\n[move wav]\n`BOOK_TOUCH`\n")
	if err != nil {
		t.Fatalf("parse guild book: %v", err)
	}
	return doc
}

func TestParseGuildBookAmount(t *testing.T) {
	doc := guildBookDocument(t, "增加公会经验值的书 1", "使用后， 可以增加500点公会经验值。")
	amount, found, err := ParseGuildBook(1200, doc)
	if err != nil || !found {
		t.Fatalf("ParseGuildBook found=%v err=%v", found, err)
	}
	if amount != 500 {
		t.Fatalf("amount = %d, want 500", amount)
	}
}

func TestParseGuildBookAmountThree(t *testing.T) {
	doc := guildBookDocument(t, "增加公会经验值的书 3", "使用后， 可以增加2000点公会经验值。")
	doc.Path = "stackable/book_expguild3.stk"
	amount, found, err := ParseGuildBook(1202, doc)
	if err != nil || !found {
		t.Fatalf("ParseGuildBook found=%v err=%v", found, err)
	}
	if amount != 2000 {
		t.Fatalf("amount = %d, want 2000", amount)
	}
}

func TestParseGuildBookRejectsOtherFamilies(t *testing.T) {
	character := guildBookDocument(t, "增加10000000经验值的书", "使用后， 可以增加10000000点经验值。")
	if _, found, _ := ParseGuildBook(1232, character); found {
		t.Fatal("character book must not be recognized as a guild book")
	}
	duel := guildBookDocument(t, "经验值之书 (50000点)", "使用后， 可以增加50000点决斗经验值。")
	if _, found, _ := ParseGuildBook(10093724, duel); found {
		t.Fatal("duel book must not be recognized as a guild book")
	}
	// Event guild books carry an [action type] section instead of the
	// "增加N点公会经验值" explain line; they are not op30 consumables.
	action := guildBookDocument(t, "公会经验书", "[use action packet]\n1\n[action type]\n`[increase guild exp fund]` 1 2000\n")
	if _, found, _ := ParseGuildBook(10006240, action); found {
		t.Fatal("action-packet guild event book must not be recognized as an op30 book")
	}
}

func TestParseGuildBookRejectsActionOnVerifiedID(t *testing.T) {
	doc, err := pvf.Parse("stackable/book_expguild1.stk", "[explain]\n`增加500点公会经验值`\n[stackable type]\n`[etc]` 0\n[action type]\n`[increase guild exp fund]` 1 500\n[/action type]\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, found, _ := ParseGuildBook(1200, doc); found {
		t.Fatal("event action was treated as an experience grant")
	}
}
