package inventory

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"time"

	"longheng.io/server/internal/modules/dnf/jobmap"
	"longheng.io/server/internal/modules/dnf/profession"
	"longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/skill"
)

// 历史数据修复的授权边界。
//
// 黄金成长胶囊的授权记录（quest 包的 story_ticket_v1_* 命名空间）只在一次真实的
// 胶囊结算里才会写入，并且记录结算当时的「来源物品」和「截止等级（角色等级-1）」。
// 历史修复只认这两个已核实的边界：
//
//	84 -> 85 级目标（旧版 PVF 的真实数值，[levelUpByTable] 1 10 85）
//	89 -> 90 级目标（本服把目标抬到 90 后落地的授权）
//
// 没有真实授权记录的角色，即便等级很高也不进入修复：等级不是授权。
const (
	// GoldenGrowthCapsuleAuditedItemID 是「宇尤的黄金成长胶囊」（op515/190，带分支选择）。
	GoldenGrowthCapsuleAuditedItemID int64 = 490702738
	// MaxLevelCapsuleAuditedItemID 是「满级胶囊」（op418 `[level up ticket]` +
	// `[private level target] 90`；1~89 级可用，不改成长段）。它同样是一步到 90，
	// 同样需要补主线/深渊/左右槽，所以并进同一套历史修复。
	MaxLevelCapsuleAuditedItemID int64 = 990029201
	// GoldenGrowthProfessionChoicesMarker 记录历史上职业选择任务的修复已完成。
	GoldenGrowthProfessionChoicesMarker = "golden_growth_profession_choices_v1"
	// GoldenGrowthQuestFamiliesMarker 记录「主线全量 + 深渊派对 + 左右槽与耳环」已经对
	// 这名角色执行过。v4 收进了「一觉/二觉任务是 [achievement] 等级」这条修正，
	GoldenGrowthQuestFamiliesMarker = "golden_growth_quest_families_v4"
)

// goldenGrowthCapsuleAuditedItems 是允许触发历史修复的两枚道具：
// 黄金成长胶囊（490702738）与满级胶囊（990029201）。
var goldenGrowthCapsuleAuditedItems = map[int64]struct{}{
	GoldenGrowthCapsuleAuditedItemID: {},
	MaxLevelCapsuleAuditedItemID:     {},
}

var goldenGrowthCapsuleRepairCutoffs = []int{84, 89}

var (
	ErrGoldenGrowthQuestRepair      = errors.New("黄金成长胶囊历史任务修复的前置条件不满足")
	ErrGoldenGrowthQuestRepairState = errors.New("黄金成长胶囊历史修复的授权记录或角色状态不合法")
)

type GoldenGrowthQuestRepairRequest struct {
	AccountID, CharacterID string
	Catalog                *quest.Catalog
	// Profiles / Skills 用于把觉醒任务真正落地（成长段 + 技能）。缺省时只归档任务。
	Profiles *profession.Profiles
	Skills   *skill.Table
	// Character / Quest 是调用方已加载的记录；修复会重新在事务里重读复核，
	// 这里的值只用于「没有授权记录就没有修复」这一 O(1) 预判。
	Character repo.CharacterRecord
	Quest     repo.QuestRecord
	Now       time.Time
}

type GoldenGrowthQuestRepairResult struct {
	Character repo.CharacterRecord
	Quest     repo.QuestRecord
	Applied   bool
	Reason    string
	Cutoff    int
	// FamilyQuestIDs / AbyssQuestIDs / SlotQuestIDs 是本次补齐的三族任务。
	FamilyQuestIDs []int64
	AbyssQuestIDs  []int64
	SlotQuestIDs   []int64
	SlotsExpanded  bool
}

// ReconcileGoldenGrowthCapsuleQuests 处理「直升已经成功、但任务账没有补齐」的历史数据。
// 两件事各带自己的幂等标记：
//
//  1. 关闭与当前职业/成长段冲突的职业选择任务（不发奖励）；
//  2. 自动完成主线（截止等级-1）、深渊派对归档、左右槽与耳环槽位。
//
// 只用 upsert 任务账与角色 stat 上的标记，不动背包、技能、等级和奖励。
func ReconcileGoldenGrowthCapsuleQuests(ctx context.Context, g repo.Group, req GoldenGrowthQuestRepairRequest) (GoldenGrowthQuestRepairResult, error) {
	if g.CharacterSettlement == nil || g.Character == nil || g.Quest == nil || req.Catalog == nil {
		return GoldenGrowthQuestRepairResult{}, ErrGoldenGrowthQuestRepair
	}
	if req.AccountID == "" || req.CharacterID == "" || req.Now.IsZero() {
		return GoldenGrowthQuestRepairResult{}, ErrGoldenGrowthQuestRepair
	}
	// 绝大多数字符号都没有胶囊授权：先在调用方给的快照上看一次，避免无谓的事务。
	if !goldenGrowthCapsuleHasRepairAuthorization(req.Character) {
		return GoldenGrowthQuestRepairResult{Reason: "no_authorization"}, nil
	}
	if _, done := req.Character.Stats[GoldenGrowthProfessionChoicesMarker]; done {
		if _, familiesDone := req.Character.Stats[GoldenGrowthQuestFamiliesMarker]; familiesDone {
			return GoldenGrowthQuestRepairResult{Reason: "already_reconciled"}, nil
		}
	}
	var result GoldenGrowthQuestRepairResult
	err := g.CharacterSettlement.WithinCharacterSettlement(ctx, req.CharacterID, func(tx repo.Group) error {
		if tx.Character == nil || tx.Quest == nil {
			return ErrGoldenGrowthQuestRepair
		}
		character, found, err := tx.Character.Load(ctx, req.CharacterID)
		if err != nil {
			return err
		}
		if !found || character.CharacterID != req.CharacterID || character.AccountID != req.AccountID || character.Stats["delete_flag"] != 0 {
			return ErrGoldenGrowthQuestRepair
		}
		authorization, ok, err := quest.ReadTicketStoryAuthorization(character)
		if err != nil || !ok || !goldenGrowthCapsuleAuditedItem(authorization.SourceItemID) || authorization.Generation < 1 {
			return ErrGoldenGrowthQuestRepairState
		}
		if !goldenGrowthCapsuleRepairBoundary(authorization.Cutoff, character.Level) {
			result.Reason = fmt.Sprintf("cutoff=%d not audited", authorization.Cutoff)
			return nil
		}
		_, professionDone := character.Stats[GoldenGrowthProfessionChoicesMarker]
		_, familiesDone := character.Stats[GoldenGrowthQuestFamiliesMarker]
		if professionDone && familiesDone {
			result.Reason = "already_reconciled"
			return nil
		}
		job, err := strconv.Atoi(character.Job)
		if err != nil || !jobmap.Valid(job) {
			return ErrGoldenGrowthQuestRepair
		}
		grow, valid := repo.CharacterGrowTypeInDomain(character)
		if !valid {
			return ErrGoldenGrowthQuestRepair
		}
		record, found, err := tx.Quest.Load(ctx, req.CharacterID)
		if err != nil {
			return err
		}
		if !found {
			record = repo.QuestRecord{CharacterID: req.CharacterID}
		}
		if record.CharacterID != req.CharacterID {
			return ErrGoldenGrowthQuestRepair
		}
		character = repo.CloneCharacter(character)
		if character.Stats == nil {
			character.Stats = map[string]int64{}
		}
		repaired := record
		changed := false
		branch, _ := repo.DecodeCharacterGrowType(grow)
		if !professionDone {
			if branch == 0 {
				// 未转职角色（典型：用「满级胶囊」从 1 级直接到 90）：绝不能清职业任务，
				// 那是玩家唯一的转职入口。只落标记，避免每次登录重试。
				character.Stats[GoldenGrowthProfessionChoicesMarker] = authorization.Revision
			} else {
				branchQuests, err := req.Catalog.PlanBranchChangeQuests(repaired, job, grow, character.Level, false, req.Now)
				if err != nil {
					return err
				}
				if !reflect.DeepEqual(repaired, branchQuests) {
					repaired = branchQuests
					changed = true
				}
				character.Stats[GoldenGrowthProfessionChoicesMarker] = authorization.Revision
			}
		}
		if !familiesDone {
			// 与胶囊同一条路径：主线全量归档 + 深渊派对 + 左右槽/耳环；已有分支的角色
			// 连觉醒段一起落地（成长的落地由分支是否已存在决定，未转职角色不做觉醒）。
			finalQuests := repaired
			var skills repo.SkillRecord
			skillsLoaded := false
			if req.Profiles != nil && req.Skills != nil && tx.Skill != nil {
				loaded, found, err := tx.Skill.Load(ctx, req.CharacterID)
				if err != nil {
					return err
				}
				if found && loaded.CharacterID == req.CharacterID {
					skills, skillsLoaded = loaded, true
				}
			}
			familyIDs := make([]int64, 0, 32)
			// 角色已经有分支时才把转职/觉醒任务一起归档；分支为 0 的角色要保留转职路。
			branch, _ := repo.DecodeCharacterGrowType(grow)
			includeProfession := branch != 0
			for round := 0; round < 3; round++ {
				plan, err := req.Catalog.PlanQuestFamilyAutoClear(finalQuests, &character, quest.QuestFamilyAutoClearRequest{
					CutoffLevel: character.Level - 1, Families: quest.GoldenGrowthQuestFamilies(), CompleteAll: true,
					IncludeProfessionQuests: includeProfession, Now: req.Now,
				})
				if err != nil {
					return err
				}
				finalQuests = plan.Record
				familyIDs = append(familyIDs, plan.ChangedQuestIDs...)
				if !skillsLoaded || len(plan.AwakeningStages) == 0 {
					break
				}
				applied, err := applyGoldenGrowthCapsuleAwakening(GoldenGrowthCapsuleRequest{Profiles: req.Profiles, Skills: req.Skills},
					byte(job), character.Level, plan.AwakeningStages, &character, &skills, skills.Points)
				if err != nil {
					return err
				}
				if applied {
					if err := repo.SaveSkillFields(ctx, tx.Skill, skills, repo.SkillFieldSkills, repo.SkillFieldLayouts, repo.SkillFieldCooldowns, repo.SkillFieldPoints, repo.SkillFieldTrees); err != nil {
						return err
					}
				} else {
					break
				}
			}
			repaired = finalQuests
			changed = changed || len(familyIDs) > 0
			result.FamilyQuestIDs = familyIDs
			result.AbyssQuestIDs = nil
			result.SlotQuestIDs = nil
			result.SlotsExpanded = character.Stats["ex_equip_slot_stat"] != 0
			character.Stats[GoldenGrowthQuestFamiliesMarker] = authorization.Revision
		}
		character.UpdatedAt = req.Now
		if changed {
			if err := repo.SaveQuestFields(ctx, tx.Quest, repaired, repo.QuestFieldStates, repo.QuestFieldProgress); err != nil {
				return err
			}
		}
		if err := repo.SaveCharacterFields(ctx, tx.Character, character, repo.CharacterFieldStats); err != nil {
			return err
		}
		result.Character, result.Quest = character, repaired
		result.Applied = true
		result.Cutoff = authorization.Cutoff
		result.Reason = "quest_families_reconciled"
		return nil
	})
	if err != nil {
		return GoldenGrowthQuestRepairResult{}, err
	}
	return result, nil
}

// goldenGrowthCapsuleAuditedItem 判断授权来源是不是已核实的一步到 90 道具。
func goldenGrowthCapsuleAuditedItem(itemID int64) bool {
	_, ok := goldenGrowthCapsuleAuditedItems[itemID]
	return ok
}

func goldenGrowthCapsuleHasRepairAuthorization(character repo.CharacterRecord) bool {
	authorization, ok, err := quest.ReadTicketStoryAuthorization(character)
	return err == nil && ok && goldenGrowthCapsuleAuditedItem(authorization.SourceItemID) && authorization.Generation >= 1
}

// goldenGrowthCapsuleRepairBoundary 只放行已核实的授权截止等级，且角色确实已经越过它。
// 84 对应旧 PVF 的 85 级目标；89 对应 90 级目标。其它截止等级一律不修。
func goldenGrowthCapsuleRepairBoundary(cutoff, level int) bool {
	for _, audited := range goldenGrowthCapsuleRepairCutoffs {
		if cutoff == audited && level >= audited+1 {
			return true
		}
	}
	return false
}
