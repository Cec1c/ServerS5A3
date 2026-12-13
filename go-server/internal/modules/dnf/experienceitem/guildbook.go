package experienceitem

import (
	"regexp"

	"longheng.io/server/internal/modules/dnf/pvf"
)

var guildExperienceBookPaths = map[int64]string{
	1200: "stackable/book_expguild1.stk",
	1201: "stackable/book_expguild2.stk",
	1202: "stackable/book_expguild3.stk",
}

var guildBookExplainPattern = regexp.MustCompile(`增加\s*([0-9]{1,9})\s*点公会经验值`)

func IsGuildBookItemID(id int64) bool {
	return guildExperienceBookPaths[id] != ""
}

func ParseGuildBook(id int64, doc *pvf.Document) (uint32, bool, error) {
	if !matchesBookPath(doc, guildExperienceBookPaths[id]) || !isPlainExperienceBook(doc) {
		return 0, false, nil
	}
	amount, found := parseBookAmount(doc, guildBookExplainPattern)
	return amount, found, nil
}
