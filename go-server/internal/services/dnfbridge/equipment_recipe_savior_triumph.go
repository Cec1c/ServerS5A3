package dnfbridge

import (
	"fmt"
	"strings"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

// 当前 PVF 中全部 37 张卢克团本「圣耀救赎」武器升级设计图（10159666..10159696 共 31 张带
// [maintain socket stat]，以及后补的 6 张光枪/暗矛/枪剑士武器 10300927、10300928、
// 10303385、10303405、10303659、10303731 不带 [maintain socket stat]）均把卢克商店
// 兑换价（精炼的时空石 10158964 x25）写在 [need material]，把 op25 实际升级配方写在
// [input item]（1把荒古遗尘武器 + 40精炼时空石 10158964 + 128魔岩石 10159623 +
// 50安徒恩神经细胞/升级材料 10157918）→ [output item]（1把对应圣耀救赎武器），
// 并声明 [maintain ability] normal。
// 仅按完整文档形状放行这 37 张设计图的购买价 [need material]，不放宽通用门禁。
func currentSaviorTriumphOwnedUpgradeShopPrice(entry equipmentRecipeEntry, document *dnfpvf.Document) (bool, error) {
	tokens, present, err := currentEquipmentRecipeCompoundQualificationTokens(document, "need material")
	if !present && err == nil && len(entry.ExtraMaterials) == 0 {
		return false, nil
	}
	reject := func() (bool, error) {
		return false, fmt.Errorf("%w: need_material_semantics_unproven", errCurrentEquipmentRecipeCompoundUnsupported)
	}
	rejectShape := func(detail string) (bool, error) {
		return false, fmt.Errorf("%w: savior_triumph_shape_invalid:%s", errCurrentEquipmentRecipeCompoundUnsupported, detail)
	}
	if err != nil || !present || len(tokens) != 2 || len(entry.ExtraMaterials) != 1 ||
		tokens[0].Kind != dnfpvf.TokenInt || tokens[1].Kind != dnfpvf.TokenInt ||
		tokens[0].Int != 10158964 || tokens[1].Int != 25 ||
		entry.ExtraMaterials[0] != (equipmentRecipeItemStack{ItemID: 10158964, Count: 25}) {
		return reject()
	}
	for _, section := range document.Sections {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(section.Name), "/"), "usable datetime") {
			return reject()
		}
	}
	shape, found := currentSaviorTriumphUpgradeShapes[entry.ItemID]
	if !found {
		return reject()
	}
	wantMaterials := []equipmentRecipeItemStack{
		{ItemID: shape.input, Count: 1},
		{ItemID: 10158964, Count: 40},
		{ItemID: 10159623, Count: 128},
		{ItemID: 10157918, Count: 50},
	}
	if entry.Kind != equipmentRecipeKindMaterialOutput || entry.MaintainAbility != "normal" ||
		entry.MaintainSocketStat != shape.maintainSocket || entry.MinimumItemmakingFound ||
		entry.GoldCostFound || entry.GoldCost != 0 || len(entry.ZeroCountPairs) != 0 ||
		len(entry.Materials) != len(wantMaterials) || len(entry.Outputs) != 1 {
		return rejectShape("entry")
	}
	if !equalEquipmentRecipeStacks(entry.Materials, wantMaterials) {
		return rejectShape("materials")
	}
	if entry.Outputs[0] != (equipmentRecipeItemStack{ItemID: shape.output, Count: 1}) {
		return rejectShape("output")
	}
	for _, field := range []struct {
		name string
		want []equipmentRecipeItemStack
	}{
		{"need material", entry.ExtraMaterials},
		{"input item", wantMaterials},
		{"output item", entry.Outputs},
	} {
		values, found, err := currentEquipmentRecipeCompoundQualificationTokens(document, field.name)
		if err != nil || !found || len(values) != len(field.want)*2 {
			return rejectShape("tokens:" + field.name)
		}
		closed := false
		for _, section := range document.Sections {
			if strings.EqualFold(strings.TrimSpace(section.Name), "/"+field.name) {
				closed = true
			}
		}
		if !closed {
			return rejectShape("close:" + field.name)
		}
		for i, want := range field.want {
			if values[2*i].Kind != dnfpvf.TokenInt || values[2*i+1].Kind != dnfpvf.TokenInt ||
				values[2*i].Int != want.ItemID || values[2*i+1].Int != want.Count {
				return rejectShape("pair:" + field.name)
			}
		}
	}
	return true, nil
}

type currentSaviorTriumphUpgradeShape struct {
	input          int64
	output         int64
	maintainSocket bool
}

var currentSaviorTriumphUpgradeShapes = map[int64]currentSaviorTriumphUpgradeShape{
	10159666: {109040091, 109040315, true},  // 圣耀救赎苦无
	10159667: {101000497, 101000728, true},  // 圣耀救赎短剑
	10159668: {101010653, 101010864, true},  // 圣耀救赎太刀
	10159669: {101020459, 101020674, true},  // 圣耀救赎钝器
	10159670: {101030517, 101030741, true},  // 圣耀救赎巨剑
	10159671: {101040332, 101040493, true},  // 圣耀救赎光剑
	10159672: {102000327, 102000514, true},  // 圣耀救赎手套
	10159673: {102010392, 102010577, true},  // 圣耀救赎臂铠
	10159674: {102020300, 102020483, true},  // 圣耀救赎利爪
	10159675: {102030331, 102030485, true},  // 圣耀救赎拳套
	10159676: {102040364, 102040548, true},  // 圣耀救赎东方棍
	10159677: {104000341, 104000549, true},  // 圣耀救赎左轮枪
	10159678: {104010322, 104010535, true},  // 圣耀救赎自动手枪
	10159679: {104020323, 104020533, true},  // 圣耀救赎步枪
	10159680: {104030327, 104030537, true},  // 圣耀救赎手炮
	10159681: {104040343, 104040553, true},  // 圣耀救赎手弩
	10159682: {106000279, 106000500, true},  // 圣耀救赎战矛
	10159683: {106010307, 106010528, true},  // 圣耀救赎棍棒
	10159684: {106020368, 106020573, true},  // 圣耀救赎魔杖
	10159685: {106030403, 106030605, true},  // 圣耀救赎法杖
	10159686: {106040284, 106040472, true},  // 圣耀救赎扫把
	10159687: {108000315, 108000466, true},  // 圣耀救赎十字架
	10159688: {108010285, 108010436, true},  // 圣耀救赎念珠
	10159689: {108020261, 108020420, true},  // 圣耀救赎图腾
	10159690: {108030320, 108030470, true},  // 圣耀救赎镰刀
	10159691: {108040275, 108040424, true},  // 圣耀救赎战斧
	10159692: {109000262, 109000482, true},  // 圣耀救赎匕首
	10159693: {109010251, 109010440, true},  // 圣耀救赎双剑
	10159694: {109030148, 109030332, true},  // 圣耀救赎手杖
	10159695: {114000096, 114000237, true},  // 圣耀救赎长枪
	10159696: {114010082, 114010216, true},  // 圣耀救赎战戟
	10300927: {114020120, 114020122, false}, // 圣耀救赎光枪
	10300928: {114030113, 114030116, false}, // 圣耀救赎暗矛
	10303385: {116010122, 116010125, false}, // 圣耀救赎小太刀
	10303405: {116020121, 116020122, false}, // 圣耀救赎重剑
	10303659: {116000144, 116000145, false}, // 圣耀救赎长刀
	10303731: {116030150, 116030152, false}, // 圣耀救赎源力剑
}
