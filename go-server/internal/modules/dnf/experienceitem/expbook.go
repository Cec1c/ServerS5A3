package experienceitem

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"longheng.io/server/internal/modules/dnf/pvf"
)

// expBookUseWav is the [use wav] value shared by the classic character
// experience books (stackable/book_exp1.stk … book_exp6.stk).
const expBookUseWav = "EXPERIENCE_UP_ITEM"

// expBookExplainPattern matches the CN explain line of those books:
// "使用后， 可以增加10000000点经验值。"
var expBookExplainPattern = regexp.MustCompile(`增加\s*([0-9]{1,9})\s*点经验值`)

// ParseExperienceBook recognizes the legacy "增加N经验值的书" family.
//
// Those items carry no [increase status type] section at all, so ParseCapsule
// reports found=false and ENUM_CMDPACKET_INCREASE_STATUS answered a generic
// 未知错误 when the book was used. The granted amount exists only in the
// localized text, so the family is identified by [use wav] EXPERIENCE_UP_ITEM
// plus an "增加N点经验值" line.
//
// PVP (pvp_point*.stk) and guild (book_expguild*.stk) experience books use
// different [use wav] values and wording, so they stay out of this path until
// their own ledgers are implemented.
func ParseExperienceBook(id int64, doc *pvf.Document) (Capsule, bool, error) {
	if doc == nil || id <= 0 {
		return Capsule{}, false, nil
	}
	wavTokens, found, err := uniqueSectionTokens(doc, "use wav")
	if err != nil || !found || len(wavTokens) != 1 || !isTextToken(wavTokens[0]) {
		return Capsule{}, false, nil
	}
	if !strings.EqualFold(strings.TrimSpace(wavTokens[0].Value), expBookUseWav) {
		return Capsule{}, false, nil
	}
	explain, _ := expBookSectionText(doc, "explain")
	if strings.Contains(explain, "决斗") || strings.Contains(explain, "公会") {
		return Capsule{}, false, nil
	}
	amount, ok := parseExpBookAmount(explain)
	if !ok {
		name, _ := expBookSectionText(doc, "name")
		amount, ok = parseExpBookAmount(name)
	}
	if !ok {
		return Capsule{}, false, nil
	}
	capsule := Capsule{
		ItemID:       id,
		PVFPath:      doc.Path,
		Kind:         CapsuleFixed,
		Amount:       amount,
		MinimumLevel: 1,
		MaximumLevel: 255,
		Jobs:         []string{"[all]"},
	}
	if err := capsule.Validate(); err != nil {
		return Capsule{}, true, err
	}
	return capsule, true, nil
}

func expBookSectionText(doc *pvf.Document, name string) (string, error) {
	tokens, found, err := uniqueSectionTokens(doc, name)
	if err != nil || !found {
		return "", fmt.Errorf("%w: section %s", ErrCapsule, name)
	}
	var text strings.Builder
	for _, token := range tokens {
		if !isTextToken(token) {
			continue
		}
		text.WriteString(token.Value)
		text.WriteByte(' ')
	}
	return text.String(), nil
}

func parseExpBookAmount(text string) (uint32, bool) {
	match := expBookExplainPattern.FindStringSubmatch(text)
	if match == nil {
		return 0, false
	}
	value, err := strconv.ParseUint(match[1], 10, 32)
	if err != nil || value == 0 {
		return 0, false
	}
	return uint32(value), true
}
