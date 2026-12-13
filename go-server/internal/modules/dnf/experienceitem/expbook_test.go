package experienceitem

import (
	"testing"

	"longheng.io/server/internal/modules/dnf/pvf"
)

func parseExperienceBookTestDocument(t *testing.T, path, text string) *pvf.Document {
	t.Helper()
	doc, err := pvf.Parse(path, text)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// experienceBookFixture mirrors stackable/book_exp6.stk: a plain [etc] book
// with no [increase status type] section, only [use wav] and the explain text.
func experienceBookFixture(useWav, explain string) string {
	return "[name]\n`增加10000000经验值的书` \n" +
		"[explain]\n`" + explain + "` \n" +
		"[grade]\n1 \n" +
		"[attach type]\n`[trade]` \n" +
		"[usable job]\n`[all]`\n[/usable job]\n" +
		"[minimum level]\n1 \n" +
		"[stack limit]\n1000 \n" +
		"[stackable type]\n`[etc]` 1 \n" +
		"[use wav]\n`" + useWav + "` \n"
}

func TestParseExperienceBookRecognizesFlatAmount(t *testing.T) {
	doc := parseExperienceBookTestDocument(t, "stackable/book_exp6.stk",
		experienceBookFixture("EXPERIENCE_UP_ITEM", "使用后， 可以增加10000000点经验值。"))
	capsule, found, err := ParseExperienceBook(1232, doc)
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if capsule.Kind != CapsuleFixed || capsule.Amount != 10000000 {
		t.Fatalf("kind=%d amount=%d", capsule.Kind, capsule.Amount)
	}
	if capsule.PVFPath != "stackable/book_exp6.stk" || capsule.MinimumLevel != 1 || capsule.MaximumLevel != 255 {
		t.Fatalf("unexpected definition: %+v", capsule)
	}
	if len(capsule.Jobs) != 1 || capsule.Jobs[0] != "[all]" {
		t.Fatalf("jobs=%v", capsule.Jobs)
	}
}

func TestParseExperienceBookRejectsOtherUseWav(t *testing.T) {
	cases := []struct {
		name   string
		useWav string
		text   string
	}{
		{"pvp book", "ABILITY_UP_ITEM", "使用后， 可以增加50000点决斗经验值。"},
		{"no use wav", "", "使用后， 可以增加1000点经验值。"},
		{"no amount", "EXPERIENCE_UP_ITEM", "使用后， 获得少量经验值。"},
	}
	for _, test := range cases {
		path := "stackable/book_exp2.stk"
		fixture := experienceBookFixture(test.useWav, test.text)
		if test.useWav == "" {
			fixture = "[name]\n`增加1000经验值的书` \n[explain]\n`" + test.text + "` \n[stackable type]\n`[etc]` 1 \n"
		}
		doc := parseExperienceBookTestDocument(t, path, fixture)
		if capsule, found, err := ParseExperienceBook(1035, doc); found || err != nil {
			t.Fatalf("%s: found=%v err=%v capsule=%+v", test.name, found, err, capsule)
		}
	}
}

func TestParseExperienceBookRejectsGuildBook(t *testing.T) {
	doc := parseExperienceBookTestDocument(t, "stackable/book_expguild1.stk",
		experienceBookFixture("EXPERIENCE_UP_ITEM", "使用后， 可以增加1000点公会经验值。"))
	if capsule, found, err := ParseExperienceBook(1200, doc); found || err != nil {
		t.Fatalf("found=%v err=%v capsule=%+v", found, err, capsule)
	}
}

func TestParseExperienceBookIgnoresCapsules(t *testing.T) {
	doc := parseExperienceBookTestDocument(t, "stackable/event/capsule.stk",
		"[name]\n`ignored` \n[stackable type]\n`[etc]` 0\n[increase status type]\n`[expUp]` 30000\n[/increase status type]\n")
	if capsule, found, err := ParseExperienceBook(2749896, doc); found || err != nil {
		t.Fatalf("found=%v err=%v capsule=%+v", found, err, capsule)
	}
}

func TestParseExperienceBookRequiresVerifiedPairAndUniqueAmount(t *testing.T) {
	for _, tc := range []struct {
		id            int64
		path, explain string
	}{
		{2000, "stackable/book_exp1.stk", "增加100点经验值"},
		{1035, "stackable/book_exp1.stk", "增加100点经验值"},
		{1034, "stackable/event/book_exp1.stk", "增加100点经验值"},
		{1034, "stackable/book_exp1.stk", "增加100点经验值，增加200点经验值"},
	} {
		doc := parseExperienceBookTestDocument(t, tc.path, experienceBookFixture("EXPERIENCE_UP_ITEM", tc.explain))
		if _, found, err := ParseExperienceBook(tc.id, doc); found && err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}
