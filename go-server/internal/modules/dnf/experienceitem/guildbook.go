package experienceitem

import (
	"regexp"
	"strconv"
	"strings"

	"longheng.io/server/internal/modules/dnf/pvf"
)

// guildBookExplainPattern matches the CN explain line of the guild experience
// books (stackable/book_expguild1..3.stk):
// "使用后， 可以增加500点公会经验值。"
var guildBookExplainPattern = regexp.MustCompile(`增加\s*([0-9]{1,9})\s*点公会经验值`)

// ParseGuildBook recognizes the guild experience book family.
//
// Those rows are `[stackable type] [etc]` with no [use wav] and no
// [increase status type] section, so nothing generic can classify them:
// ENUM_CMDPACKET_INCREASE_STATUS answered the generic 未知错误 and op44 (use
// stackable) requires a [waste] row those books do not have. Recognition is
// therefore the [name] / explain pair from the runtime PVF:
// "增加公会经验值的书 N" plus "增加N点公会经验值".
//
// The granted amount exists only in that localized text: the runtime PVF has
// no guild level ladder, so the ladder lives in modules/dnf/guild and the book
// only contributes raw guild experience.
func ParseGuildBook(id int64, doc *pvf.Document) (uint32, bool, error) {
	if doc == nil || id <= 0 {
		return 0, false, nil
	}
	name, _ := expBookSectionText(doc, "name")
	explain, _ := expBookSectionText(doc, "explain")
	if strings.Contains(name, "决斗") || strings.Contains(explain, "决斗") {
		return 0, false, nil
	}
	if !strings.Contains(name, "公会经验") && !strings.Contains(explain, "公会经验") {
		return 0, false, nil
	}
	match := guildBookExplainPattern.FindStringSubmatch(explain)
	if match == nil {
		return 0, false, nil
	}
	value, err := strconv.ParseUint(match[1], 10, 32)
	if err != nil || value == 0 {
		return 0, false, nil
	}
	return uint32(value), true, nil
}
