package quest

import (
	"sort"
	"strconv"
	"time"

	"longheng.io/server/internal/modules/dnf/jobmap"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

// 任务族自动完成：主线 / 深渊派对 / 左右槽与耳环。
//
// 只改任务账和特殊装备槽位标记，别的都不动：
//   - 主线：走既有的 PlanLevelUpTicketQuestClear，截止「目标等级 - 1」，保留前置、
//     分支、碰撞与 Question 类任务；
//   - 深渊派对：只认 `[reward type] [hell challenge]` / `[inferno challenge]`（本版没有
//     深渊派对运行时，不发放任何计数、道具或货币，只让这些任务能归档）；
//   - 左右槽与耳环：只认 `[reward type] [slot expansion]`，按 PVF 索引把位 OR 进
//     `ex_equip_slot_stat`（0=辅助装备/左槽、1=魔法石/右槽、2=耳环），任务链的前置整条走完。
//
// 不发放道具、金币、经验，不改职业，不碰每日/重复/活动任务，也不重复发奖励。
type QuestFamilies struct {
	MainStory     bool
	AbyssParty    bool
	SlotExpansion bool
}

// GoldenGrowthQuestFamilies 是黄金成长胶囊直升后要补齐的三族。
func GoldenGrowthQuestFamilies() QuestFamilies {
	return QuestFamilies{MainStory: true, AbyssParty: true, SlotExpansion: true}
}

type QuestFamilyAutoClearRequest struct {
	// CutoffLevel 是主线扫描截止等级；<=0 或 >= 角色等级时按「角色等级 - 1」处理。
	CutoffLevel int
	Families    QuestFamilies
	// CompleteAll 打开「主线全量归档」：不再要求前置已完成，也不再看 [exposed by npc]
	// 与奖励类型，把截止等级内的全部 epic/normal 任务归档。
	CompleteAll bool
	// IncludeProfessionQuests 决定全量归档要不要连转职/觉醒任务一起标完成。
	// 只有「同一次结算里真的把成长段落地了」的调用方才能打开：
	//   - 黄金胶囊：客户端选了分支 → 已 ApplySkillTransition + 觉醒落地 → true；
	//   - 满级胶囊（op418）：不改 grow_type、也不做觉醒 → false，转职/觉醒任务留给玩家
	//     （真档这些任务等级窗口是 15..99 / 50..99 / 75..99，90 级仍然能接）。
	// 只标完成却不落地成长段会让玩家既没有职业、也无法再做转职任务。
	IncludeProfessionQuests bool
	Now                     time.Time
}

type QuestFamilyAutoClearResult struct {
	Record             repo.QuestRecord
	ChangedQuestIDs    []int64
	ChangedFields      []repo.QuestField
	AbyssQuestIDs      []int64
	SlotQuestIDs       []int64
	SlotExpansionBits  byte
	SlotsExpanded      bool
	BlockedQuestionIDs []int64
	DamagedQuestionIDs []int64
	// AwakeningStages 是本次归档里出现的觉醒段（1=一觉、2=二觉），升序去重。
	// 调用方必须按段真正落地觉醒（成长段 + 技能），只把任务标完成会让角色缺觉醒效果。
	AwakeningStages []byte
}

// PlanQuestFamilyAutoClear 是纯规划：不写仓储，不碰背包。调用方必须在自己的角色结算
// 事务里保存 result.Record 与（被本函数原地改了 ex_equip_slot_stat 的）角色记录。
func (c *Catalog) PlanQuestFamilyAutoClear(record repo.QuestRecord, character *repo.CharacterRecord, req QuestFamilyAutoClearRequest) (QuestFamilyAutoClearResult, error) {
	if c == nil || character == nil || character.CharacterID == "" || req.Now.IsZero() {
		return QuestFamilyAutoClearResult{}, ErrCatalogEmpty
	}
	job, err := strconv.Atoi(character.Job)
	if err != nil || !jobmap.Valid(job) {
		return QuestFamilyAutoClearResult{}, ErrQuestNotAcceptable
	}
	grow, ok := repo.CharacterGrowTypeInDomain(*character)
	if !ok {
		return QuestFamilyAutoClearResult{}, ErrQuestNotAcceptable
	}
	result := QuestFamilyAutoClearResult{Record: repo.CloneQuest(record)}
	if result.Record.CharacterID == "" {
		result.Record.CharacterID = character.CharacterID
	}
	if result.Record.CharacterID != character.CharacterID {
		return QuestFamilyAutoClearResult{}, ErrQuestNotAcceptable
	}
	// 保守主线（CompleteAll=false）走既有剧情跳过：要求前置已满足、[exposed by npc] 非 0、
	// 奖励普通。实测这套规则在真档 774 条主线候选里只完成 32 条，剩下 620 条被
	// 「前置未完成」挡住（前置里混着 129 条转职/觉醒任务），所以本服的直升走 CompleteAll。
	if req.Families.MainStory && !req.CompleteAll {
		cutoff := req.CutoffLevel
		if cutoff <= 0 || cutoff >= character.Level {
			cutoff = character.Level - 1
		}
		if cutoff >= 1 {
			plan, err := c.PlanLevelUpTicketQuestClear(result.Record, CharacterEligibility{Level: cutoff, Job: job, GrowType: int(grow)}, req.Now)
			if err != nil {
				return QuestFamilyAutoClearResult{}, err
			}
			result.Record = plan.Record
			result.ChangedQuestIDs = append(result.ChangedQuestIDs, plan.ChangedQuestIDs...)
			for _, field := range plan.ChangedFields {
				result.ChangedFields = mergeQuestChangedField(result.ChangedFields, field)
			}
			result.BlockedQuestionIDs = plan.BlockedQuestionIDs
			result.DamagedQuestionIDs = plan.DamagedQuestionIDs
		}
	}
	if !req.Families.AbyssParty && !req.Families.SlotExpansion && !(req.Families.MainStory && req.CompleteAll) {
		result.ChangedQuestIDs = sortedUniqueQuestIDs(result.ChangedQuestIDs)
		return result, nil
	}
	if result.Record.States == nil {
		result.Record.States = map[int64]repo.QuestState{}
	}
	if character.Stats == nil {
		character.Stats = map[string]int64{}
	}
	eligibility := CharacterEligibility{Level: character.Level, Job: job, GrowType: int(grow)}
	completed, active, _ := c.storySweepEvidence(result.Record)
	// 这三族要用「授权任务 + 它的 [pre required quest] 闭包」来选，不能只看奖励类型：
	// 耳环链的第一环（2635「穿戴耳环 (1/2)」）本身没有 [reward type] [slot expansion]，
	// 只有 2636 才有；只看奖励类型会让整条链一条都完不成。
	selected := c.familyQuestIDSet(req.Families)
	if req.Families.MainStory && req.CompleteAll {
		cutoff := req.CutoffLevel
		if cutoff <= 0 || cutoff >= character.Level {
			cutoff = character.Level - 1
		}
		for _, definition := range c.ordered {
			if definition.LevelMin > cutoff {
				continue
			}
			switch normalizeQuestTag(definition.Grade) {
			case "epic", "normal", "":
				selected[definition.ID] = struct{}{}
			default:
				// 一觉/二觉任务在真档里是 `[grade] [achievement]`，不是 epic/normal。
				// 只有落地成长段的调用方才收它们（同样是「本职业本分支」由
				// definitionMatchesCharacter 过滤），否则整条觉醒链永远不会被选中。
				if req.IncludeProfessionQuests && definition.JobChangeQuest != 0 && definition.JobChangeQuest != 20 {
					selected[definition.ID] = struct{}{}
				}
			}
		}
	}
	// 任务族之间有前后置，按 c.ordered 反复扫到不再变化，
	// 保证「前置刚完成」的下一条在同一轮里也能归档。
	for pass := 0; pass <= len(c.ordered); pass++ {
		changed := false
		for _, definition := range c.ordered {
			if _, ok := selected[definition.ID]; !ok {
				continue
			}
			reward := normalizeQuestTag(definition.RewardType)
			isAbyss := reward == "hell challenge" || reward == "inferno challenge"
			isSlot := reward == "slot expansion"
			if req.CompleteAll {
				if !completeAllQuestDefinition(definition, eligibility, req.IncludeProfessionQuests) {
					continue
				}
			} else if !familyAutoClearDefinition(definition, eligibility) {
				continue
			}
			state, field, known := mutableQuestState(&result.Record, definition.ID)
			done := known && isCompletedQuestStatus(state.Status)
			if known && !done && !isActiveQuestStatus(state.Status) {
				continue
			}
			// CompleteAll 是「全量归档」：前置被转职/活动任务挡住时也照样完成，
			// 否则整条主线会停在第一层（真档实测 620 条停在这里）。
			if !req.CompleteAll && !done && !c.storySweepDependencies(definition, result.Record, completed, active) {
				continue
			}
			if isSlot {
				if len(definition.RewardIntData) != 1 || definition.RewardIntData[0] < 0 || definition.RewardIntData[0] > 2 {
					return QuestFamilyAutoClearResult{}, ErrQuestRewardMalformed
				}
				bit, ok := ExEquipSlotBitForPVFIndex(uint32(definition.RewardIntData[0]))
				if !ok {
					return QuestFamilyAutoClearResult{}, ErrQuestRewardMalformed
				}
				before := character.Stats["ex_equip_slot_stat"]
				character.Stats["ex_equip_slot_stat"] = before | int64(bit)
				result.SlotExpansionBits |= bit
				result.SlotsExpanded = result.SlotsExpanded || before != character.Stats["ex_equip_slot_stat"]
			}
			if done {
				continue
			}
			if !known {
				field = repo.QuestFieldStates
			}
			state = couponMainQuestClearState(state, definition, eligibility.Level, req.Now)
			state.Extra["auto_complete_reason"] = "quest_family_auto_clear"
			if field == repo.QuestFieldProgress {
				result.Record.Progress[definition.ID] = state
			} else {
				result.Record.States[definition.ID] = state
			}
			result.ChangedFields = mergeQuestChangedField(result.ChangedFields, field)
			result.ChangedQuestIDs = append(result.ChangedQuestIDs, definition.ID)
			switch {
			case isAbyss:
				result.AbyssQuestIDs = append(result.AbyssQuestIDs, definition.ID)
			case isSlot:
				result.SlotQuestIDs = append(result.SlotQuestIDs, definition.ID)
			case reward == "awakening type":
				// 觉醒任务带着真实的觉醒段：只标完成会让角色缺一觉/二觉，
				// 必须把段交给调用方去落地成长段与技能。
				if len(definition.RewardIntData) == 1 && definition.RewardIntData[0] >= 1 && definition.RewardIntData[0] <= 2 {
					result.AwakeningStages = append(result.AwakeningStages, byte(definition.RewardIntData[0]))
				}
			}
			completed[definition.ID] = struct{}{}
			delete(active, definition.ID)
			changed = true
		}
		if !changed {
			break
		}
	}
	if len(result.ChangedQuestIDs) > 0 {
		result.Record.UpdatedAt = req.Now
	}
	result.ChangedQuestIDs = sortedUniqueQuestIDs(result.ChangedQuestIDs)
	result.AbyssQuestIDs = sortedUniqueQuestIDs(result.AbyssQuestIDs)
	result.SlotQuestIDs = sortedUniqueQuestIDs(result.SlotQuestIDs)
	result.AwakeningStages = sortedUniqueStages(result.AwakeningStages)
	return result, nil
}

func sortedUniqueStages(values []byte) []byte {
	if len(values) == 0 {
		return nil
	}
	seen := map[byte]struct{}{}
	for _, value := range values {
		if value != 0 {
			seen[value] = struct{}{}
		}
	}
	out := make([]byte, 0, len(seen))
	for value := byte(1); value <= 2; value++ {
		if _, ok := seen[value]; ok {
			out = append(out, value)
		}
	}
	return out
}

// completeAllQuestDefinition 是「主线全量归档」的准入门槛，比保守版宽松：
// 不再要求前置、[exposed by npc] 与普通奖励。仍然排除事件任务、Question 类、
// 不可清任务、每日重复任务与专家职业线（JobChangeQuest 20）。
//
// 转职/觉醒任务（JobChangeQuest 1..3）只有在 includeProfession 为真时才归档：
// 那表示调用方在同一次结算里已经把成长段落地了。否则归档会把玩家的转职路堵死。
func completeAllQuestDefinition(d Definition, ch CharacterEligibility, includeProfession bool) bool {
	if d.DisableQuestClear || d.JobChangeQuest == 20 {
		return false
	}
	if d.JobChangeQuest != 0 && !includeProfession {
		return false
	}
	if normalizeQuestTag(d.Type) == "question" || normalizeQuestTag(d.Type) == "daily" || normalizeQuestTag(d.Type) == "repeat" {
		return false
	}
	if d.IsEvent {
		return false
	}
	if d.LevelMin > ch.Level {
		return false
	}
	return definitionMatchesCharacter(d, ch)
}

// familyQuestIDSet 返回这三族要归档的任务 id 集合（授权任务 + 前置闭包）。
func (c *Catalog) familyQuestIDSet(families QuestFamilies) map[int64]struct{} {
	out := make(map[int64]struct{})
	if families.SlotExpansion {
		for index := uint32(0); index <= 2; index++ {
			for _, questID := range c.QuestIDsBySlotExpansionIndex(index) {
				for _, chained := range c.SlotExpansionQuestChainIDs(questID) {
					out[chained] = struct{}{}
				}
			}
		}
		// 真档耳环链是三条：2635 穿戴耳环(1/2) → 2636 (2/2，带 [reward type] [slot expansion])
		// → 2711 收尾（`[attribute] slot expansion`、`[pre required quest] 2636`、奖励是一件道具）。
		// 只看奖励类型只会归档前两条，2711 会永远挂在「进行中」。这里把带
		// `[attribute] slot expansion` 的任务也作为种子，连同它们的前置闭包一起归档。
		for _, definition := range c.ordered {
			if !definition.SlotExpansionAttribute {
				continue
			}
			for _, chained := range c.SlotExpansionQuestChainIDs(definition.ID) {
				out[chained] = struct{}{}
			}
			out[definition.ID] = struct{}{}
		}
	}
	if families.AbyssParty {
		var seeds []int64
		for _, definition := range c.ordered {
			switch normalizeQuestTag(definition.RewardType) {
			case "hell challenge", "inferno challenge":
				seeds = append(seeds, definition.ID)
			}
		}
		for _, questID := range c.questPrerequisiteClosure(seeds) {
			out[questID] = struct{}{}
		}
	}
	return out
}

// questPrerequisiteClosure 沿 `[pre required quest]` 反向取闭包（含种子本身）。
// 深度复用 slotExpansionChainMaxDepth，条目数受任务表规模约束，不会无界展开。
func (c *Catalog) questPrerequisiteClosure(seeds []int64) []int64 {
	seen := make(map[int64]struct{}, len(seeds))
	frontier := append([]int64(nil), seeds...)
	for depth := 0; depth < slotExpansionChainMaxDepth && len(frontier) > 0; depth++ {
		next := make([]int64, 0, len(frontier))
		for _, questID := range frontier {
			if questID <= 0 {
				continue
			}
			if _, duplicate := seen[questID]; duplicate {
				continue
			}
			seen[questID] = struct{}{}
			definition, ok := c.byID[questID]
			if !ok {
				continue
			}
			for _, group := range definition.PreRequiredGroups {
				next = append(next, group...)
			}
		}
		frontier = next
	}
	out := make([]int64, 0, len(seen))
	for questID := range seen {
		out = append(out, questID)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// familyAutoClearDefinition 是这三族共用的准入门槛：只归档「普通可清」的任务。
// 转职任务、Question 类、事件任务、要求宠物/专家职业的任务一律不动 —— 它们的
// 授权必须在正常流程里取得。
func familyAutoClearDefinition(d Definition, ch CharacterEligibility) bool {
	if d.DisableQuestClear || d.JobChangeQuest != 0 || normalizeQuestTag(d.Type) == "question" {
		return false
	}
	if d.IsEvent || d.HasCreatureRequirement || d.HasExpertRequirement {
		return false
	}
	if d.LevelMin > ch.Level {
		return false
	}
	return definitionMatchesCharacter(d, ch)
}

func sortedUniqueQuestIDs(values []int64) []int64 {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(values))
	out := make([]int64, 0, len(values))
	for _, value := range values {
		if value <= 0 {
			continue
		}
		if _, duplicate := seen[value]; duplicate {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
