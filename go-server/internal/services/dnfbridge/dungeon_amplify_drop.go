package dnfbridge

import (
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"

	"longheng.io/server/internal/modules/dnf/inventory"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

// 只存当前 PVF 的规则，不缓存单件装备的判定结果。
type dungeonAmplifyDropRules struct {
	minimum int64
	rates   [7]int64 // 与 currentAmplifyRarityIndex 的品级编号一致
}

func loadDungeonAmplifyDropRules(source dnfpvf.Source) (dungeonAmplifyDropRules, error) {
	var rules dungeonAmplifyDropRules
	doc, err := currentAmplifyItemDocument(source)
	if err != nil {
		return rules, err
	}
	var rates, level []dnfpvf.Token
	for _, section := range doc.Sections {
		switch strings.ToLower(strings.TrimSpace(section.Name)) {
		case "amplification rate by rarity":
			if rates != nil {
				return rules, fmt.Errorf("重复的 [amplification rate by rarity]")
			}
			rates = doc.Tokens[section.Start:section.End]
		case "equip level const":
			if level != nil {
				return rules, fmt.Errorf("重复的 [equip level const]")
			}
			level = doc.Tokens[section.Start:section.End]
		}
	}
	if len(level) != 1 || level[0].Kind != dnfpvf.TokenInt || level[0].Int <= 0 {
		return rules, fmt.Errorf("[equip level const] 缺失或无效")
	}
	if len(rates) != len(rules.rates) {
		return rules, fmt.Errorf("[amplification rate by rarity] 品级数为 %d，应为 %d", len(rates), len(rules.rates))
	}
	for i, token := range rates {
		if token.Kind != dnfpvf.TokenInt || token.Int < 0 || token.Int > currentDungeonDropDenominator {
			return dungeonAmplifyDropRules{}, fmt.Errorf("[amplification rate by rarity] 品级 %d 的概率无效", i)
		}
		rules.rates[i] = token.Int
	}
	rules.minimum = level[0].Int
	return rules, nil
}

func (r dungeonAmplifyDropRules) hit(item dungeonDropItemDefinition, draw func(int) int) bool {
	if item.Kind != dungeonDropItemEquipment || item.AmplifyForbidden || !inventory.AmplifyTargetEligible(item.MinimumLevel, item.Rarity, r.minimum) ||
		item.Rarity >= int64(len(r.rates)) {
		return false
	}
	// 称号、装扮、宠物和勋章等不走普通部位的净化。
	switch normalizeEquipmentPlacementPVFType(item.EquipmentType) {
	case "[weapon]", "[coat]", "[shoulder]", "[pants]", "[shoes]", "[waist]",
		"[amulet]", "[wrist]", "[ring]", "[support]", "[magic stone]", "[earring]":
		rate := r.rates[item.Rarity]
		return rate > 0 && int64(draw(currentDungeonDropDenominator)) < rate
	}
	return false
}

// 仅在怪物和深渊已选定新掉落时抽一次。独立抽取不改变房间掉落序列。
// 结果随实例进入地面账本，拾取、重发、玩家丢弃和普通发放均不再抽取。
func (c *pvfDungeonDropCatalog) resolveNewMonsterDrop(itemID uint32) (dungeonDropItemDefinition, error) {
	item, err := c.ResolveItem(itemID)
	if err != nil || item.Kind != dungeonDropItemEquipment {
		return item, err
	}
	c.amplifyDropOnce.Do(func() {
		rules, loadErr := loadDungeonAmplifyDropRules(c.source)
		if loadErr != nil {
			slog.Warn("异界气息掉落配置不可用，保留正常装备掉落", "文件", currentAmplifyItemPVFPath, "原因", loadErr)
			return
		}
		c.amplifyDropRules = rules
	})
	if c.amplifyDropRules.hit(item, rand.IntN) {
		item.DropAmplifyType = inventory.UnidentifiedAmplifyFlag
	}
	return item, nil
}
