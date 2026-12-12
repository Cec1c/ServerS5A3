package dnfbridge

import (
	"math"
	"strings"

	dnffame "longheng.io/server/internal/modules/dnf/fame"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

type fameEnchantCacheKey struct {
	cardID  uint32
	upgrade int
}

// fameResolveEnchantStats 从 PVF 附魔卡或宝珠脚本解析当前升级档位对应的实际战斗属性。
// 若传入的是宝珠（含 [monster card id]），会自动解析所指向的怪物卡片；
// 解析时忽略 [pvp]...[/pvp] 段，并严格按 [enchant index] 匹配当前实际属性数值。
func (s *Service) fameResolveEnchantStats(catalog *pvfDungeonDropCatalog, cardID uint32, upgrade int) dnffame.EnchantStats {
	if s == nil || catalog == nil || catalog.source == nil || cardID == 0 {
		return dnffame.EnchantStats{}
	}
	if upgrade < 0 {
		upgrade = 0
	}
	key := fameEnchantCacheKey{cardID: cardID, upgrade: upgrade}
	s.fameEnchantMu.Lock()
	if s.fameEnchantCache != nil {
		if cached, ok := s.fameEnchantCache[key]; ok {
			s.fameEnchantMu.Unlock()
			return cached
		}
	}
	s.fameEnchantMu.Unlock()

	stats := resolveFameEnchantStatsFromPVF(catalog, cardID, upgrade)

	s.fameEnchantMu.Lock()
	if s.fameEnchantCache == nil {
		s.fameEnchantCache = make(map[fameEnchantCacheKey]dnffame.EnchantStats)
	}
	s.fameEnchantCache[key] = stats
	s.fameEnchantMu.Unlock()
	return stats
}

func resolveFameEnchantStatsFromPVF(catalog *pvfDungeonDropCatalog, cardID uint32, upgrade int) dnffame.EnchantStats {
	def, err := catalog.ResolveItem(cardID)
	if err != nil || strings.TrimSpace(def.PVFPath) == "" {
		return dnffame.EnchantStats{}
	}
	text, err := catalog.source.ReadText(def.PVFPath)
	if err != nil {
		return dnffame.EnchantStats{}
	}
	doc, err := dnfpvf.Parse(def.PVFPath, text)
	if err != nil {
		return dnffame.EnchantStats{}
	}
	// 若是宝珠（[enchant waste]），跳转到其 [monster card id] 对应的卡片文档。
	if linkedCardID, ok := doc.Int("monster card id"); ok && linkedCardID > 0 && linkedCardID <= math.MaxUint32 && uint32(linkedCardID) != cardID {
		if linkedDef, err := catalog.ResolveItem(uint32(linkedCardID)); err == nil && strings.TrimSpace(linkedDef.PVFPath) != "" {
			if linkedText, err := catalog.source.ReadText(linkedDef.PVFPath); err == nil {
				if linkedDoc, err := dnfpvf.Parse(linkedDef.PVFPath, linkedText); err == nil {
					doc = linkedDoc
					text = linkedText
				}
			}
		}
	}
	return parseFameEnchantStatsFromText(text, upgrade)
}

// parseFameEnchantStatsFromText 解析卡片文本中指定 [enchant index]（或顶层 [enchant]）的 PvE 实际属性。
func parseFameEnchantStatsFromText(text string, upgrade int) dnffame.EnchantStats {
	block, ok := extractEnchantIndexBlock(text, upgrade)
	if !ok {
		return dnffame.EnchantStats{}
	}
	block = stripPVPSections(block)
	doc, err := dnfpvf.Parse("enchant_block.stk", block)
	if err != nil {
		return dnffame.EnchantStats{}
	}

	var stats dnffame.EnchantStats
	stats.Resolved = true

	// 1. 属强：全属强 + 单属强（火/冰/光/暗）
	if v := firstPositiveInt(doc, "all elemental attack"); v > 0 {
		stats.AllElementalAttack = v
	}
	singles := [4]int{
		firstPositiveInt(doc, "fire attack"),
		firstPositiveInt(doc, "water attack"),
		firstPositiveInt(doc, "light attack"),
		firstPositiveInt(doc, "dark attack"),
	}
	maxSingle := 0
	for _, v := range singles {
		if v > maxSingle {
			maxSingle = v
		}
	}
	if maxSingle > 0 {
		stats.MaxSingleElemental = maxSingle
		for _, v := range singles {
			if v == maxSingle {
				stats.MaxSingleElemCount++
			}
		}
	}

	// 2. 物理/魔法/独立攻击力
	eqPhys := firstPositiveInt(doc, "equipment physical attack")
	eqMag := firstPositiveInt(doc, "equipment magical attack")
	sepAtk := firstPositiveInt(doc, "separate attack")
	stats.EquipAttack = max(eqPhys, eqMag)
	stats.SeparateAttack = sepAtk
	if eqPhys > 0 && eqMag > 0 {
		stats.SecondaryAttack = min(eqPhys, eqMag)
	} else if stats.EquipAttack > 0 && sepAtk > 0 {
		stats.SecondaryAttack = min(stats.EquipAttack, sepAtk)
	}

	// 3. 四维（力量/智力/体力/精神，PVF 卡片中分别为 physical/magical attack/defense）
	primaries := [4]int{
		firstPositiveInt(doc, "physical attack"),
		firstPositiveInt(doc, "magical attack"),
		firstPositiveInt(doc, "physical defense"),
		firstPositiveInt(doc, "magical defense"),
	}
	maxPrim, sumPrim := 0, 0
	for _, v := range primaries {
		if v > maxPrim {
			maxPrim = v
		}
		sumPrim += v
	}
	stats.PrimaryStat = maxPrim
	if sumPrim > maxPrim {
		stats.ExtraPrimaryStats = sumPrim - maxPrim
	}

	// 4. 物理/魔法暴击率（支持整数或浮点）
	physCrit := firstPositiveFloat(doc, "physical critical hit")
	magCrit := firstPositiveFloat(doc, "magical critical hit")
	stats.Critical = math.Max(physCrit, magCrit)

	// 5. 技能等级加成（[skill levelup] 或 [all skill item]）
	stats.SkillLevelUp = parseEnchantSkillLevelUp(doc)

	// 6. 属性攻击赋予
	if _, ok := doc.Section("elemental property"); ok {
		stats.HasElementalInflict = true
	}

	// 7. 其他有效辅助属性
	for _, tag := range []string{
		"attack speed", "cast speed", "move speed",
		"hp max", "mp max", "attack success", "stuck",
		"hit recovery", "jump power", "add absolute damage",
		"fire resistance", "water resistance", "light resistance", "dark resistance",
		"all elemental resistance",
	} {
		if firstPositiveFloat(doc, tag) > 0 {
			stats.HasUtilityStat = true
			break
		}
	}

	return stats
}

func extractEnchantIndexBlock(text string, upgrade int) (string, bool) {
	lower := strings.ToLower(text)
	if tblStart := strings.Index(lower, "[enchant table]"); tblStart >= 0 {
		sub := text[tblStart+len("[enchant table]"):]
		subLower := lower[tblStart+len("[enchant table]"):]
		if tblEnd := strings.Index(subLower, "[/enchant table]"); tblEnd >= 0 {
			sub = sub[:tblEnd]
			subLower = subLower[:tblEnd]
		}
		type idxBlock struct {
			idx  int
			body string
		}
		var blocks []idxBlock
		pos := 0
		for {
			rel := strings.Index(subLower[pos:], "[enchant index]")
			if rel < 0 {
				break
			}
			bStart := pos + rel + len("[enchant index]")
			bEndRel := strings.Index(subLower[bStart:], "[/enchant index]")
			var chunk string
			if bEndRel >= 0 {
				chunk = sub[bStart : bStart+bEndRel]
				pos = bStart + bEndRel + len("[/enchant index]")
			} else {
				chunk = sub[bStart:]
				pos = len(sub)
			}
			// 第一个整数是 index 号
			idxVal, rest, ok := parseLeadingInt(chunk)
			if ok {
				blocks = append(blocks, idxBlock{idx: idxVal, body: rest})
			}
		}
		if len(blocks) == 0 {
			return "", false
		}
		// 精确匹配 upgrade；若 upgrade 超出最大档位则取不超过 upgrade 的最大档位，否则取最小档位。
		best := blocks[0]
		foundLE := false
		for _, b := range blocks {
			if b.idx == upgrade {
				return b.body, true
			}
			if b.idx <= upgrade && (!foundLE || b.idx > best.idx) {
				best = b
				foundLE = true
			}
		}
		return best.body, true
	}
	if encStart := strings.Index(lower, "[enchant]"); encStart >= 0 {
		sub := text[encStart+len("[enchant]"):]
		subLower := lower[encStart+len("[enchant]"):]
		if encEnd := strings.Index(subLower, "[/enchant]"); encEnd >= 0 {
			sub = sub[:encEnd]
		}
		return sub, true
	}
	return "", false
}

func stripPVPSections(text string) string {
	var b strings.Builder
	lower := strings.ToLower(text)
	pos := 0
	for {
		start := strings.Index(lower[pos:], "[pvp]")
		if start < 0 {
			b.WriteString(text[pos:])
			break
		}
		b.WriteString(text[pos : pos+start])
		after := pos + start + len("[pvp]")
		end := strings.Index(lower[after:], "[/pvp]")
		if end < 0 {
			break
		}
		pos = after + end + len("[/pvp]")
	}
	return b.String()
}

func parseLeadingInt(s string) (int, string, bool) {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
		i++
	}
	start := i
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
		digits++
	}
	if digits == 0 {
		return 0, s, false
	}
	val := 0
	neg := s[start] == '-'
	k := start
	if s[k] == '+' || s[k] == '-' {
		k++
	}
	for ; k < i; k++ {
		val = val*10 + int(s[k]-'0')
	}
	if neg {
		val = -val
	}
	return val, s[i:], true
}

func firstPositiveInt(doc *dnfpvf.Document, section string) int {
	tokens, ok := doc.Section(section)
	if !ok {
		return 0
	}
	best := 0
	for _, tok := range tokens {
		switch tok.Kind {
		case dnfpvf.TokenInt:
			if int(tok.Int) > best {
				best = int(tok.Int)
			}
		case dnfpvf.TokenFloat:
			if v := int(math.Round(tok.Float)); v > best {
				best = v
			}
		}
	}
	return best
}

func firstPositiveFloat(doc *dnfpvf.Document, section string) float64 {
	tokens, ok := doc.Section(section)
	if !ok {
		return 0
	}
	best := 0.0
	for _, tok := range tokens {
		switch tok.Kind {
		case dnfpvf.TokenFloat:
			if tok.Float > best {
				best = tok.Float
			}
		case dnfpvf.TokenInt:
			if float64(tok.Int) > best {
				best = float64(tok.Int)
			}
		}
	}
	return best
}

func parseEnchantSkillLevelUp(doc *dnfpvf.Document) int {
	levels := 0
	// [skill levelup] 每 3 个 token 为一组：<jobText> <skillID> <deltaLevel>
	if tokens, ok := doc.Section("skill levelup"); ok {
		maxDelta := 0
		for i := 0; i+2 < len(tokens); i += 3 {
			if tokens[i+2].Kind == dnfpvf.TokenInt && int(tokens[i+2].Int) > maxDelta {
				maxDelta = int(tokens[i+2].Int)
			}
		}
		if maxDelta > levels {
			levels = maxDelta
		}
	}
	// [all skill item]（如春节/国庆 1~50 级技能宝珠）：取最高等级加成，按 2 级档位折算（如 +1 全技能宝珠 >= 单技能 +2）。
	if tokens, ok := doc.Section("skill level"); ok {
		for _, tok := range tokens {
			if tok.Kind == dnfpvf.TokenInt && int(tok.Int) > 0 {
				if v := int(tok.Int) + 1; v > levels {
					levels = v
				}
			}
		}
	} else if _, ok := doc.Section("all skill item"); ok && levels == 0 {
		levels = 2
	}
	return levels
}
