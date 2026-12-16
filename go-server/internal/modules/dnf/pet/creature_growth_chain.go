package pet

// 机械宠物「迷你战争领主」型号升级链（PVF [action type] `[creature growth]`）。
//
// 权威规则来自 S4A21 的 PetCreatureGrowthService.cs（同一条业务链）：
//   机械大师球(1) -> 迷你科罗纳(2) -> 未完成的迷你战争领主(3) -> 迷你战争领主(4)
//     -> C 型(5_x_1, 按玩家选的分支) -> 本分支内 B/A/S/SS/SSS(2..6) 随机游走
//   SSS(6) 封顶；dragon/helix 变体是 mode 1 的终态，不参与本链。
//
// 本文只做纯 PVF 派生的型号链 + 下一型号决策，不含任何仓库/事务/协议。
// 型号链完全由运行时 PVF 的 equipment.lst 路径推导，不硬编码 item id。

import (
	"fmt"
	"math/rand"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

const (
	CreatureGrowthActionName = "[creature growth]"

	// 孵化/主体阶段所需矿石数，按 tier 0..4；C 型之后洗型号固定 10。
	creatureGrowthFinalTier = 4
)

var creatureGrowthRequiredCounts = [...]int{30, 40, 50, 50, 10}

// 洗型号权重：按当前型号 C(1)..SS(5) 一组「降/平/升」百分比；SSS(6) 封顶。
var creatureGrowthStepWeights = [][3]int{
	{0, 10, 90},   // C
	{10, 10, 80},  // B
	{10, 20, 70},  // A
	{20, 20, 60},  // S
	{25, 25, 50},  // SS
}

var mechanicGrowthNamePattern = regexp.MustCompile(
	`^chn_mechanic_(?P<stage>[0-9]+)_(?P<branch>[A-Za-z0-9]+)_(?P<model>[0-9]+)(?:_(?P<variant>[A-Za-z]+))?_(?P<id>[0-9]+)$`)

// CreatureGrowthMeta 是某个分支型号物品在链中的位置。
type CreatureGrowthMeta struct {
	Branch string
	Model  int
}

// CreatureGrowthChain 是从运行时 PVF 推导出的型号链。
type CreatureGrowthChain struct {
	byStage       map[int]int64            // stage 1..4 -> item id
	byBranchModel map[string]map[int]int64 // branch -> model(1..6) -> item id
	itemMeta      map[int64]CreatureGrowthMeta
	branchOrder   []string
}

// BuildCreatureGrowthChain 从 PVFCatalog 的 equipment 索引构建型号链。
// 只认 creature/chn_mechanic/ 下、文件名匹配 stage_branch_model[_variant]_id 的物品；
// dragon/helix 等 variant 是 mode 1 终态，排除在本链之外。
func BuildCreatureGrowthChain(catalog *PVFCatalog) (*CreatureGrowthChain, error) {
	if catalog == nil || catalog.source == nil {
		return nil, ErrPetGrowthCatalogRequired
	}
	chain := &CreatureGrowthChain{
		byStage:       map[int]int64{},
		byBranchModel: map[string]map[int]int64{},
		itemMeta:      map[int64]CreatureGrowthMeta{},
	}
	minIDByBranch := map[string]int64{}
	for itemID, listedPath := range catalog.equipmentPaths {
		clean := cleanPetPVFPath(listedPath)
		dir := path.Dir(clean)
		if !strings.EqualFold(dir, "creature/chn_mechanic") {
			continue
		}
		match := mechanicGrowthNamePattern.FindStringSubmatch(petPVFFileBase(clean))
		if match == nil {
			continue
		}
		group := func(name string) string {
			for i, n := range mechanicGrowthNamePattern.SubexpNames() {
				if n == name && i < len(match) {
					return match[i]
				}
			}
			return ""
		}
		if variant := group("variant"); variant != "" {
			continue
		}
		stage, err := strconv.Atoi(group("stage"))
		if err != nil {
			continue
		}
		model, err := strconv.Atoi(group("model"))
		if err != nil {
			continue
		}
		branch := group("branch")
		if branch == "" {
			continue
		}
		if stage <= 4 {
			chain.byStage[stage] = itemID
			continue
		}
		models, ok := chain.byBranchModel[branch]
		if !ok {
			models = map[int]int64{}
			chain.byBranchModel[branch] = models
		}
		models[model] = itemID
		chain.itemMeta[itemID] = CreatureGrowthMeta{Branch: branch, Model: model}
		if prev, ok := minIDByBranch[branch]; !ok || itemID < prev {
			minIDByBranch[branch] = itemID
		}
	}
	if len(chain.byStage) < 4 || len(chain.byBranchModel) == 0 {
		return nil, fmt.Errorf("%w: mechanic growth chain incomplete stages=%d branches=%d",
			ErrPetPVFEvolutionUnresolved, len(chain.byStage), len(chain.byBranchModel))
	}
	branchIDs := make([]string, 0, len(minIDByBranch))
	for branch := range minIDByBranch {
		branchIDs = append(branchIDs, branch)
	}
	sort.Slice(branchIDs, func(i, j int) bool {
		if minIDByBranch[branchIDs[i]] == minIDByBranch[branchIDs[j]] {
			return branchIDs[i] < branchIDs[j]
		}
		return minIDByBranch[branchIDs[i]] < minIDByBranch[branchIDs[j]]
	})
	chain.branchOrder = branchIDs
	return chain, nil
}

// IsCreatureGrowthMaterialDocument 从已解析的堆叠物文档判定 [creature growth] 与 mode。
// mode 0 = 型号升级（矿石），3 = 属性变更券，1 = 气息进化（非型号升级链）。
func IsCreatureGrowthMaterialDocument(document *dnfpvf.Document) (int, bool) {
	if document == nil {
		return 0, false
	}
	tokens, found := document.Section("action type")
	if !found || len(tokens) == 0 {
		return 0, false
	}
	first := strings.TrimSpace(strings.Trim(tokens[0].Value, "`"))
	if !strings.EqualFold(first, CreatureGrowthActionName) {
		return 0, false
	}
	mode := -1
	if len(tokens) > 1 && tokens[1].Kind == dnfpvf.TokenInt {
		mode = int(tokens[1].Int)
	}
	return mode, true
}

// CreatureGrowthNext 是一次升级的结果。
type CreatureGrowthNext struct {
	NextItemID int64
	Tier       int    // 查所需矿石数用（0..4）
	BranchName string // 进入/保持的分支
}

// ResolveCreatureGrowthNext 求下一型号。branchChoice 为升级框里选的分支序号（1..N，0=沿用/随机）。
func ResolveCreatureGrowthNext(chain *CreatureGrowthChain, currentItemID int64, branchChoice int, rng *rand.Rand) (CreatureGrowthNext, bool) {
	if chain == nil || currentItemID <= 0 {
		return CreatureGrowthNext{}, false
	}
	// 已在分支内（C..SS）：本分支相邻档位随机游走，tier=4。
	if meta, ok := chain.itemMeta[currentItemID]; ok {
		models := chain.byBranchModel[meta.Branch]
		if models == nil {
			return CreatureGrowthNext{}, false
		}
		rolled := rollCreatureGrowthModel(models, meta.Model, rng)
		next, ok := models[rolled]
		if !ok {
			return CreatureGrowthNext{}, false
		}
		return CreatureGrowthNext{NextItemID: next, Tier: creatureGrowthFinalTier, BranchName: meta.Branch}, true
	}
	// 迷你战争领主(stage4) -> 按玩家选的分支进该分支 C 型(1)，tier=3。
	if chain.byStage[4] == currentItemID {
		branch := resolveCreatureGrowthBranch(chain, branchChoice, rng)
		if branch == "" {
			return CreatureGrowthNext{}, false
		}
		first, ok := chain.byBranchModel[branch][1]
		if !ok {
			return CreatureGrowthNext{}, false
		}
		return CreatureGrowthNext{NextItemID: first, Tier: 3, BranchName: branch}, true
	}
	// 孵化段 1->2->3->4。
	for stage := 1; stage <= 3; stage++ {
		if chain.byStage[stage] != currentItemID {
			continue
		}
		next, ok := chain.byStage[stage+1]
		if !ok {
			return CreatureGrowthNext{}, false
		}
		return CreatureGrowthNext{NextItemID: next, Tier: stage - 1, BranchName: "-"}, true
	}
	return CreatureGrowthNext{}, false
}

// rollCreatureGrowthModel 在分支内按 降/平/升 权重游走；SSS(6) 封顶返回 0。
func rollCreatureGrowthModel(models map[int]int64, current int, rng *rand.Rand) int {
	if current >= 6 {
		return 0
	}
	weights := [3]int{1, 1, 1}
	if current-1 >= 1 && current-1 <= len(creatureGrowthStepWeights) {
		weights = creatureGrowthStepWeights[current-1]
	}
	type candidate struct {
		model  int
		weight int
	}
	var candidates []candidate
	total := 0
	for _, item := range []candidate{{current - 1, weights[0]}, {current, weights[1]}, {current + 1, weights[2]}} {
		if item.model < 1 || item.model > 6 {
			continue
		}
		if _, ok := models[item.model]; !ok {
			continue
		}
		if item.weight <= 0 {
			continue
		}
		candidates = append(candidates, item)
		total += item.weight
	}
	if len(candidates) == 0 {
		return 0
	}
	if rng == nil || total <= 0 {
		return candidates[len(candidates)-1].model
	}
	pick := rng.Intn(total)
	for _, item := range candidates {
		pick -= item.weight
		if pick < 0 {
			return item.model
		}
	}
	return candidates[len(candidates)-1].model
}

func resolveCreatureGrowthBranch(chain *CreatureGrowthChain, choice int, rng *rand.Rand) string {
	if len(chain.branchOrder) == 0 {
		return ""
	}
	if choice >= 1 && choice <= len(chain.branchOrder) {
		return chain.branchOrder[choice-1]
	}
	if rng == nil {
		return chain.branchOrder[0]
	}
	return chain.branchOrder[rng.Intn(len(chain.branchOrder))]
}

// CreatureGrowthRequiredCount 返回该 tier 所需矿石数。
func CreatureGrowthRequiredCount(tier int) int {
	if tier < 0 || tier >= len(creatureGrowthRequiredCounts) {
		return creatureGrowthRequiredCounts[len(creatureGrowthRequiredCounts)-1]
	}
	return creatureGrowthRequiredCounts[tier]
}
