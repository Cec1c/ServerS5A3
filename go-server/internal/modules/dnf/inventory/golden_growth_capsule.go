package inventory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/itemlock"
	"longheng.io/server/internal/modules/dnf/jobmap"
	"longheng.io/server/internal/modules/dnf/profession"
	"longheng.io/server/internal/modules/dnf/progression"
	"longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/skill"
)

// 黄金成长胶囊（宇尤的黄金成长胶囊，物品 490702738）与普通升级券是两个入口：
// 客户端走 class1/op515 的专用动作号，服务端必须先把「使用区间 / 绝对目标等级 /
// 职业分支 / 赛丽亚房间」核完，再在一个角色结算事务里同时完成升级、转职、
// 技能重建、剧情跳过与扣券。
var ErrGoldenGrowthCapsule = errors.New("黄金成长胶囊的物品、等级、职业、场景或期限条件不满足")

// GoldenGrowthCapsuleDefinition 只承载已核实的 PVF 结构。
//
// 真实 PVF（stackable/cash/chn_490702738.stk）里 `[increase status type]` 是
// `[levelUpByTable]` 1 10 85：前两个数是「允许使用的角色等级区间」，第三个数是
// **绝对目标等级**，不是「增加 85 级」。目标必须高于区间上限且不超过本服等级上限。
type GoldenGrowthCapsuleDefinition struct {
	ItemID       int64
	PVFPath      string
	MinimumLevel int // `[levelUpByTable]` 第一个数
	MaximumLevel int // `[levelUpByTable]` 第二个数，必须等于 `[maximum level]`
	TargetLevel  int // `[levelUpByTable]` 第三个数
	// TargetSource 记录目标等级从哪来（PVF 表格 / PVF 私有字段 / 本服运营策略），
	// 只用于日志与验收核对，不参与判定。
	TargetSource string
	Jobs         []string
	Places       []string
}

// Validate 是领域侧的独立闸门：bridge 解析出的定义仍要在这里复核一次，
// 免得只改调用方就绕过区间/目标/场所约束。
func (d GoldenGrowthCapsuleDefinition) Validate(levelCap int) error {
	if d.ItemID <= 0 || d.ItemID > int64(math.MaxUint32) || strings.TrimSpace(d.PVFPath) == "" {
		return fmt.Errorf("%w: item=%d pvf=%q", ErrGoldenGrowthCapsule, d.ItemID, d.PVFPath)
	}
	if levelCap < 2 || levelCap > math.MaxUint8 {
		return fmt.Errorf("%w: level cap=%d", ErrGoldenGrowthCapsule, levelCap)
	}
	if d.MinimumLevel < 1 || d.MaximumLevel < d.MinimumLevel || d.MaximumLevel >= targetCapsuleLowerBound(levelCap) {
		return fmt.Errorf("%w: item=%d band=%d..%d", ErrGoldenGrowthCapsule, d.ItemID, d.MinimumLevel, d.MaximumLevel)
	}
	if d.TargetLevel <= d.MaximumLevel || d.TargetLevel > levelCap {
		return fmt.Errorf("%w: item=%d target=%d band=%d..%d cap=%d", ErrGoldenGrowthCapsule, d.ItemID, d.TargetLevel, d.MinimumLevel, d.MaximumLevel, levelCap)
	}
	if len(d.Jobs) == 0 || len(d.Places) == 0 {
		return fmt.Errorf("%w: item=%d jobs=%d places=%d", ErrGoldenGrowthCapsule, d.ItemID, len(d.Jobs), len(d.Places))
	}
	for _, tag := range d.Jobs {
		if strings.TrimSpace(tag) == "" {
			return fmt.Errorf("%w: item=%d empty usable job", ErrGoldenGrowthCapsule, d.ItemID)
		}
	}
	for _, place := range d.Places {
		if place != "[village]" && place != "[seria room]" {
			return fmt.Errorf("%w: item=%d place=%q", ErrGoldenGrowthCapsule, d.ItemID, place)
		}
	}
	return nil
}

// targetCapsuleLowerBound 返回目标等级至少要高过的上界：目标必须大于使用区间上限，
// 因此区间上限本身必须严格小于等级上限。
func targetCapsuleLowerBound(levelCap int) int { return levelCap }

type GoldenGrowthCapsuleRequest struct {
	AccountID, CharacterID string
	SlotIndex              int16
	// Branch 是客户端在请求体里选的职业分支，服务端只把它当「想选哪个分支」，
	// 分支是否存在、角色是否还能转职一律由运行时 PVF 与领域规则复核。
	Branch     byte
	LevelCap   int
	Definition GoldenGrowthCapsuleDefinition
	Profiles   *profession.Profiles
	Skills     *skill.Table
	Quests     *quest.Catalog
	Tables     *progression.Tables
	// ProjectSource 把运行时 PVF 的模板期限投影到实例上（历史节日续期白名单也在里面）。
	// 领域层不 import bridge，因此必须由调用方注入。
	ProjectSource func(repo.ItemStack) (repo.ItemStack, error)
	Revalidate    func() bool
	Now           time.Time
}

type GoldenGrowthCapsuleResult struct {
	ItemID        int64
	Remaining     int64
	ChangedSlots  []int16
	Character     repo.CharacterRecord
	Skill         repo.SkillRecord
	Quest         repo.QuestRecord
	Progression   progression.ExperienceSkillPointPlan
	Transition    profession.Transition
	TargetLevel   int
	PreviousLevel int
	// BranchChosen 记录本次真正落地的职业分支，供刷新与日志核对。
	BranchChosen             byte
	QuestPlan                quest.AutoCompleteMainPlan
	ClosedProfessionQuestIDs []int64
	// FamilyQuestIDs 是本次「主线 / 深渊派对 / 左右槽与耳环」三族里被归档的任务；
	// AbyssQuestIDs、SlotQuestIDs 是其中两个子集，用于刷新与日志核对。
	FamilyQuestIDs []int64
	AbyssQuestIDs  []int64
	SlotQuestIDs   []int64
	SlotsExpanded  bool
}

// ApplyGoldenGrowthCapsule 在一次角色结算里保存扣券、绝对目标等级、职业分支、
// 技能重建、剧情跳过与职业任务关闭。任一保存失败或提交前绑定变化，全部回滚。
//
// 请求没有业务 nonce：提交结果未知时不要自动重试，重复请求由「角色已超过允许等级」
// 与角色级事务内的重读状态共同挡住。
func ApplyGoldenGrowthCapsule(ctx context.Context, g repo.Group, req GoldenGrowthCapsuleRequest) (GoldenGrowthCapsuleResult, error) {
	d := req.Definition
	if g.CharacterSettlement == nil || g.Character == nil || g.Inventory == nil || g.Skill == nil || g.Quest == nil || req.Profiles == nil || req.Skills == nil || req.Quests == nil || req.Tables == nil || req.ProjectSource == nil || req.Revalidate == nil {
		return GoldenGrowthCapsuleResult{}, ErrGoldenGrowthCapsule
	}
	if req.AccountID == "" || req.CharacterID == "" || req.SlotIndex < 0 || req.Now.IsZero() {
		return GoldenGrowthCapsuleResult{}, ErrGoldenGrowthCapsule
	}
	if err := d.Validate(req.LevelCap); err != nil {
		return GoldenGrowthCapsuleResult{}, err
	}
	var result GoldenGrowthCapsuleResult
	err := g.CharacterSettlement.WithinCharacterSettlement(ctx, req.CharacterID, func(tx repo.Group) error {
		if tx.Character == nil || tx.Inventory == nil || tx.Skill == nil || tx.Quest == nil || !req.Revalidate() {
			return ErrGoldenGrowthCapsule
		}
		c, found, err := tx.Character.Load(ctx, req.CharacterID)
		if err != nil {
			return err
		}
		if !found || c.CharacterID != req.CharacterID || c.AccountID != req.AccountID || c.Stats["delete_flag"] != 0 || c.Level < d.MinimumLevel || c.Level > d.MaximumLevel || d.TargetLevel <= c.Level {
			return ErrGoldenGrowthCapsule
		}
		job, err := strconv.Atoi(c.Job)
		if err != nil || !jobmap.Valid(job) {
			return ErrGoldenGrowthCapsule
		}
		grow, valid := repo.CharacterGrowTypeInDomain(c)
		if !valid {
			return ErrGoldenGrowthCapsule
		}
		allowedJob := false
		for _, tag := range d.Jobs {
			if strings.EqualFold(strings.TrimSpace(tag), "[all]") || jobmap.MatchesQuestTag(tag, job) {
				allowedJob = true
			}
		}
		if !allowedJob {
			return ErrGoldenGrowthCapsule
		}
		bag, found, err := tx.Inventory.Load(ctx, req.CharacterID)
		if err != nil {
			return err
		}
		if !found || bag.CharacterID != req.CharacterID {
			return ErrInventoryNotFound
		}
		key := slotKey(listTypeMain, req.SlotIndex)
		stack, found := bag.Slots[key]
		if !found || stack.ItemID != d.ItemID || stack.Count < 1 || !goldenGrowthCapsuleStackUsable(stack, req.Now) {
			return ErrGoldenGrowthCapsule
		}
		if p := strings.TrimSpace(stack.Extra["pvf_path"]); p != "" && !strings.EqualFold(strings.ReplaceAll(p, "\\", "/"), d.PVFPath) {
			return ErrGoldenGrowthCapsule
		}
		// 先交共用 PVF 投影（含历史节日续期白名单），再用实例字段判过期。
		projected, err := req.ProjectSource(stack)
		if err != nil || projected.ItemID != d.ItemID || !goldenGrowthCapsuleStackUsable(projected, req.Now) {
			return ErrGoldenGrowthCapsule
		}
		stack = projected
		skills, found, err := tx.Skill.Load(ctx, req.CharacterID)
		if err != nil {
			return err
		}
		if !found || skills.CharacterID != req.CharacterID {
			return ErrGoldenGrowthCapsule
		}
		quests, found, err := tx.Quest.Load(ctx, req.CharacterID)
		if err != nil {
			return err
		}
		if !found {
			quests = repo.QuestRecord{CharacterID: req.CharacterID}
		}
		if quests.CharacterID != req.CharacterID {
			return ErrGoldenGrowthCapsule
		}
		exp, present := c.Stats["exp"]
		if !present || exp < 0 || exp > math.MaxUint32 {
			return progression.ErrExperienceOutOfRange
		}
		nextThreshold, err := req.Tables.ThresholdToNext(c.Level)
		if err != nil {
			return err
		}
		// 与升级券同口径：历史存档可能只有等级而累计经验仍低于本级门槛，
		// 胶囊按当前等级确定目标，并补足目标等级起点的累计经验。
		if uint32(exp) >= nextThreshold {
			return progression.ErrExperienceOutOfRange
		}
		target := d.TargetLevel
		targetTotal, err := req.Tables.ThresholdToNext(target - 1)
		if err != nil {
			return err
		}
		if targetTotal <= uint32(exp) {
			return ErrGoldenGrowthCapsule
		}
		plan, err := req.Tables.PlanExperienceAndSkillPoints(c.Level, uint32(exp), targetTotal-uint32(exp), req.LevelCap, skills.Points)
		if err != nil {
			return err
		}
		if plan.Experience.NewLevel != target || plan.Experience.Saturated || plan.SkillPoints.New.SyncedLevel != target {
			return ErrGoldenGrowthCapsule
		}
		// 职业分支：只走已核实的转换规则。客户端只提供「想选哪个分支」，
		// 该分支是否在当前角色职业的 PVF profile 里真实存在由 ResetGrants 判定。
		transition, err := goldenGrowthCapsuleTransition(req.Profiles, req.Skills, job, grow, req.Branch)
		if err != nil {
			return err
		}
		if _, err := req.Profiles.ResetGrants(req.Skills, byte(job), transition.NewGrowType, target); err != nil {
			return err
		}
		// 换职业要把技能表整体重建，因此未分配点数必须回到总点数（与转职书一致）。
		points := plan.SkillPoints.New
		points.RemainingSP, points.RemainingTP = points.TotalSP, points.TotalTP
		c, skills, bag = repo.CloneCharacter(c), repo.CloneSkill(skills), repo.CloneInventory(bag)
		skills, err = req.Profiles.ApplySkillTransition(req.Skills, byte(job), target, transition, skills, points)
		if err != nil {
			return err
		}
		previousLevel := c.Level
		if err := progression.ApplyCharacterExperience(&c, &skills, target, plan.Experience.NewExperience, points, req.Now); err != nil {
			return err
		}
		c.Stats["grow_type"] = int64(transition.NewGrowType)
		// 关闭与当前职业/成长段冲突的职业选择任务（不发奖励），再按真实任务目录
		// 授权剧情跳过。两条都只改任务账，不批量完成普通任务。
		branchQuests, err := req.Quests.PlanBranchChangeQuests(quests, job, int(transition.NewGrowType), target, false, req.Now)
		if err != nil {
			return err
		}
		storyPlan, err := req.Quests.AuthorizeLevelUpTicketStory(&c, branchQuests, d.ItemID, req.Now)
		if err != nil {
			return err
		}
		// 剧情跳过有意保留「栏位/深渊/转职」这类特殊授权。这枚胶囊直升到目标等级后，
		// 玩家没有能力再回头做这些前置，所以在同一事务里补齐：主线全量归档（不再要求
		// 前置已完成）、深渊派对归档、左右槽与耳环槽位置位，并把觉醒段真正落地。
		//
		// 觉醒要按段推进：一觉任务要求当前觉醒段 0，二觉任务要求段 1，所以每落地一段
		// 就重新按新的成长段规划一次（最多三轮），才能把二觉也收进来。
		finalQuests := storyPlan.Record
		var familyPlan quest.QuestFamilyAutoClearResult
		familyIDs := make([]int64, 0, 32)
		for round := 0; round < 3; round++ {
			plan, err := req.Quests.PlanQuestFamilyAutoClear(finalQuests, &c, quest.QuestFamilyAutoClearRequest{
				CutoffLevel: target - 1, Families: quest.GoldenGrowthQuestFamilies(), CompleteAll: true,
				// 只有客户端真的选了分支（并已落地转职/觉醒）时，才连转职/觉醒任务一起归档；
				// 分支为 0（未选/0 分支职业）时留给玩家自己走转职线。
				IncludeProfessionQuests: transition.FirstGrowType != 0,
				Now:                     req.Now,
			})
			if err != nil {
				return err
			}
			familyPlan = plan
			finalQuests = plan.Record
			familyIDs = append(familyIDs, plan.ChangedQuestIDs...)
			applied, err := applyGoldenGrowthCapsuleAwakening(req, byte(job), target, plan.AwakeningStages, &c, &skills, points)
			if err != nil {
				return err
			}
			if !applied {
				break
			}
		}

		stack = cloneStack(stack)
		stack.Count--
		if stack.Count == 0 {
			delete(bag.Slots, key)
		} else {
			updateStackRawAmount(&stack)
			bag.Slots[key] = stack
		}
		bag.UpdatedAt = req.Now
		// 顶层 [need material] 是这个道具的商店兑换价，使用时不再二次扣材料。
		if err := repo.SaveInventoryFields(ctx, tx.Inventory, bag, repo.InventoryFieldSlots); err != nil {
			return err
		}
		if err := repo.SaveCharacterFields(ctx, tx.Character, c, repo.CharacterFieldBase, repo.CharacterFieldStats); err != nil {
			return err
		}
		if err := repo.SaveSkillFields(ctx, tx.Skill, skills, repo.SkillFieldSkills, repo.SkillFieldLayouts, repo.SkillFieldCooldowns, repo.SkillFieldPoints, repo.SkillFieldTrees); err != nil {
			return err
		}
		if err := repo.SaveQuestFields(ctx, tx.Quest, finalQuests, repo.QuestFieldStates, repo.QuestFieldProgress); err != nil {
			return err
		}
		if !req.Revalidate() {
			return ErrGoldenGrowthCapsule
		}
		result = GoldenGrowthCapsuleResult{
			ItemID: d.ItemID, Remaining: stack.Count, ChangedSlots: []int16{req.SlotIndex},
			Character: c, Skill: skills, Quest: finalQuests, Progression: plan,
			Transition: transition, TargetLevel: target, PreviousLevel: previousLevel,
			BranchChosen: transition.FirstGrowType, QuestPlan: storyPlan,
			FamilyQuestIDs: familyIDs,
			AbyssQuestIDs:  familyPlan.AbyssQuestIDs,
			SlotQuestIDs:   familyPlan.SlotQuestIDs,
			SlotsExpanded:  familyPlan.SlotsExpanded,
		}
		return nil
	})
	if err != nil {
		return GoldenGrowthCapsuleResult{}, err
	}
	return result, nil
}

// goldenGrowthCapsuleTransition 把「客户端想选的职业分支」翻译成一次真实的成长段变更。
//
//   - 目标与当前分支相同：不换职业，只按目标等级重建默认技能（保留觉醒段）。
//   - 当前未转职（低四位 0）：走任务转职的同一前置与分支存在性校验。
//   - 当前已转职：走已核实的转职变更规则，保留已获得的觉醒段。
func goldenGrowthCapsuleTransition(profiles *profession.Profiles, catalog *skill.Table, job int, grow int, target byte) (profession.Transition, error) {
	current := byte(grow)
	first, stage := profession.Decode(current)
	if target > 0x0f {
		return profession.Transition{}, ErrGoldenGrowthCapsule
	}
	if target == first {
		return profession.Transition{
			Kind: profession.KindClassChange, ChainType: 1, GrowNumber: first,
			PreviousGrowType: current, NewGrowType: current,
			FirstGrowType: first, AwakeningStage: stage,
		}, nil
	}
	if first == 0 && stage == 0 {
		return profiles.PlanTransition(byte(job), current, profession.Request{
			Kind: profession.KindClassChange, ChainType: 1, GrowNumber: target, JobChangeQuest: 1,
		})
	}
	return profiles.PlanBranchChange(catalog, byte(job), current, target, stage != 0)
}

func goldenGrowthCapsuleStackUsable(stack repo.ItemStack, now time.Time) bool {
	kind := strings.TrimSpace(stack.Extra["item_kind"])
	return stack.Count > 0 && stack.Count <= math.MaxInt32 && (stack.ExpireAt.IsZero() || now.Before(stack.ExpireAt)) &&
		(kind == "" || strings.EqualFold(kind, "stackable")) && !itemlock.IsLockedAt(stack, now)
}

// applyGoldenGrowthCapsuleAwakening 把任务归档里出现的觉醒段真正落地：
// 成长段按段推进（0→1→2），技能表按段补发。只标任务完成而不改成长段，会让
// 角色到 90 级却没有一觉/二觉，所以这里必须同事务落一次。
//
// 返回 true 表示这一轮确实推进了觉醒段（调用方据此再规划一次，把二觉任务也收进来）。
func applyGoldenGrowthCapsuleAwakening(req GoldenGrowthCapsuleRequest, job byte, level int, stages []byte, character *repo.CharacterRecord, skills *repo.SkillRecord, points repo.SkillPointState) (bool, error) {
	if len(stages) == 0 || character == nil || skills == nil {
		return false, nil
	}
	_, current := profession.Decode(byte(character.Stats["grow_type"]))
	applied := false
	for _, stage := range stages {
		if stage == 0 || stage > 2 || stage <= current {
			continue
		}
		transition, err := req.Profiles.PlanTransition(job, byte(character.Stats["grow_type"]), profession.Request{
			Kind: profession.KindAwakening, ChainType: 2, GrowNumber: stage, JobChangeQuest: int(stage) + 1,
		})
		if err != nil {
			// PVF profile 没有该觉醒分支（例如特殊职业）：跳过，不假装成功。
			continue
		}
		next, err := req.Profiles.ApplySkillTransition(req.Skills, job, level, transition, *skills, points)
		if err != nil {
			return applied, err
		}
		*skills = next
		character.Stats["grow_type"] = int64(transition.NewGrowType)
		current = stage
		applied = true
	}
	return applied, nil
}

// GoldenGrowthCapsuleClosedQuestIDs 返回本次真正被关闭/归档的任务 id，供刷新与日志使用。
func GoldenGrowthCapsuleClosedQuestIDs(result GoldenGrowthCapsuleResult) []int64 {
	ids := make([]int64, 0, len(result.ClosedProfessionQuestIDs)+len(result.QuestPlan.ChangedQuestIDs)+len(result.FamilyQuestIDs))
	ids = append(ids, result.ClosedProfessionQuestIDs...)
	ids = append(ids, result.QuestPlan.ChangedQuestIDs...)
	ids = append(ids, result.QuestPlan.ChangedLinkedSubIDs...)
	ids = append(ids, result.FamilyQuestIDs...)
	return ids
}
