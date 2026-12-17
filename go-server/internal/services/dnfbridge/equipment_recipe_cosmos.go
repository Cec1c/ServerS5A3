package dnfbridge

import (
	"fmt"
	"strings"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

// 当前 PVF 中 18 张超时空首饰升级制作图（490007857..490007874，涵盖黑洞湮灭与白洞创生两套）
// 均把暗物质兑换价（490007850 x48）写在 [need material]，把 op25 实际制作配方写在
// [input item]（1件对应恍惚/无尽/天空首饰 + 3张小铁柱火炉券 10000224 + 500金色小晶块 3262 +
// 14史诗灵魂 10158124 + 20精炼时空石 10158964）→ [output item]（1件超时空首饰），
// 并声明 [maintain ability] normal、[maintain socket stat] 与 [minimum itemmaking level] <部位> 8。
// 仅按完整文档形状放行这 18 张制作图的购买价 [need material]，不放宽其他未证设计图的通用门禁。
func currentCosmosAccessoryOwnedUpgradeShopPrice(entry equipmentRecipeEntry, document *dnfpvf.Document) (bool, error) {
	tokens, present, err := currentEquipmentRecipeCompoundQualificationTokens(document, "need material")
	if !present && err == nil && len(entry.ExtraMaterials) == 0 {
		return false, nil
	}
	reject := func() (bool, error) {
		return false, fmt.Errorf("%w: need_material_semantics_unproven", errCurrentEquipmentRecipeCompoundUnsupported)
	}
	rejectShape := func(detail string) (bool, error) {
		return false, fmt.Errorf("%w: cosmos_accessory_shape_invalid:%s", errCurrentEquipmentRecipeCompoundUnsupported, detail)
	}
	if err != nil || !present || len(tokens) != 2 || len(entry.ExtraMaterials) != 1 ||
		tokens[0].Kind != dnfpvf.TokenInt || tokens[1].Kind != dnfpvf.TokenInt ||
		tokens[0].Int != 490007850 || tokens[1].Int != 48 ||
		entry.ExtraMaterials[0] != (equipmentRecipeItemStack{ItemID: 490007850, Count: 48}) {
		return reject()
	}
	for _, section := range document.Sections {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(section.Name), "/"), "usable datetime") {
			return reject()
		}
	}
	shape, found := currentCosmosAccessoryUpgradeShapes[entry.ItemID]
	if !found {
		return reject()
	}
	wantMaterials := []equipmentRecipeItemStack{
		{ItemID: shape.input, Count: 1},
		{ItemID: 10000224, Count: 3},
		{ItemID: 3262, Count: 500},
		{ItemID: 10158124, Count: 14},
		{ItemID: 10158964, Count: 20},
	}
	if entry.Kind != equipmentRecipeKindMaterialOutput || entry.MaintainAbility != "normal" ||
		!entry.MaintainSocketStat ||
		!entry.MinimumItemmakingFound || entry.MinimumItemmakingField != shape.makingField || entry.MinimumItemmakingLevel != 8 ||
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

type currentCosmosAccessoryUpgradeShape struct {
	input       int64
	output      int64
	makingField string
}

var currentCosmosAccessoryUpgradeShapes = map[int64]currentCosmosAccessoryUpgradeShape{
	// 黑洞湮灭 项链（引力 : 万物之拥 400300070）
	490007857: {100300733, 400300070, "amulet"}, // 氤氲之息
	490007858: {100300221, 400300070, "amulet"}, // 无尽贪食之影
	490007859: {100300732, 400300070, "amulet"}, // 天空的里程碑 - 阁道三
	// 白洞创生 项链（银河远航之帆 400300071）
	490007860: {100300733, 400300071, "amulet"}, // 氤氲之息
	490007861: {100300221, 400300071, "amulet"}, // 无尽贪食之影
	490007862: {100300732, 400300071, "amulet"}, // 天空的里程碑 - 阁道三
	// 黑洞湮灭 手镯（光 : 无垠之昼 400310070）
	490007863: {100312425, 400310070, "wrist"}, // 启明星的指引
	490007864: {100312103, 400310070, "wrist"}, // 无尽贪食之力
	490007865: {100312424, 400310070, "wrist"}, // 天空的灯塔 - 王良四
	// 白洞创生 手镯（北境星云 400310071）
	490007866: {100312425, 400310071, "wrist"}, // 启明星的指引
	490007867: {100312103, 400310071, "wrist"}, // 无尽贪食之力
	490007868: {100312424, 400310071, "wrist"}, // 天空的灯塔 - 王良四
	// 黑洞湮灭 戒指（暗 : 无限之夜 400320074）
	490007869: {100322294, 400320074, "ring"}, // 清泉流响
	490007870: {100321962, 400320074, "ring"}, // 无尽贪食之殇
	490007871: {100322293, 400320074, "ring"}, // 天空的引路人 - 王良一
	// 白洞创生 戒指（不息之风 400320075）
	490007872: {100322294, 400320075, "ring"}, // 清泉流响
	490007873: {100321962, 400320075, "ring"}, // 无尽贪食之殇
	490007874: {100322293, 400320075, "ring"}, // 天空的引路人 - 王良一
}
