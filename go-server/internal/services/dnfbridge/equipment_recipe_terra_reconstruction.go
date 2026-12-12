package dnfbridge

import (
	"fmt"
	"strings"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

// The current PVF lists Hunter Von's exchange price (3 Refined Terranium, 10158964)
// in [need material] and declares [success rate] 10000 (100% guaranteed, no [fail output])
// for all 37 Terra: Reconstruction weapon upgrade drawings. The op25 crafting payload is
// [input item] (1 Reconstruction weapon + 800 Purification Stones 10159144) -> [output item]
// (1 Terra: Reconstruction weapon) with [maintain ability] normal. Match the exact current
// document shape so generic unproven need-material and success-rate gates remain intact.
func currentTerraReconstructionOwnedUpgradeShopPrice(entry equipmentRecipeEntry, document *dnfpvf.Document) (bool, bool, error) {
	tokens, present, err := currentEquipmentRecipeCompoundQualificationTokens(document, "need material")
	if !present && err == nil && len(entry.ExtraMaterials) == 0 {
		return false, false, nil
	}
	reject := func() (bool, bool, error) {
		return false, false, fmt.Errorf("%w: need_material_semantics_unproven", errCurrentEquipmentRecipeCompoundUnsupported)
	}
	rejectShape := func(detail string) (bool, bool, error) {
		return false, false, fmt.Errorf("%w: terra_reconstruction_shape_invalid:%s", errCurrentEquipmentRecipeCompoundUnsupported, detail)
	}
	if err != nil || !present || len(tokens) != 2 || len(entry.ExtraMaterials) != 1 ||
		tokens[0].Kind != dnfpvf.TokenInt || tokens[1].Kind != dnfpvf.TokenInt ||
		tokens[0].Int != 10158964 || tokens[1].Int != 3 ||
		entry.ExtraMaterials[0] != (equipmentRecipeItemStack{ItemID: 10158964, Count: 3}) {
		return reject()
	}
	for _, section := range document.Sections {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(section.Name), "/"), "usable datetime") {
			return reject()
		}
	}
	shape, found := currentTerraReconstructionUpgradeShapes[entry.ItemID]
	if !found {
		return reject()
	}
	wantMaterials := []equipmentRecipeItemStack{
		{ItemID: shape.input, Count: 1},
		{ItemID: 10159144, Count: 800},
	}
	if entry.Kind != equipmentRecipeKindMaterialOutput || entry.MaintainAbility != "normal" ||
		entry.MaintainSocketStat || entry.MinimumItemmakingFound ||
		entry.GoldCostFound || entry.GoldCost != 0 || len(entry.ZeroCountPairs) != 0 ||
		len(entry.FailOutputs) != 0 || !entry.SuccessRateFound || entry.SuccessRate != 10000 ||
		len(entry.Materials) != len(wantMaterials) || len(entry.Outputs) != 1 {
		return rejectShape("entry")
	}
	if !equalEquipmentRecipeStacks(entry.Materials, wantMaterials) {
		return rejectShape("materials")
	}
	if entry.Outputs[0] != (equipmentRecipeItemStack{ItemID: shape.output, Count: 1}) {
		return rejectShape("output")
	}
	rateTokens, rateFound, err := currentEquipmentRecipeCompoundQualificationTokens(document, "success rate")
	if err != nil || !rateFound || len(rateTokens) != 1 || rateTokens[0].Kind != dnfpvf.TokenInt || rateTokens[0].Int != 10000 {
		return rejectShape("success_rate")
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
	return true, true, nil
}

type currentTerraReconstructionUpgradeShape struct {
	input  int64
	output int64
}

var currentTerraReconstructionUpgradeShapes = map[int64]currentTerraReconstructionUpgradeShape{
	10159242: {109040313, 109040305}, // 泰拉 : 复苏之风苦无
	10159243: {102020481, 102020473}, // 泰拉 : 复苏之风爪
	10159244: {102040546, 102040538}, // 泰拉 : 复苏之风东方棍
	10159245: {102010575, 102010567}, // 泰拉 : 复苏之风臂铠
	10159246: {104000547, 104000539}, // 泰拉 : 复苏之风左轮枪
	10159247: {104010533, 104010525}, // 泰拉 : 复苏之风自动手枪
	10159248: {104040551, 104040543}, // 泰拉 : 复苏之风手弩
	10159249: {104020531, 104020523}, // 泰拉 : 复苏之风步枪
	10159250: {104030535, 104030527}, // 泰拉 : 复苏之风手炮
	10159251: {106000496, 106000488}, // 泰拉 : 复苏之风长矛
	10159252: {106020569, 106020561}, // 泰拉 : 复苏之风魔杖
	10159253: {106010524, 106010516}, // 泰拉 : 复苏之风棍棒
	10159254: {106030601, 106030593}, // 泰拉 : 复苏之风法杖
	10159255: {106040468, 106040460}, // 泰拉 : 复苏之风扫把
	10159256: {108000464, 108000456}, // 泰拉 : 复苏之风十字架
	10159257: {108010434, 108010426}, // 泰拉 : 复苏之风念珠
	10159258: {108020418, 108020410}, // 泰拉 : 复苏之风图腾
	10159259: {108040422, 108040414}, // 泰拉 : 复苏之风战斧
	10159260: {108030468, 108030460}, // 泰拉 : 复苏之风战镰
	10159261: {109000477, 109000469}, // 泰拉 : 复苏之风匕首
	10159262: {109010438, 109010430}, // 泰拉 : 复苏之风双剑
	10159263: {109030330, 109030322}, // 泰拉 : 复苏之风手杖
	10159264: {102000511, 102000503}, // 泰拉 : 复苏之风手套
	10159265: {101010862, 101010854}, // 泰拉 : 复苏之风太刀
	10159266: {101040491, 101040483}, // 泰拉 : 复苏之风光剑
	10159267: {101020672, 101020664}, // 泰拉 : 复苏之风钝器
	10159268: {102030483, 102030475}, // 泰拉 : 复苏之风拳套
	10159269: {101030739, 101030731}, // 泰拉 : 复苏之风巨剑
	10159270: {101000726, 101000718}, // 泰拉 : 复苏之风短剑
	10159271: {114000227, 114000219}, // 泰拉 : 复苏之风长枪
	10159272: {114010206, 114010198}, // 泰拉 : 复苏之风战戟
	10300929: {114020096, 114020114}, // 泰拉 : 复苏之风光枪
	10300930: {114030096, 114030106}, // 泰拉 : 复苏之风暗矛
	10303386: {116010104, 116010115}, // 泰拉 : 复苏之风小太刀
	10303404: {116020096, 116020114}, // 泰拉 : 复苏之风重剑
	10303660: {116000113, 116000125}, // 泰拉 : 复苏之风长刀
	10303730: {116030125, 116030144}, // 泰拉 : 复苏之风源力剑
}
