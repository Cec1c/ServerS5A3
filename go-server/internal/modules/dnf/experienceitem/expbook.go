package experienceitem

import (
	"regexp"
	"strconv"
	"strings"

	"longheng.io/server/internal/modules/dnf/pvf"
)

var characterExperienceBookPaths = map[int64]string{
	1034: "stackable/book_exp1.stk",
	1035: "stackable/book_exp2.stk",
	1036: "stackable/book_exp3.stk",
	1037: "stackable/book_exp4.stk",
	1231: "stackable/book_exp5.stk",
	1232: "stackable/book_exp6.stk",
}

var expBookExplainPattern = regexp.MustCompile(`增加\s*([0-9]{1,9})\s*点经验值`)

// ParseExperienceBook recognizes the six classic fixed experience books.
func ParseExperienceBook(id int64, doc *pvf.Document) (Capsule, bool, error) {
	if !matchesBookPath(doc, characterExperienceBookPaths[id]) {
		return Capsule{}, false, nil
	}
	wav, found, err := uniqueSectionTokens(doc, "use wav")
	if err != nil || !found || len(wav) != 1 || !isTextToken(wav[0]) || !strings.EqualFold(strings.TrimSpace(wav[0].Value), "EXPERIENCE_UP_ITEM") {
		return Capsule{}, false, nil
	}
	_, hasStatus, err := uniqueSectionTokens(doc, "increase status type")
	if hasStatus || err != nil {
		return Capsule{}, false, nil
	}
	amount, ok := parseBookAmount(doc, expBookExplainPattern)
	if !ok {
		return Capsule{}, false, nil
	}
	definition, err := parseCapsuleDefinition(id, doc, Capsule{Kind: CapsuleFixed, Amount: amount})
	return definition, true, err
}

func matchesBookPath(doc *pvf.Document, path string) bool {
	return doc != nil && path != "" && strings.EqualFold(strings.ReplaceAll(doc.Path, "\\", "/"), path)
}

func parseBookAmount(doc *pvf.Document, pattern *regexp.Regexp) (uint32, bool) {
	tokens, found, err := uniqueSectionTokens(doc, "explain")
	if err != nil || !found || len(tokens) != 1 || !isTextToken(tokens[0]) {
		return 0, false
	}
	matches := pattern.FindAllStringSubmatch(tokens[0].Value, 2)
	if len(matches) != 1 {
		return 0, false
	}
	amount, err := strconv.ParseUint(matches[0][1], 10, 32)
	return uint32(amount), err == nil && amount > 0
}
