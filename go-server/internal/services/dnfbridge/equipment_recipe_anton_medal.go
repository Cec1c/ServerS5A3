package dnfbridge

import (
	"fmt"
	"strings"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

// 当前 PVF 中 6 张安徒恩商店（wuun_raid.shp）勋章首饰升级设计图
// （安徒恩的征伐勋章 10095691..10095693、天界守护者的勋章 10095694..10095696）
// 均把乌恩商店兑换价（安徒恩的神经细胞 10093971 x175）写在 [need material]，
// 把 op25 实际升级配方写在 [input item]（1件对应原首饰 + 210魔能石 10093972 +
// 500材料 3160 + 500材料 3167 + 1小铁柱火炉券 10000224）→ [output item]，
// 并声明 [maintain ability] normal、[minimum itemmaking level] <部位> 8 与空 [need skill]。
// 仅按完整文档形状放行这 6 张设计图的购买价 [need material]，不放宽通用门禁。
func currentAntonMedalOwnedUpgradeShopPrice(entry equipmentRecipeEntry, document *dnfpvf.Document) (bool, error) {
	tokens, present, err := currentEquipmentRecipeCompoundQualificationTokens(document, "need material")
	if !present && err == nil && len(entry.ExtraMaterials) == 0 {
		return false, nil
	}
	reject := func() (bool, error) {
		return false, fmt.Errorf("%w: need_material_semantics_unproven", errCurrentEquipmentRecipeCompoundUnsupported)
	}
	rejectShape := func(detail string) (bool, error) {
		return false, fmt.Errorf("%w: anton_medal_shape_invalid:%s", errCurrentEquipmentRecipeCompoundUnsupported, detail)
	}
	if err != nil || !present || len(tokens) != 2 || len(entry.ExtraMaterials) != 1 ||
		tokens[0].Kind != dnfpvf.TokenInt || tokens[1].Kind != dnfpvf.TokenInt ||
		tokens[0].Int != 10093971 || tokens[1].Int != 175 ||
		entry.ExtraMaterials[0] != (equipmentRecipeItemStack{ItemID: 10093971, Count: 175}) {
		return reject()
	}
	for _, section := range document.Sections {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(section.Name), "/"), "usable datetime") {
			return reject()
		}
	}
	shape, found := currentAntonMedalUpgradeShapes[entry.ItemID]
	if !found {
		return reject()
	}
	wantMaterials := []equipmentRecipeItemStack{
		{ItemID: shape.input, Count: 1},
		{ItemID: 10093972, Count: 210},
		{ItemID: 3160, Count: 500},
		{ItemID: 3167, Count: 500},
		{ItemID: 10000224, Count: 1},
	}
	if entry.Kind != equipmentRecipeKindMaterialOutput || entry.MaintainAbility != "normal" ||
		entry.MaintainSocketStat ||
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

type currentAntonMedalUpgradeShape struct {
	input       int64
	output      int64
	makingField string
}

var currentAntonMedalUpgradeShapes = map[int64]currentAntonMedalUpgradeShape{
	10095691: {100300210, 100300214, "amulet"}, // 安徒恩的征伐勋章 - 项链
	10095692: {100312093, 100312097, "wrist"},  // 安徒恩的征伐勋章 - 手镯
	10095693: {100321948, 100321956, "ring"},   // 安徒恩的征伐勋章 - 戒指
	10095694: {100300211, 100300215, "amulet"}, // 天界守护者的勋章 - 项链
	10095695: {100312094, 100312098, "wrist"},  // 天界守护者的勋章 - 手镯
	10095696: {100321949, 100321957, "ring"},   // 天界守护者的勋章 - 戒指
}
