package quest

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/achievement"
	"longheng.io/server/internal/modules/dnf/creaturestate"
	"longheng.io/server/internal/modules/dnf/experiencebuff"
	dnfhonor "longheng.io/server/internal/modules/dnf/honor"
	"longheng.io/server/internal/modules/dnf/jobmap"
	"longheng.io/server/internal/modules/dnf/profession"
	"longheng.io/server/internal/modules/dnf/progression"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfskill "longheng.io/server/internal/modules/dnf/skill"
)

var (
	ErrFinishSettlementUnavailable      = errors.New("dnf quest finish settlement is unavailable")
	ErrFinishQuestNotPending            = errors.New("dnf quest is not pending a finish reward")
	ErrFinishQuestCompletionConflict    = errors.New("dnf quest finish completion key conflicts with persisted state")
	ErrFinishQuestionAnswerRequired     = errors.New("dnf question quest requires a persisted answer")
	ErrFinishQuestSettlementStale       = errors.New("dnf quest finish replay receipt is stale")
	ErrFinishQuestSettlementCorrupt     = errors.New("dnf quest finish settlement receipt is corrupt")
	ErrFinishQuestMultiplierUnsupported = errors.New("dnf quest finish multiplier is unsupported")
	ErrFinishQuestCommitTimeRequired    = errors.New("dnf quest finish commit time is required")
	ErrFinishItemAllocatorRequired      = errors.New("dnf quest finish item allocator is required")
	ErrFinishProgressionUnproven        = errors.New("dnf quest finish progression is outside proven PVF thresholds")
	ErrFinishExperienceBonusInvalid     = errors.New("dnf quest finish experience bonus is invalid")
	ErrFinishProfessionUnavailable      = errors.New("dnf quest finish profession resources are unavailable")
	ErrFinishRequiredItemsMissing       = errors.New("dnf quest finish required items are missing")
	ErrFinishRequiredGoldMissing        = errors.New("dnf quest finish required gold is missing")
	ErrFinishMaximumLevelInvalid        = errors.New("dnf quest finish maximum character level is invalid")
	ErrFinishCharacterAboveMaximumLevel = errors.New("dnf quest finish character level exceeds the trusted maximum")
	ErrFinishHonorTablesUnavailable     = errors.New("dnf quest finish honor tables are unavailable")
)

const (
	finishRewardGranted          = "granted"
	finishSettlementReceiptKey   = "settlement_receipt_v1"
	finishSettlementReceiptLevel = 1
	finishDefaultMaximumLevel    = 90
)

// FinishItemGrantRequest is a PVF-backed item delta which must be placed into
// the transaction-scoped inventory clone. The bridge supplies the allocator
// because current item category ranges and raw entries are current-EXE/PVF
// concerns, while the quest owner retains the atomic transaction boundary.
type FinishItemGrantRequest struct {
	QuestID       int64
	CompletionKey string
	Source        string
	ItemID        int64
	Count         int64
}

// FinishCommittedItem is the exact post-allocation item receipt. RawEntry is a
// deep copy of the current 0x77 inventory row after the grant was applied.
type FinishCommittedItem struct {
	SlotKey     string `json:"slot_key"`
	ListType    byte   `json:"list_type,omitempty"`
	SlotIndex   uint16 `json:"slot_index"`
	ItemID      int64  `json:"item_id"`
	Delta       int64  `json:"delta"`
	PostCount   int64  `json:"post_count"`
	CountOrSeed uint32 `json:"count_or_seed"`
	RawEntry    []byte `json:"raw_entry"`
}

type FinishCommittedCurrency struct {
	Name      string `json:"name"`
	Delta     int64  `json:"delta"`
	PostValue int64  `json:"post_value"`
}

// FinishConsumedItem records one quest-submit material stack consumed by the
// finish transaction. SlotKey is the current list:slot owner key; the current
// EXE finish ACK subtracts Delta from SlotIndex, while post-finish refreshes
// use RawEntry when the stack remains or a delete row when PostCount is zero.
type FinishConsumedItem struct {
	SlotKey   string `json:"slot_key"`
	SlotIndex uint16 `json:"slot_index"`
	ItemID    int64  `json:"item_id"`
	Delta     int64  `json:"delta"`
	PostCount int64  `json:"post_count"`
	RawEntry  []byte `json:"raw_entry,omitempty"`
}

// FinishTerminalChildSettlement attributes the asset changes made for a
// zero-progress child which the client folded into the parent's final finish.
type FinishTerminalChildSettlement struct {
	QuestID       int64                     `json:"quest_id"`
	CompletionKey string                    `json:"completion_key"`
	Source        string                    `json:"source"`
	Items         []FinishCommittedItem     `json:"items,omitempty"`
	ConsumedItems []FinishConsumedItem      `json:"consumed_items,omitempty"`
	Currency      []FinishCommittedCurrency `json:"currency,omitempty"`
}

// 一个PVF奖励数量可对应多格独立装备。每格回执的Delta之和必须等于请求数量，
// 分配器只修改事务副本；任何一格失败仍由任务结算事务整笔回滚。
type FinishItemAllocator func(*dnfrepo.InventoryRecord, FinishItemGrantRequest) ([]FinishCommittedItem, error)

type FinishCommitInput struct {
	TitleDefinition               *achievement.Definition
	AccountID                     string
	CharacterID                   string
	QuestID                       int64
	RewardSelectIndex             uint16
	HasRewardSelect               bool
	Multiplier                    uint16
	MainQuestExperienceMultiplier int
	MainQuestExperiencePercent    int
	ExpectedCompletionKey         string
	CommittedAt                   time.Time
	Progression                   *progression.Tables
	MaximumCharacterLevel         int
	LoadHonorTables               func(context.Context) (*dnfhonor.Tables, error)
	ExperienceBonusPercent        int64
	AllocateItem                  FinishItemAllocator
	ProfessionProfiles            *profession.Profiles
	SkillCatalog                  *dnfskill.Table
	SingleQuestCoupon             *UseClearCouponInput
}

// FinishCommitResult is a detached post-commit snapshot. Every map, slice and
// raw row is cloned before it crosses the domain boundary. It contains no
// opcode or packet fields and is shared by town op34 and dungeon settlement.
type FinishCommitResult struct {
	ResumedStoryQuestIDs       []int64
	CharacterID                string
	CompletionKey              string
	Source                     string
	QuestID                    int64
	AtomicCommitted            bool
	Replayed                   bool
	BaseExperienceDelta        uint32
	ExperienceBonusDelta       uint32
	ExperienceDelta            uint32
	HonorExpertGain            uint32
	PreviousLevel              int
	NewLevel                   int
	PreviousExperience         uint32
	NewExperience              uint32
	SPDelta                    int
	TPDelta                    int
	Items                      []FinishCommittedItem
	ConsumedItems              []FinishConsumedItem
	Currency                   []FinishCommittedCurrency
	PostCommitCharacter        dnfrepo.CharacterRecord
	PostCommitSkill            dnfrepo.SkillRecord
	PostCommitInventory        dnfrepo.InventoryRecord
	PostCommitAccountInventory dnfrepo.AccountInventoryRecord
	PostCommitQuest            dnfrepo.QuestRecord
	PostCommitStoryBooks       StoryBooks
	TerminalChildren           []FinishTerminalChildSettlement
	Profession                 profession.Transition
	ProfessionGrants           []profession.Grant
	HasProfession              bool
	ExpertJobType              byte
	HasExpertJob               bool
	HasSlotExpansion           bool
	SlotExpansionIndex         uint32
	SlotExpansionBit           byte
	// HasHellChallenge 见 FinishRewardPlan：`[reward type] `[hell challenge]`` 这一档
	// 只让任务能归档，不发放任何资产（深渊派对的计数没有可证的存储位置）。
	HasHellChallenge   bool
	HellChallengeValue int64
}

type finishSettlementReceipt struct {
	ResumedStoryQuestIDs []int64                         `json:"resumed_story_quest_ids,omitempty"`
	Version              int                             `json:"version"`
	CharacterID          string                          `json:"character_id"`
	CompletionKey        string                          `json:"completion_key"`
	Source               string                          `json:"source"`
	QuestID              int64                           `json:"quest_id"`
	BaseExperienceDelta  uint32                          `json:"base_experience_delta,omitempty"`
	ExperienceBonusDelta uint32                          `json:"experience_bonus_delta,omitempty"`
	ExperienceDelta      uint32                          `json:"experience_delta"`
	HonorExpertGain      uint32                          `json:"honor_expert_gain,omitempty"`
	PostHonorLevel       *uint32                         `json:"post_honor_expert_level,omitempty"`
	PostHonorProgress    *uint64                         `json:"post_honor_expert_progress_experience,omitempty"`
	PreviousLevel        int                             `json:"previous_level"`
	NewLevel             int                             `json:"new_level"`
	PreviousExperience   uint32                          `json:"previous_experience"`
	NewExperience        uint32                          `json:"new_experience"`
	SPDelta              int                             `json:"sp_delta"`
	TPDelta              int                             `json:"tp_delta"`
	PostSkillPoints      dnfrepo.SkillPointState         `json:"post_skill_points"`
	Items                []FinishCommittedItem           `json:"items,omitempty"`
	ConsumedItems        []FinishConsumedItem            `json:"consumed_items,omitempty"`
	Currency             []FinishCommittedCurrency       `json:"currency,omitempty"`
	TerminalChildren     []FinishTerminalChildSettlement `json:"terminal_children,omitempty"`
	Profession           profession.Transition           `json:"profession,omitempty"`
	ProfessionGrants     []profession.Grant              `json:"profession_grants,omitempty"`
	HasProfession        bool                            `json:"has_profession,omitempty"`
	ExpertJobType        byte                            `json:"expert_job_type,omitempty"`
	HasExpertJob         bool                            `json:"has_expert_job,omitempty"`
	HasSlotExpansion     bool                            `json:"has_slot_expansion,omitempty"`
	SlotExpansionIndex   uint32                          `json:"slot_expansion_index,omitempty"`
	SlotExpansionBit     byte                            `json:"slot_expansion_bit,omitempty"`
	HasHellChallenge     bool                            `json:"has_hell_challenge,omitempty"`
	HellChallengeValue   int64                           `json:"hell_challenge_value,omitempty"`
}

// ApplyFinishSettlement validates the Phase-A pending marker and atomically
// commits quest state, PVF experience/SP, and PVF item rewards. A same-key
// replay returns the persisted receipt without granting twice; a different or
// no-longer-current receipt fails closed.
func (o *Owner) ApplyFinishSettlement(
	ctx context.Context,
	catalog *Catalog,
	input FinishCommitInput,
) (FinishCommitResult, error) {
	if o == nil || o.repositories.CharacterSettlement == nil || catalog == nil || input.Progression == nil {
		return FinishCommitResult{}, ErrFinishSettlementUnavailable
	}
	input.AccountID = strings.TrimSpace(input.AccountID)
	input.CharacterID = strings.TrimSpace(input.CharacterID)
	input.ExpectedCompletionKey = strings.TrimSpace(input.ExpectedCompletionKey)
	if input.AccountID == "" || input.CharacterID == "" {
		return FinishCommitResult{}, ErrCharacterRequired
	}
	if input.QuestID <= 0 || input.QuestID > math.MaxUint16 {
		return FinishCommitResult{}, ErrQuestIDRequired
	}
	if input.Multiplier != 1 {
		return FinishCommitResult{}, fmt.Errorf("%w: multiplier=%d", ErrFinishQuestMultiplierUnsupported, input.Multiplier)
	}
	mainQuestExperienceMultiplier, err := normalizeMainQuestExperienceMultiplier(input.MainQuestExperienceMultiplier)
	if err != nil {
		return FinishCommitResult{}, err
	}
	mainQuestExperiencePercent, err := normalizeMainQuestExperiencePercent(input.MainQuestExperiencePercent)
	if err != nil {
		return FinishCommitResult{}, err
	}
	if input.CommittedAt.IsZero() {
		return FinishCommitResult{}, ErrFinishQuestCommitTimeRequired
	}
	if input.ExperienceBonusPercent < 0 {
		return FinishCommitResult{}, fmt.Errorf("%w: percent=%d", ErrFinishExperienceBonusInvalid, input.ExperienceBonusPercent)
	}
	maximumLevel, err := normalizeFinishMaximumCharacterLevel(input.MaximumCharacterLevel)
	if err != nil {
		return FinishCommitResult{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var candidate FinishCommitResult
	err = o.repositories.CharacterSettlement.WithinCharacterSettlement(ctx, input.CharacterID, func(tx dnfrepo.Group) error {
		if tx.AccountInventory == nil || tx.Character == nil || tx.Quest == nil || tx.Skill == nil || tx.Inventory == nil || tx.Equipment == nil {
			return ErrFinishSettlementUnavailable
		}
		character, found, err := tx.Character.Load(ctx, input.CharacterID)
		if err != nil {
			return err
		}
		if !found {
			return ErrCharacterNotFound
		}
		character = dnfrepo.CloneCharacter(character)
		if strings.TrimSpace(character.CharacterID) != input.CharacterID || strings.TrimSpace(character.AccountID) != input.AccountID {
			return fmt.Errorf("%w: character=%q account=%q", ErrCharacterNotFound, character.CharacterID, character.AccountID)
		}
		accountInventory, accountInventoryFound, err := tx.AccountInventory.Load(ctx, input.AccountID)
		if err != nil {
			return err
		}
		if accountInventoryFound && strings.TrimSpace(accountInventory.AccountID) != input.AccountID {
			return fmt.Errorf("%w: account inventory owner=%q", ErrFinishSettlementUnavailable, accountInventory.AccountID)
		}
		accountInventory = dnfrepo.CloneAccountInventory(accountInventory)
		accountInventory.AccountID = input.AccountID

		quests, found, err := tx.Quest.Load(ctx, input.CharacterID)
		if err != nil {
			return err
		}
		if !found || strings.TrimSpace(quests.CharacterID) != input.CharacterID {
			return ErrFinishQuestNotPending
		}
		quests = dnfrepo.CloneQuest(quests)
		state, field, known := mutableQuestState(&quests, input.QuestID)
		if !known {
			return ErrFinishQuestNotPending
		}
		definition, definitionKnown := catalog.Find(input.QuestID)
		if !definitionKnown {
			return ErrQuestDefinitionMissing
		}
		if isActiveQuestStatus(state.Status) && isPVPRank(definition) {
			if !rankSatisfied(definition, character.Stats["pvp_grade"]) {
				return ErrFinishQuestNotPending
			}
			// Also reconcile a historical active row that missed its promotion.
			state = projectRank(state, definition, character.Stats["pvp_grade"], input.CommittedAt.UTC())
		}
		if catalog.IsStoryBookQuest(input.QuestID) && input.SingleQuestCoupon != nil {
			return ErrCouponClearUnavailable
		}
		if isActiveQuestStatus(state.Status) && normalizeQuestTag(definition.Type) == "question" {
			answer, ok := questionAnswerFromState(state)
			if !ok || int(answer) >= definition.QuestionOptionCount {
				return ErrFinishQuestionAnswerRequired
			}
		}

		skill, found, err := tx.Skill.Load(ctx, input.CharacterID)
		if err != nil {
			return err
		}
		if !found || strings.TrimSpace(skill.CharacterID) != input.CharacterID {
			return fmt.Errorf("%w: skill record", ErrFinishSettlementUnavailable)
		}
		skill = dnfrepo.CloneSkill(skill)
		previousSkill := dnfrepo.CloneSkill(skill)
		previousSkillPoints := skill.Points
		inventory, found, err := tx.Inventory.Load(ctx, input.CharacterID)
		if err != nil {
			return err
		}
		if !found || strings.TrimSpace(inventory.CharacterID) != input.CharacterID {
			return fmt.Errorf("%w: inventory record", ErrFinishSettlementUnavailable)
		}
		if err := dnfrepo.BindInventoryContainerState(ctx, o.repositories.Settings, &inventory); err != nil {
			return err
		}
		inventory = dnfrepo.CloneInventory(inventory)
		if equipment, equipmentFound, err := tx.Equipment.Load(ctx, input.CharacterID); err != nil {
			return err
		} else if equipmentFound && strings.TrimSpace(equipment.CharacterID) != input.CharacterID {
			return fmt.Errorf("%w: equipment owner=%q", ErrFinishSettlementUnavailable, equipment.CharacterID)
		}

		now := input.CommittedAt.UTC()
		var couponConsumed []FinishConsumedItem
		if input.SingleQuestCoupon != nil {
			used, err := consumeSingleQuestCoupon(&inventory, character, state, definition, *input.SingleQuestCoupon)
			if err != nil {
				return err
			}
			couponConsumed = append(couponConsumed, used)
			state.ProgressValue = 0
		}
		questFields := []dnfrepo.QuestField{field}
		var terminalChildren []finishTerminalChild
		if isActiveQuestStatus(state.Status) && input.SingleQuestCoupon == nil {
			decision := planFinishQuestClear(catalog, &quests, input.QuestID, now)
			if decision.clear {
				if decision.trigger != 0 {
					return ErrFinishQuestNotPending
				}
				for _, linkedField := range decision.changedFields {
					questFields = mergeQuestChangedField(questFields, linkedField)
				}
				terminalChildren = decision.terminalChildren
				if state.ProgressValue != 0 {
					state.ProgressValue = 0
					state.UpdatedAt = now
					switch field {
					case dnfrepo.QuestFieldStates:
						quests.States[input.QuestID] = state
					case dnfrepo.QuestFieldProgress:
						quests.Progress[input.QuestID] = state
					default:
						return ErrFinishQuestNotPending
					}
				}
			}
		}

		completionKey := strings.TrimSpace(state.Extra["completion_key"])
		if completionKey == "" && isActiveQuestStatus(state.Status) && state.ProgressValue == 0 && strings.TrimSpace(state.Extra["reward_state"]) == "" {
			// NPC/dialogue profession quests do not pass through dungeon clear-map
			// Phase A. Their durable completion proof is the accepted quest row
			// itself with a zero trigger. Derive the key from persisted acceptance
			// state so a rolled-back/retried op34 produces the same identity.
			proofTime := state.UpdatedAt.UTC().UnixNano()
			if proofTime == 0 {
				proofTime = quests.UpdatedAt.UTC().UnixNano()
			}
			completionKey = fmt.Sprintf("quest-finish/%s/%d/%d", input.CharacterID, input.QuestID, proofTime)
			if state.Extra == nil {
				state.Extra = make(map[string]string, 8)
			}
			state.Extra["completion_key"] = completionKey
			state.Extra["completion_kind"] = "active_trigger_zero_op34"
			state.Extra["reward_state"] = clearMapRewardPending
		}
		if completionKey == "" {
			return ErrFinishQuestNotPending
		}
		if input.ExpectedCompletionKey != "" && input.ExpectedCompletionKey != completionKey {
			return fmt.Errorf("%w: expected=%q persisted=%q", ErrFinishQuestCompletionConflict, input.ExpectedCompletionKey, completionKey)
		}
		if strings.EqualFold(strings.TrimSpace(state.Extra["reward_state"]), finishRewardGranted) {
			replayed, err := finishResultFromReceipt(input, state, character, skill, inventory, accountInventory, quests)
			if err != nil {
				return err
			}
			candidate = replayed
			if catalog.IsStoryBookQuest(input.QuestID) {
				candidate.PostCommitStoryBooks, err = LoadStoryBooks(ctx, tx.Account, input.AccountID)
				return err
			}
			return nil
		}
		if !isActiveQuestStatus(state.Status) || state.ProgressValue != 0 || strings.TrimSpace(state.Extra["reward_state"]) != clearMapRewardPending {
			return ErrFinishQuestNotPending
		}
		if character.Level > maximumLevel {
			return fmt.Errorf("%w: level=%d maximum=%d", ErrFinishCharacterAboveMaximumLevel, character.Level, maximumLevel)
		}

		jobValue, err := strconv.ParseUint(strings.TrimSpace(character.Job), 10, 8)
		if err != nil || !jobmap.Valid(int(jobValue)) || character.Level <= 0 {
			return fmt.Errorf("%w: level=%d job=%q", ErrQuestNotAcceptable, character.Level, character.Job)
		}
		growTypeValue := character.Stats["grow_type"]
		if growTypeValue < 0 || growTypeValue > math.MaxUint8 {
			return fmt.Errorf("%w: grow_type=%d", ErrQuestNotAcceptable, growTypeValue)
		}
		growType := int(growTypeValue)
		eligibility := EligibilityForCharacter(character, int(jobValue), growType)
		mainQuestExperience := isMainQuestExperienceDefinition(catalog, definition)
		percentageMainQuestExperience := mainQuestExperiencePercent > 0 &&
			isPercentMainQuestExperienceDefinition(definition)
		var reward FinishRewardPlan
		if input.SingleQuestCoupon == nil {
			reward, err = catalog.PlanFinishReward(eligibility, input.QuestID, input.RewardSelectIndex, input.HasRewardSelect)
		} else {
			difficulty := strings.ToUpper(strings.TrimSpace(definition.Difficulty))
			if difficulty == "" {
				difficulty = "G"
			}
			reward = FinishRewardPlan{QuestID: definition.ID, PVFPath: definition.Path, QuestLevel: definition.LevelMin, Difficulty: difficulty, IgnoreLevel4Exp: definition.IgnoreQuestLevel4Exp}
		}
		if err != nil {
			return err
		}
		if reward.HasProfession && (input.ProfessionProfiles == nil || input.SkillCatalog == nil) {
			return ErrFinishProfessionUnavailable
		}
		if reward.HasProfession && reward.HasExpertJob {
			return ErrQuestRewardMalformed
		}
		if reward.HasProfession {
			reward.Profession, err = input.ProfessionProfiles.PlanTransition(byte(jobValue), byte(growType), reward.ProfessionRequest)
			if err != nil {
				return err
			}
		}
		// `[attribute] not give exp quest`（NoExperience）：这类任务在结算里
		// **一分经验都不给**（PVF 明确写了不给经验），但任务本身照常归档。
		// 现场报障链上的 3609/3610（梅娅女王子任务）就是这一档。
		var baseExperienceDelta uint32
		var experienceDelta uint32
		var experienceBonusDelta uint32
		if percentageMainQuestExperience {
			if !definition.NoExperience {
				baseExperienceDelta, err = finishMainQuestExperiencePercent(
					input.Progression,
					definition,
					mainQuestExperiencePercent,
				)
				if err != nil {
					return err
				}
			}
			experienceDelta = baseExperienceDelta
		} else if !definition.NoExperience {
			baseExperienceDelta, err = input.Progression.QuestExperience(
				character.Level,
				reward.QuestLevel,
				reward.Difficulty,
				definition.Grade,
				reward.IgnoreLevel4Exp,
			)
			if err != nil {
				return err
			}
		}
		if !percentageMainQuestExperience {
			experienceDelta, experienceBonusDelta = finishExperienceWithBonus(baseExperienceDelta, input.ExperienceBonusPercent)
			potionBonus := experiencebuff.Bonus(character, experiencebuff.Quest, baseExperienceDelta, now)
			potionBonus = min(potionBonus, math.MaxUint32-experienceDelta)
			experienceDelta += potionBonus
			experienceBonusDelta += potionBonus
			if mainQuestExperience {
				baseExperienceDelta, experienceBonusDelta, experienceDelta, err = applyMainQuestExperienceMultiplier(
					baseExperienceDelta,
					experienceBonusDelta,
					experienceDelta,
					mainQuestExperienceMultiplier,
				)
				if err != nil {
					return err
				}
			}
		}
		progressPlan, err := planFinishProgression(input.Progression, character, skill, experienceDelta, maximumLevel)
		if err != nil {
			return err
		}

		if character.Stats == nil {
			character.Stats = make(map[string]int64, 2)
		}
		honorExpertGain, postHonorLevel, postHonorProgress, err := settleFinishMaximumLevelHonor(
			ctx,
			input,
			&character,
			maximumLevel,
			progressPlan.Experience.NewLevel,
			experienceDelta,
		)
		if err != nil {
			return err
		}
		costDefinition := definition
		if input.SingleQuestCoupon != nil {
			costDefinition = Definition{}
		}
		paidCurrency, err := consumeFinishRequiredGold(&character, costDefinition)
		if err != nil {
			return err
		}
		terminalChildSettlements, terminalChildItems, terminalChildConsumed, terminalChildCurrency, err := settleFinishTerminalChildren(
			catalog,
			terminalChildren,
			eligibility,
			&character,
			&inventory,
			&accountInventory,
			input.AllocateItem,
			completionKey,
			input.Progression,
			now,
		)
		if err != nil {
			return err
		}
		requiredItems := finishRequiredItemRules(catalog, costDefinition, eligibility)
		consumedItems, err := consumeFinishRequiredItemsAt(&inventory, &accountInventory, requiredItems, now)
		if err != nil {
			return err
		}
		consumedItems = append(append(terminalChildConsumed, consumedItems...), couponConsumed...)
		currency, err := applyFinishRewardCurrency(&character, input.Progression, reward)
		if err != nil {
			return err
		}
		currency, err = coalesceFinishCurrency(append(append(paidCurrency, terminalChildCurrency...), currency...))
		if err != nil {
			return err
		}

		source := "quest_pvf:" + reward.PVFPath
		if reward.TitleItemID > 0 {
			def := input.TitleDefinition
			if def == nil || def.QuestID <= 0 || def.ClearQuest != input.QuestID || int64(def.Reward.ItemID) != reward.TitleItemID {
				return ErrQuestRewardUnsupported
			}
			if _, err := achievement.GrantQuestTitle(&inventory, &quests, *def, now); err != nil {
				return err
			}
			questFields = mergeQuestChangedField(questFields, dnfrepo.QuestFieldProgress)
		}
		if input.SingleQuestCoupon != nil {
			source = "quest_coupon_exp_only:" + reward.PVFPath
		}
		items, err := allocateFinishRewardItems(&inventory, reward.Items, input.AllocateItem, FinishItemGrantRequest{
			QuestID: input.QuestID, CompletionKey: completionKey, Source: source,
		})
		if err != nil {
			return err
		}
		items, err = coalesceFinishGrantedItems(append(terminalChildItems, items...))
		if err != nil {
			return err
		}
		if len(items) > math.MaxUint8 || len(consumedItems) > math.MaxUint8 {
			return fmt.Errorf("%w: terminal child settlement exceeds finish ACK rows", ErrQuestRewardMalformed)
		}
		if err := progression.ApplyCharacterExperience(&character, &skill, progressPlan.Experience.NewLevel, progressPlan.Experience.NewExperience, progressPlan.SkillPoints.New, now); err != nil {
			return err
		}
		character.UpdatedAt = now
		skill.Points = progressPlan.SkillPoints.New
		if reward.TPBonus > 0 {
			if err := applyPVPTrainingTPReward(&character, &skill, inventory, definition, reward.TPBonus); err != nil {
				return err
			}
		}
		if reward.HasProfession {
			character.Stats["grow_type"] = int64(reward.Profession.NewGrowType)
			skill, err = input.ProfessionProfiles.ApplySkillTransition(
				input.SkillCatalog,
				byte(jobValue),
				progressPlan.Experience.NewLevel,
				reward.Profession,
				skill,
				progressPlan.SkillPoints.New,
			)
			if err != nil {
				return err
			}
		}
		professionGrants, err := finishProfessionGrants(previousSkill, skill, reward.HasProfession)
		if err != nil {
			return err
		}
		if reward.HasExpertJob {
			// characters.expert_job_type is the repository-backed source used by
			// the current USERINFO subtype0 builder. The op34 chain-20 ACK mirrors
			// this same committed value for the online client.
			character.Stats["expert_job_type"] = int64(reward.ExpertJobType)
		}
		if reward.HasSlotExpansion {
			character.Stats["ex_equip_slot_stat"] = character.Stats["ex_equip_slot_stat"] | int64(reward.SlotExpansionBit)
		}
		skill.UpdatedAt = now
		inventory.UpdatedAt = now
		if finishConsumedAccountSharedItems(consumedItems) {
			accountInventory.UpdatedAt = now
		}

		receipt := finishSettlementReceipt{
			Version: finishSettlementReceiptLevel, CharacterID: input.CharacterID,
			CompletionKey: completionKey, Source: source, QuestID: input.QuestID,
			BaseExperienceDelta: baseExperienceDelta, ExperienceBonusDelta: experienceBonusDelta,
			ExperienceDelta: experienceDelta, HonorExpertGain: honorExpertGain,
			PostHonorLevel: postHonorLevel, PostHonorProgress: postHonorProgress,
			PreviousLevel: progressPlan.Experience.PreviousLevel, NewLevel: progressPlan.Experience.NewLevel,
			PreviousExperience: progressPlan.Experience.PreviousExperience, NewExperience: progressPlan.Experience.NewExperience,
			SPDelta:            skill.Points.RemainingSP - previousSkillPoints.RemainingSP,
			TPDelta:            skill.Points.RemainingTP - previousSkillPoints.RemainingTP,
			PostSkillPoints:    skill.Points,
			Items:              cloneFinishItems(items),
			ConsumedItems:      cloneFinishConsumedItems(consumedItems),
			Currency:           append([]FinishCommittedCurrency(nil), currency...),
			TerminalChildren:   cloneFinishTerminalChildren(terminalChildSettlements),
			Profession:         reward.Profession,
			ProfessionGrants:   cloneProfessionGrants(professionGrants),
			HasProfession:      reward.HasProfession,
			ExpertJobType:      reward.ExpertJobType,
			HasExpertJob:       reward.HasExpertJob,
			HasSlotExpansion:   reward.HasSlotExpansion,
			SlotExpansionIndex: reward.SlotExpansionIndex,
			SlotExpansionBit:   reward.SlotExpansionBit,
			HasHellChallenge:   reward.HasHellChallenge,
			HellChallengeValue: reward.HellChallengeValue,
		}
		receiptJSON, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		state.Status = "completed"
		state.ProgressValue = 0
		state.RewardSelectIndex = int64(input.RewardSelectIndex)
		state.Multiplier = 1
		state.UpdatedAt = now
		if state.Extra == nil {
			state.Extra = make(map[string]string, 8)
		}
		state.Extra["reward_state"] = finishRewardGranted
		state.Extra["settlement_source"] = source
		state.Extra[finishSettlementReceiptKey] = string(receiptJSON)
		// 每日任务在这里记下本次完成所属的服务日；读侧投影据此让完成行在
		// 下一个服务日自动失效（见 daily_refresh.go）。非每日任务不写该键。
		markDailyQuestCompletion(&state, definition, now)
		switch field {
		case dnfrepo.QuestFieldStates:
			quests.States[input.QuestID] = state
		case dnfrepo.QuestFieldProgress:
			quests.Progress[input.QuestID] = state
		default:
			return ErrFinishQuestNotPending
		}
		quests.UpdatedAt = now
		for _, parentField := range syncActiveQuestClearParentProgress(catalog, &quests, now) {
			questFields = mergeQuestChangedField(questFields, parentField)
		}

		resumed, resumeChanged, err := catalog.ResumeLevelUpTicketStory(&character, quests, input.QuestID, now)
		if err != nil {
			return err
		}
		if resumeChanged {
			quests = resumed.Record
			for _, f := range resumed.ChangedFields {
				questFields = mergeQuestChangedField(questFields, f)
			}
			receipt.ResumedStoryQuestIDs = append(append([]int64(nil), resumed.ChangedQuestIDs...), resumed.ChangedLinkedSubIDs...)
			encoded, err := json.Marshal(receipt)
			if err != nil {
				return err
			}
			state.Extra[finishSettlementReceiptKey] = string(encoded)
			if field == dnfrepo.QuestFieldStates {
				quests.States[input.QuestID] = state
			} else {
				quests.Progress[input.QuestID] = state
			}
		}
		dnfrepo.AddBattlePassCounter(&character, 13, -1, 1, now)
		if dnfrepo.SeriaWelcomeActiveAt(character, now) {
			character.Stats["seria_returnee_quest_count"] = min(max(character.Stats["seria_returnee_quest_count"], 0), math.MaxInt64-1) + 1
		}
		if err := dnfrepo.SaveCharacterFields(ctx, tx.Character, character, dnfrepo.CharacterFieldBase, dnfrepo.CharacterFieldStats); err != nil {
			return err
		}
		skillFields := []dnfrepo.SkillField{dnfrepo.SkillFieldPoints}
		if reward.HasProfession {
			skillFields = append(skillFields, dnfrepo.SkillFieldSkills, dnfrepo.SkillFieldLayouts, dnfrepo.SkillFieldCooldowns, dnfrepo.SkillFieldTrees)
		}
		if reward.TPBonus > 0 && skill.Trees.Expanded {
			skillFields = append(skillFields, dnfrepo.SkillFieldTrees)
		}
		if err := dnfrepo.SaveSkillFields(ctx, tx.Skill, skill, skillFields...); err != nil {
			return err
		}
		if err := dnfrepo.SaveInventoryFields(ctx, tx.Inventory, inventory, dnfrepo.InventoryFieldSlots); err != nil {
			return err
		}
		for _, item := range items {
			if item.ListType == dnfrepo.PetInventoryListType {
				if _, err := creaturestate.ReconcileInventory(ctx, input.CharacterID, tx.Inventory, tx.Equipment, tx.Pet); err != nil {
					return err
				}
				updatedInventory, found, err := tx.Inventory.Load(ctx, input.CharacterID)
				if err != nil {
					return err
				}
				if !found {
					return creaturestate.ErrInventoryNotFound
				}
				inventory = updatedInventory
				break
			}
		}
		if finishConsumedAccountSharedItems(consumedItems) {
			if err := tx.AccountInventory.Save(ctx, accountInventory); err != nil {
				return err
			}
		}
		var colorlessSpent int64
		for _, consumed := range consumedItems {
			if consumed.ItemID != dnfrepo.ColorlessCubeItemID {
				continue
			}
			if consumed.Delta < 0 || colorlessSpent > math.MaxInt64-consumed.Delta {
				return dnfrepo.ErrActivityInvalid
			}
			colorlessSpent += consumed.Delta
		}
		if err := dnfrepo.RecordColorlessActivity(ctx, tx.Activity, character, colorlessSpent, "quest", now); err != nil {
			return err
		}
		if err := dnfrepo.SaveQuestFields(ctx, tx.Quest, quests, questFields...); err != nil {
			return err
		}

		candidate = finishResultFromCommitted(receipt, false, character, skill, inventory, accountInventory, quests)
		if catalog.IsStoryBookQuest(input.QuestID) {
			candidate.PostCommitStoryBooks, err = clearStoryBook(ctx, tx.Account, input.AccountID, input.QuestID, now)
			return err
		}
		return nil
	})
	if err != nil {
		return FinishCommitResult{}, err
	}
	candidate.AtomicCommitted = true
	return cloneFinishCommitResult(candidate), nil
}

type finishTerminalChild struct {
	questID    int64
	definition Definition
	field      dnfrepo.QuestField
	state      dnfrepo.QuestState
}

type finishQuestClearDecision struct {
	trigger          int64
	changedFields    []dnfrepo.QuestField
	clear            bool
	terminalChildren []finishTerminalChild
}

func finishQuestClearTrigger(catalog *Catalog, record *dnfrepo.QuestRecord, questID int64, completedAt time.Time) (int64, []dnfrepo.QuestField, bool) {
	decision := planFinishQuestClear(catalog, record, questID, completedAt)
	return decision.trigger, decision.changedFields, decision.clear
}

func planFinishQuestClear(catalog *Catalog, record *dnfrepo.QuestRecord, questID int64, completedAt time.Time) finishQuestClearDecision {
	if catalog == nil || record == nil {
		return finishQuestClearDecision{}
	}
	definition, known := catalog.Find(questID)
	if !known {
		return finishQuestClearDecision{}
	}
	tag := normalizeQuestTag(definition.Type)
	if tag != "quest clear" && tag != "clear quest" {
		return finishQuestClearDecision{}
	}
	completed, _ := questStateSets(*record)
	trigger := questClearParentTrigger(definition.IntData, completed)
	if trigger == 0 {
		return finishQuestClearDecision{clear: true}
	}

	// The current client finishes the final linked subquest differently from
	// intermediate linked steps: after its trigger channels reach zero it sends
	// op33 for the parent and then op34 for the parent, without a child op34.
	// Accept that terminal state only when every unresolved PVF child belongs to
	// this parent and is durably active at exactly zero progress.
	children := make([]finishTerminalChild, 0, len(definition.IntData))
	for _, childID := range definition.IntData {
		if childID <= 0 {
			continue
		}
		if _, done := completed[childID]; done {
			continue
		}
		childDefinition, childKnown := catalog.Find(childID)
		childState, childField, stateKnown := mutableQuestState(record, childID)
		if !childKnown || childDefinition.MainQuestID != questID || !stateKnown ||
			!isActiveQuestStatus(childState.Status) || childState.ProgressValue != 0 {
			return finishQuestClearDecision{trigger: trigger, clear: true}
		}
		children = append(children, finishTerminalChild{
			questID: childID, definition: childDefinition, field: childField, state: childState,
		})
	}
	if len(children) == 0 {
		return finishQuestClearDecision{trigger: trigger, clear: true}
	}

	changedFields := make([]dnfrepo.QuestField, 0, 2)
	for _, child := range children {
		child.state.Status = "completed"
		child.state.ProgressValue = 0
		child.state.UpdatedAt = completedAt
		if child.state.Extra == nil {
			child.state.Extra = make(map[string]string, 6)
		}
		child.state.Extra["reward_state"] = finishRewardGranted
		child.state.Extra["settlement_source"] = terminalQuestSource(child.definition)
		child.state.Extra["auto_completed"] = "true"
		child.state.Extra["auto_complete_reason"] = "quest_clear_parent_terminal_zero_trigger"
		child.state.Extra["auto_completed_by_parent"] = strconv.FormatInt(questID, 10)
		switch child.field {
		case dnfrepo.QuestFieldStates:
			record.States[child.questID] = child.state
		case dnfrepo.QuestFieldProgress:
			record.Progress[child.questID] = child.state
		default:
			return finishQuestClearDecision{trigger: trigger, clear: true}
		}
		changedFields = mergeQuestChangedField(changedFields, child.field)
	}
	return finishQuestClearDecision{changedFields: changedFields, clear: true, terminalChildren: children}
}

func settleFinishTerminalChildren(
	catalog *Catalog,
	children []finishTerminalChild,
	eligibility CharacterEligibility,
	character *dnfrepo.CharacterRecord,
	inventory *dnfrepo.InventoryRecord,
	accountInventory *dnfrepo.AccountInventoryRecord,
	allocator FinishItemAllocator,
	parentCompletionKey string,
	tables *progression.Tables,
	now time.Time,
) ([]FinishTerminalChildSettlement, []FinishCommittedItem, []FinishConsumedItem, []FinishCommittedCurrency, error) {
	if len(children) == 0 {
		return nil, nil, nil, nil, nil
	}
	settlements := make([]FinishTerminalChildSettlement, 0, len(children))
	var items []FinishCommittedItem
	var consumed []FinishConsumedItem
	var currency []FinishCommittedCurrency
	for _, child := range children {
		reward, err := catalog.PlanFinishReward(eligibility, child.questID, 0, false)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if reward.TitleItemID > 0 || reward.RewardSelectionUsed || reward.HasProfession || reward.HasExpertJob || reward.HasSlotExpansion {
			return nil, nil, nil, nil, fmt.Errorf(
				"%w: terminal child quest=%d requires an explicit reward decision",
				ErrQuestRewardUnsupported,
				child.questID,
			)
		}
		childConsumed, err := consumeFinishRequiredItemsAt(
			inventory,
			accountInventory,
			finishRequiredItemRules(catalog, child.definition, eligibility),
			now,
		)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		paidCurrency, err := consumeFinishRequiredGold(character, child.definition)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		childCurrency, err := applyFinishRewardCurrency(character, tables, reward)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		childCurrency, err = coalesceFinishCurrency(append(paidCurrency, childCurrency...))
		if err != nil {
			return nil, nil, nil, nil, err
		}
		source := terminalQuestSource(child.definition)
		childCompletionKey := terminalChildCompletionKey(parentCompletionKey, child.questID)
		childItems, err := allocateFinishRewardItems(inventory, reward.Items, allocator, FinishItemGrantRequest{
			QuestID: child.questID, CompletionKey: childCompletionKey, Source: source,
		})
		if err != nil {
			return nil, nil, nil, nil, err
		}
		settlements = append(settlements, FinishTerminalChildSettlement{
			QuestID:       child.questID,
			CompletionKey: childCompletionKey,
			Source:        source,
			Items:         cloneFinishItems(childItems),
			ConsumedItems: cloneFinishConsumedItems(childConsumed),
			Currency:      append([]FinishCommittedCurrency(nil), childCurrency...),
		})
		items = append(items, childItems...)
		consumed = append(consumed, childConsumed...)
		currency = append(currency, childCurrency...)
	}
	return settlements, items, consumed, currency, nil
}

func terminalQuestSource(definition Definition) string {
	return "quest_pvf:" + definition.Path
}

func terminalChildCompletionKey(parentCompletionKey string, childQuestID int64) string {
	return parentCompletionKey + "/terminal-child/" + strconv.FormatInt(childQuestID, 10)
}

func coalesceFinishGrantedItems(items []FinishCommittedItem) ([]FinishCommittedItem, error) {
	if len(items) < 2 {
		return items, nil
	}
	indexBySlot := make(map[string]int, len(items))
	out := make([]FinishCommittedItem, 0, len(items))
	for _, item := range items {
		if index, exists := indexBySlot[item.SlotKey]; exists {
			previous := out[index]
			// Only stackable additions can share a slot. The ACK quantity must
			// contain every grant; the raw entry comes from the final addition.
			if previous.ItemID != item.ItemID || previous.SlotIndex != item.SlotIndex || previous.ListType != item.ListType ||
				previous.Delta != int64(previous.CountOrSeed) || item.Delta != int64(item.CountOrSeed) ||
				previous.Delta > math.MaxUint32-item.Delta {
				return nil, fmt.Errorf("%w: incompatible reward grants in slot %s", ErrQuestRewardMalformed, item.SlotKey)
			}
			item.Delta += previous.Delta
			item.CountOrSeed = uint32(item.Delta)
			out[index] = item
			continue
		}
		indexBySlot[item.SlotKey] = len(out)
		out = append(out, item)
	}
	return out, nil
}

func coalesceFinishCurrency(currencies []FinishCommittedCurrency) ([]FinishCommittedCurrency, error) {
	if len(currencies) < 2 {
		return currencies, nil
	}
	indexByName := make(map[string]int, len(currencies))
	out := make([]FinishCommittedCurrency, 0, len(currencies))
	for _, currency := range currencies {
		name := strings.ToLower(strings.TrimSpace(currency.Name))
		if index, exists := indexByName[name]; exists {
			if (currency.Delta > 0 && out[index].Delta > math.MaxInt64-currency.Delta) || (currency.Delta < 0 && out[index].Delta < math.MinInt64-currency.Delta) {
				return nil, fmt.Errorf("%w: currency %q delta overflow", ErrQuestRewardMalformed, currency.Name)
			}
			out[index].Delta += currency.Delta
			out[index].PostValue = currency.PostValue
			continue
		}
		indexByName[name] = len(out)
		out = append(out, currency)
	}
	return out, nil
}

// syncActiveQuestClearParentProgress ports only the C# completion-transaction
// rule: after a quest becomes cleared, every currently active quest-clear
// parent recomputes its remaining prerequisite count in that same transaction.
// It intentionally changes no protocol field; the existing post-commit quest
// snapshots serialize the persisted trigger values for the current EXE.
func syncActiveQuestClearParentProgress(
	catalog *Catalog,
	record *dnfrepo.QuestRecord,
	now time.Time,
) []dnfrepo.QuestField {
	if catalog == nil || record == nil {
		return nil
	}
	completed, _ := questStateSets(*record)
	changed := make(map[dnfrepo.QuestField]bool, 2)
	syncField := func(field dnfrepo.QuestField, states map[int64]dnfrepo.QuestState) {
		if len(states) == 0 {
			return
		}
		ids := make([]int64, 0)
		for questID, state := range states {
			if isActiveQuestStatus(state.Status) {
				ids = append(ids, questID)
			}
		}
		sort.Slice(ids, func(left, right int) bool { return ids[left] < ids[right] })
		for _, questID := range ids {
			state := states[questID]
			if !isActiveQuestStatus(state.Status) {
				continue
			}
			definition, known := catalog.Find(questID)
			if !known {
				continue
			}
			tag := normalizeQuestTag(definition.Type)
			if tag != "quest clear" && tag != "clear quest" {
				continue
			}
			next := questClearParentTrigger(definition.IntData, completed)
			if next < 0 {
				next = 0
			}
			if state.ProgressValue == next {
				continue
			}
			state.ProgressValue = next
			state.UpdatedAt = now
			states[questID] = state
			changed[field] = true
		}
	}
	syncField(dnfrepo.QuestFieldStates, record.States)
	syncField(dnfrepo.QuestFieldProgress, record.Progress)

	fields := make([]dnfrepo.QuestField, 0, len(changed))
	for _, field := range []dnfrepo.QuestField{dnfrepo.QuestFieldStates, dnfrepo.QuestFieldProgress} {
		if changed[field] {
			fields = append(fields, field)
		}
	}
	return fields
}

// questClearParentTrigger deliberately differs from the accept-time helper:
// an active quest-clear parent with real prerequisites is finishable when all
// of them are completed, so its trigger becomes zero. A malformed/empty
// prerequisite list keeps the existing C# fallback of one.
func questClearParentTrigger(values []int64, completed map[int64]struct{}) int64 {
	hasRequired := false
	missing := int64(0)
	for _, questID := range values {
		if questID <= 0 {
			continue
		}
		hasRequired = true
		if _, exists := completed[questID]; !exists {
			missing++
		}
	}
	if !hasRequired {
		return 1
	}
	return int64(boundedTriggerChannel(missing))
}

func planFinishProgression(
	tables *progression.Tables,
	character dnfrepo.CharacterRecord,
	skill dnfrepo.SkillRecord,
	gain uint32,
	maxLevel int,
) (progression.ExperienceSkillPointPlan, error) {
	if tables == nil || character.Level <= 0 || skill.Points.SyncedLevel != character.Level {
		return progression.ExperienceSkillPointPlan{}, fmt.Errorf("%w: level=%d synced=%d", ErrFinishProgressionUnproven, character.Level, skill.Points.SyncedLevel)
	}
	if maxLevel <= 0 || character.Level > maxLevel {
		return progression.ExperienceSkillPointPlan{}, fmt.Errorf("%w: level=%d maximum=%d", ErrFinishProgressionUnproven, character.Level, maxLevel)
	}
	experienceValue, exists := character.Stats["exp"]
	if !exists || experienceValue < 0 || experienceValue > math.MaxUint32 {
		return progression.ExperienceSkillPointPlan{}, fmt.Errorf("%w: exp=%d present=%t", ErrFinishProgressionUnproven, experienceValue, exists)
	}
	newTotal := uint64(experienceValue) + uint64(gain)
	if newTotal > math.MaxUint32 {
		if character.Level < maxLevel {
			return progression.ExperienceSkillPointPlan{}, progression.ErrExperienceOutOfRange
		}
		// At the level cap the ordinary counter can saturate. Honor settlement
		// still receives the full reward, so later quests remain claimable.
		newTotal = math.MaxUint32
	}
	result := progression.ExperienceResult{
		PreviousLevel: character.Level, PreviousExperience: uint32(experienceValue), Gain: gain,
		NewLevel: character.Level, NewExperience: uint32(newTotal),
	}
	for result.NewLevel < maxLevel {
		threshold, err := tables.ThresholdToNext(result.NewLevel)
		if err != nil {
			return progression.ExperienceSkillPointPlan{}, fmt.Errorf("%w: level=%d: %v", ErrFinishProgressionUnproven, result.NewLevel, err)
		}
		if result.NewExperience < threshold {
			break
		}
		if _, ok := tables.SkillPointsAtLevel(result.NewLevel + 1); !ok {
			return progression.ExperienceSkillPointPlan{}, fmt.Errorf("%w: missing SP row level=%d", ErrFinishProgressionUnproven, result.NewLevel+1)
		}
		result.NewLevel++
	}
	result.LevelsGained = result.NewLevel - result.PreviousLevel
	result, err := tables.LimitCharacterExperienceAtCap(result, maxLevel)
	if err != nil {
		return progression.ExperienceSkillPointPlan{}, fmt.Errorf("%w: experience cap: %v", ErrFinishProgressionUnproven, err)
	}
	points, err := tables.AdvanceSkillPoints(skill.Points, result.NewLevel)
	if err != nil {
		return progression.ExperienceSkillPointPlan{}, err
	}
	return progression.ExperienceSkillPointPlan{Experience: result, SkillPoints: points}, nil
}

func normalizeFinishMaximumCharacterLevel(value int) (int, error) {
	if value == 0 {
		return finishDefaultMaximumLevel, nil
	}
	if value < 0 || value > math.MaxUint8 {
		return 0, fmt.Errorf("%w: maximum=%d", ErrFinishMaximumLevelInvalid, value)
	}
	return value, nil
}

func settleFinishMaximumLevelHonor(
	ctx context.Context,
	input FinishCommitInput,
	character *dnfrepo.CharacterRecord,
	maximumLevel int,
	plannedNewLevel int,
	gainedExperience uint32,
) (uint32, *uint32, *uint64, error) {
	if character == nil || gainedExperience == 0 || plannedNewLevel < maximumLevel {
		return 0, nil, nil, nil
	}
	var maximumLevelEntryExperience uint32
	var err error
	if maximumLevel > 1 {
		maximumLevelEntryExperience, err = input.Progression.ThresholdToNext(maximumLevel - 1)
		if err != nil {
			return 0, nil, nil, fmt.Errorf("%w: maximum_level_entry=%d: %v", ErrFinishProgressionUnproven, maximumLevel, err)
		}
	}
	previousExperience, exists := character.Stats["exp"]
	if !exists || previousExperience < 0 || previousExperience > math.MaxUint32 {
		return 0, nil, nil, fmt.Errorf("%w: exp=%d present=%t", ErrFinishProgressionUnproven, previousExperience, exists)
	}
	honorGain, err := dnfhonor.CalculateHonorExperienceGain(
		character.Level,
		uint32(previousExperience),
		gainedExperience,
		dnfhonor.CharacterExperienceCap{
			MaxLevel:                maximumLevel,
			MaxLevelEntryExperience: maximumLevelEntryExperience,
		},
	)
	if err != nil {
		return 0, nil, nil, err
	}
	if honorGain == 0 {
		return 0, nil, nil, nil
	}
	if input.LoadHonorTables == nil {
		return 0, nil, nil, ErrFinishHonorTablesUnavailable
	}
	honorTables, err := input.LoadHonorTables(ctx)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%w: %w", ErrFinishHonorTablesUnavailable, err)
	}
	if honorTables == nil {
		return 0, nil, nil, ErrFinishHonorTablesUnavailable
	}
	current, err := dnfhonor.ExpertProgressFromStats(character.Stats)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%w: %w", ErrFinishProgressionUnproven, err)
	}
	next, err := honorTables.AdvanceExpert(current, uint64(honorGain))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("%w: %w", ErrFinishProgressionUnproven, err)
	}
	expertStats, err := dnfhonor.ExpertStats(next)
	if err != nil {
		return 0, nil, nil, err
	}
	for key, value := range expertStats {
		character.Stats[key] = value
	}
	postLevel := next.Level
	postProgress := next.CurrentLevelExperience
	return honorGain, &postLevel, &postProgress, nil
}

func finishExperienceWithBonus(base uint32, percent int64) (uint32, uint32) {
	if base == 0 || percent <= 0 {
		return base, 0
	}
	limit := uint64(math.MaxUint32 - base)
	if uint64(percent) > math.MaxUint64/uint64(base) {
		return math.MaxUint32, uint32(limit)
	}
	bonus := uint64(base) * uint64(percent) / 100
	if bonus > limit {
		bonus = limit
	}
	return base + uint32(bonus), uint32(bonus)
}

func allocateFinishRewardItems(
	record *dnfrepo.InventoryRecord,
	rules []RewardItemRule,
	allocator FinishItemAllocator,
	base FinishItemGrantRequest,
) ([]FinishCommittedItem, error) {
	coalesced := make([]RewardItemRule, 0, len(rules))
	positions := make(map[int64]int, len(rules))
	for _, rule := range rules {
		if rule.ItemID <= 0 || rule.Count <= 0 || rule.Count > math.MaxUint32 {
			return nil, ErrQuestRewardMalformed
		}
		if index, exists := positions[rule.ItemID]; exists {
			if coalesced[index].Count > math.MaxUint32-rule.Count {
				return nil, ErrQuestRewardMalformed
			}
			coalesced[index].Count += rule.Count
			continue
		}
		positions[rule.ItemID] = len(coalesced)
		coalesced = append(coalesced, RewardItemRule{ItemID: rule.ItemID, Count: rule.Count})
	}
	if len(coalesced) != 0 && allocator == nil {
		return nil, ErrFinishItemAllocatorRequired
	}
	items := make([]FinishCommittedItem, 0, len(coalesced))
	occupied := make(map[string]struct{})
	for _, rule := range coalesced {
		request := base
		request.ItemID = rule.ItemID
		request.Count = rule.Count
		granted, err := allocator(record, request)
		if err != nil {
			return nil, err
		}
		// 当前普通交任务奖励行数为u8；提交前拒绝超限，避免资产已提交却组不了ACK。
		if len(granted) == 0 || len(granted) > math.MaxUint8-len(items) {
			return nil, fmt.Errorf("%w: invalid allocator receipt count item=%d", ErrQuestRewardMalformed, rule.ItemID)
		}
		remaining := rule.Count
		for _, item := range granted {
			_, duplicate := occupied[item.SlotKey]
			if item.ItemID != rule.ItemID || item.Delta <= 0 || item.Delta > remaining || item.SlotKey == "" || duplicate || item.PostCount < item.Delta || item.CountOrSeed == 0 || len(item.RawEntry) == 0 {
				return nil, fmt.Errorf("%w: invalid allocator receipt item=%d", ErrQuestRewardMalformed, rule.ItemID)
			}
			occupied[item.SlotKey] = struct{}{}
			remaining -= item.Delta
		}
		if remaining != 0 {
			return nil, fmt.Errorf("%w: allocator receipt quantity mismatch item=%d", ErrQuestRewardMalformed, rule.ItemID)
		}
		items = append(items, granted...)
	}
	return items, nil
}

func finishRequiredItemRules(catalog *Catalog, definition Definition, character CharacterEligibility) []RewardItemRule {
	_ = character
	coalesced := make(map[int64]int64, 4)
	add := func(itemID, count int64) {
		if itemID <= 0 || count <= 0 {
			return
		}
		current := coalesced[itemID]
		if count > math.MaxUint32 || current > math.MaxUint32-count {
			coalesced[itemID] = math.MaxUint32 + 1
			return
		}
		coalesced[itemID] = current + count
	}
	for _, rule := range finishDefinitionSeekingRules(definition) {
		add(rule.ItemID, rule.Count)
	}
	carryForward := finishCarryForwardEventItemIDs(catalog, definition)
	for _, rule := range itemPairRulesFromInts(definition.DependGiveItemData) {
		if !carryForward[rule.ItemID] {
			add(rule.ItemID, rule.Count)
		}
	}
	if len(coalesced) == 0 {
		return nil
	}
	itemIDs := make([]int64, 0, len(coalesced))
	for itemID := range coalesced {
		itemIDs = append(itemIDs, itemID)
	}
	sort.Slice(itemIDs, func(left, right int) bool { return itemIDs[left] < itemIDs[right] })
	out := make([]RewardItemRule, 0, len(itemIDs))
	for _, itemID := range itemIDs {
		out = append(out, RewardItemRule{ItemID: itemID, Count: coalesced[itemID]})
	}
	return out
}

func finishDefinitionSeekingRules(definition Definition) []RewardItemRule {
	switch normalizeQuestTag(definition.Type) {
	case "seek n meet npc":
		// The final NPC identifier is unpaired when present. itemPairRulesFromInts
		// reads every item/count pair and naturally ignores that trailing scalar.
		return itemPairRulesFromInts(definition.IntData)
	case "seeking":
		return itemPairRulesFromInts(definition.IntData)
	default:
		return nil
	}
}

func itemPairRulesFromInts(values []int64) []RewardItemRule {
	if len(values) < 2 {
		return nil
	}
	rules := make([]RewardItemRule, 0, len(values)/2)
	for index := 0; index+1 < len(values); index += 2 {
		itemID, count := values[index], values[index+1]
		if itemID <= 0 || count <= 0 {
			continue
		}
		rules = append(rules, RewardItemRule{ItemID: itemID, Count: count})
	}
	return rules
}

func finishCarryForwardEventItemIDs(catalog *Catalog, definition Definition) map[int64]bool {
	carryForward := make(map[int64]bool)
	if catalog == nil || !definition.HasDependGiveItem {
		return carryForward
	}
	eventRules := itemPairRulesFromInts(definition.DependGiveItemData)
	if len(eventRules) == 0 {
		return carryForward
	}
	for _, successor := range catalog.Successors(definition.ID) {
		nextNeeds := make(map[int64]bool)
		for _, rule := range finishDefinitionSeekingRules(successor) {
			nextNeeds[rule.ItemID] = true
		}
		if len(nextNeeds) == 0 {
			continue
		}
		nextGives := make(map[int64]bool)
		for _, rule := range itemPairRulesFromInts(successor.DependGiveItemData) {
			nextGives[rule.ItemID] = true
		}
		for _, rule := range eventRules {
			if nextNeeds[rule.ItemID] && !nextGives[rule.ItemID] {
				carryForward[rule.ItemID] = true
			}
		}
	}
	return carryForward
}

func consumeFinishRequiredItems(
	record *dnfrepo.InventoryRecord,
	account *dnfrepo.AccountInventoryRecord,
	rules []RewardItemRule,
) ([]FinishConsumedItem, error) {
	return consumeFinishRequiredItemsAt(record, account, rules, time.Time{})
}

func consumeFinishRequiredItemsAt(
	record *dnfrepo.InventoryRecord,
	account *dnfrepo.AccountInventoryRecord,
	rules []RewardItemRule,
	now time.Time,
) ([]FinishConsumedItem, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	if record == nil || account == nil {
		return nil, ErrFinishSettlementUnavailable
	}
	required := make(map[int64]int64, len(rules))
	for _, rule := range rules {
		if rule.ItemID <= 0 || rule.Count <= 0 || rule.Count > math.MaxUint32 {
			return nil, ErrQuestRewardMalformed
		}
		if required[rule.ItemID] > math.MaxUint32-rule.Count {
			return nil, ErrQuestRewardMalformed
		}
		required[rule.ItemID] += rule.Count
	}
	if len(required) == 0 {
		return nil, nil
	}
	type candidate struct {
		key           string
		slot          uint16
		accountShared bool
		stack         dnfrepo.ItemStack
	}
	candidatesByItem := make(map[int64][]candidate, len(required))
	for key, stack := range record.Slots {
		slot, ok := parseFinishMainInventorySlotKey(key)
		if !ok || finishSlotIsAccountShared(slot) || stack.ItemID <= 0 {
			continue
		}
		if _, needed := required[stack.ItemID]; !needed {
			continue
		}
		candidatesByItem[stack.ItemID] = append(candidatesByItem[stack.ItemID], candidate{
			key: key, slot: slot, stack: stack,
		})
	}
	for key, stack := range account.Slots {
		slot, ok := parseFinishMainInventorySlotKey(key)
		if !ok || !finishSlotIsAccountShared(slot) || stack.ItemID <= 0 {
			continue
		}
		if _, needed := required[stack.ItemID]; !needed {
			continue
		}
		candidatesByItem[stack.ItemID] = append(candidatesByItem[stack.ItemID], candidate{
			key: key, slot: slot, accountShared: true, stack: stack,
		})
	}
	for itemID, candidates := range candidatesByItem {
		sort.Slice(candidates, func(left, right int) bool {
			return candidates[left].slot < candidates[right].slot
		})
		candidatesByItem[itemID] = candidates
	}
	for itemID, count := range required {
		held := int64(0)
		for _, candidate := range candidatesByItem[itemID] {
			held += finishRequiredItemAvailableCountAt(candidate.stack, candidate.accountShared, now)
			if held >= count {
				break
			}
		}
		if held < count {
			return nil, fmt.Errorf("%w: item=%d required=%d held=%d", ErrFinishRequiredItemsMissing, itemID, count, held)
		}
	}
	itemIDs := make([]int64, 0, len(required))
	for itemID := range required {
		itemIDs = append(itemIDs, itemID)
	}
	sort.Slice(itemIDs, func(left, right int) bool { return itemIDs[left] < itemIDs[right] })

	consumed := make([]FinishConsumedItem, 0, len(required))
	for _, itemID := range itemIDs {
		remaining := required[itemID]
		for _, candidate := range candidatesByItem[itemID] {
			if remaining <= 0 {
				break
			}
			slots := record.Slots
			if candidate.accountShared {
				slots = account.Slots
			}
			stack, exists := slots[candidate.key]
			if !exists || stack.ItemID != itemID {
				return nil, ErrFinishRequiredItemsMissing
			}
			available := finishRequiredItemAvailableCountAt(stack, candidate.accountShared, now)
			if available <= 0 {
				continue
			}
			take := available
			if take > remaining {
				take = remaining
			}
			post := available - take
			entry := FinishConsumedItem{
				SlotKey:   candidate.key,
				SlotIndex: candidate.slot,
				ItemID:    itemID,
				Delta:     take,
				PostCount: post,
			}
			if post <= 0 {
				delete(slots, candidate.key)
			} else {
				stack.Count = post
				stack = finishStackWithUpdatedCount(stack, candidate.slot, itemID, post)
				slots[candidate.key] = stack
				entry.RawEntry = append([]byte(nil), stack.RawEntry...)
			}
			consumed = append(consumed, entry)
			remaining -= take
		}
		if remaining != 0 {
			return nil, ErrFinishRequiredItemsMissing
		}
	}
	return consumed, nil
}

func finishSlotIsAccountShared(slot uint16) bool {
	return slot <= math.MaxInt16 && dnfrepo.IsAccountSharedInventorySlot(dnfrepo.MainInventoryListType, int16(slot))
}

func finishConsumedAccountSharedItems(items []FinishConsumedItem) bool {
	for _, item := range items {
		if finishSlotIsAccountShared(item.SlotIndex) {
			return true
		}
	}
	return false
}

func parseFinishMainInventorySlotKey(key string) (uint16, bool) {
	listRaw, slotRaw, ok := strings.Cut(key, ":")
	if !ok || strings.TrimSpace(listRaw) != "0" {
		return 0, false
	}
	slot, err := strconv.ParseUint(strings.TrimSpace(slotRaw), 10, 16)
	if err != nil || slot > math.MaxInt16 {
		return 0, false
	}
	return uint16(slot), true
}

func finishStackAvailableCount(stack dnfrepo.ItemStack) int64 {
	if stack.Count > 0 {
		return stack.Count
	}
	return 1
}

func finishStackExpiredAt(stack dnfrepo.ItemStack, now time.Time) bool {
	return !now.IsZero() && !stack.ExpireAt.IsZero() && !now.Before(stack.ExpireAt.UTC())
}

func finishRequiredItemAvailableCount(stack dnfrepo.ItemStack, accountShared bool) int64 {
	return finishRequiredItemAvailableCountAt(stack, accountShared, time.Time{})
}

func finishRequiredItemAvailableCountAt(stack dnfrepo.ItemStack, accountShared bool, now time.Time) int64 {
	if finishStackExpiredAt(stack, now) {
		return 0
	}
	if accountShared && stack.Count <= 0 {
		return 0
	}
	return finishStackAvailableCount(stack)
}

func finishStackWithUpdatedCount(stack dnfrepo.ItemStack, slot uint16, itemID, count int64) dnfrepo.ItemStack {
	if stack.Extra != nil {
		for _, key := range []string{"amount_or_count", "amount", "count", "stack", "quantity"} {
			if _, exists := stack.Extra[key]; exists {
				stack.Extra[key] = strconv.FormatInt(count, 10)
			}
		}
	}
	if len(stack.RawEntry) == currentQuestFinishRawEntrySize && itemID > 0 && itemID <= math.MaxUint32 && count > 0 && count <= math.MaxUint32 {
		raw := append([]byte(nil), stack.RawEntry...)
		binary.LittleEndian.PutUint16(raw[0:2], slot)
		binary.LittleEndian.PutUint32(raw[2:6], uint32(itemID))
		binary.LittleEndian.PutUint32(raw[6:10], uint32(count))
		stack.RawEntry = raw
	}
	return stack
}

const currentQuestFinishRawEntrySize = 0x77

func finishResultFromReceipt(
	input FinishCommitInput,
	state dnfrepo.QuestState,
	character dnfrepo.CharacterRecord,
	skill dnfrepo.SkillRecord,
	inventory dnfrepo.InventoryRecord,
	accountInventory dnfrepo.AccountInventoryRecord,
	quests dnfrepo.QuestRecord,
) (FinishCommitResult, error) {
	raw := strings.TrimSpace(state.Extra[finishSettlementReceiptKey])
	if raw == "" {
		return FinishCommitResult{}, ErrFinishQuestSettlementCorrupt
	}
	var receipt finishSettlementReceipt
	if err := json.Unmarshal([]byte(raw), &receipt); err != nil {
		return FinishCommitResult{}, fmt.Errorf("%w: %v", ErrFinishQuestSettlementCorrupt, err)
	}
	if receipt.Version != finishSettlementReceiptLevel || receipt.CharacterID != input.CharacterID || receipt.QuestID != input.QuestID ||
		receipt.CompletionKey == "" || receipt.CompletionKey != strings.TrimSpace(state.Extra["completion_key"]) || receipt.Source == "" {
		return FinishCommitResult{}, ErrFinishQuestSettlementCorrupt
	}
	if input.ExpectedCompletionKey != "" && input.ExpectedCompletionKey != receipt.CompletionKey {
		return FinishCommitResult{}, ErrFinishQuestCompletionConflict
	}
	exp, ok := character.Stats["exp"]
	if !ok || character.Level != receipt.NewLevel || exp != int64(receipt.NewExperience) || skill.Points != receipt.PostSkillPoints {
		return FinishCommitResult{}, ErrFinishQuestSettlementStale
	}
	if receipt.HasProfession && character.Stats["grow_type"] != int64(receipt.Profession.NewGrowType) {
		return FinishCommitResult{}, ErrFinishQuestSettlementStale
	}
	if !validFinishProfessionGrants(receipt.ProfessionGrants, receipt.HasProfession) {
		return FinishCommitResult{}, ErrFinishQuestSettlementCorrupt
	}
	if receipt.HasExpertJob && character.Stats["expert_job_type"] != int64(receipt.ExpertJobType) {
		return FinishCommitResult{}, ErrFinishQuestSettlementStale
	}
	if receipt.HasSlotExpansion {
		expectedBit, validIndex := ExEquipSlotBitForPVFIndex(receipt.SlotExpansionIndex)
		if !validIndex ||
			receipt.SlotExpansionBit != expectedBit ||
			character.Stats["ex_equip_slot_stat"]&int64(receipt.SlotExpansionBit) == 0 {
			return FinishCommitResult{}, ErrFinishQuestSettlementStale
		}
	}
	if err := validateFinishReceiptHonorExpert(receipt, character.Stats); err != nil {
		return FinishCommitResult{}, err
	}
	finalItems := make(map[string]FinishCommittedItem, len(receipt.Items))
	for _, item := range receipt.Items {
		if item.SlotKey == "" || item.ItemID <= 0 || item.Delta <= 0 || item.PostCount < item.Delta ||
			item.CountOrSeed == 0 || len(item.RawEntry) == 0 {
			return FinishCommitResult{}, ErrFinishQuestSettlementCorrupt
		}
		finalItems[item.SlotKey] = item
	}
	for _, item := range finalItems {
		stack, exists := inventory.Slots[item.SlotKey]
		if !exists || stack.ItemID != item.ItemID || stack.Count != item.PostCount || !bytes.Equal(stack.RawEntry, item.RawEntry) {
			return FinishCommitResult{}, ErrFinishQuestSettlementStale
		}
	}
	finalConsumed := make(map[string]FinishConsumedItem, len(receipt.ConsumedItems))
	for _, item := range receipt.ConsumedItems {
		if item.SlotKey == "" || item.SlotIndex > math.MaxInt16 || item.ItemID <= 0 || item.Delta <= 0 || item.Delta > math.MaxUint32 || item.PostCount < 0 {
			return FinishCommitResult{}, ErrFinishQuestSettlementCorrupt
		}
		finalConsumed[item.SlotKey] = item
	}
	for _, item := range finalConsumed {
		if _, replacedByReward := finalItems[item.SlotKey]; replacedByReward {
			continue
		}
		slots := inventory.Slots
		if finishSlotIsAccountShared(item.SlotIndex) {
			slots = accountInventory.Slots
		}
		stack, exists := slots[item.SlotKey]
		if item.PostCount == 0 {
			if exists && stack.ItemID == item.ItemID && stack.Count > 0 {
				return FinishCommitResult{}, ErrFinishQuestSettlementStale
			}
			continue
		}
		if !exists || stack.ItemID != item.ItemID || stack.Count != item.PostCount || !bytes.Equal(stack.RawEntry, item.RawEntry) {
			return FinishCommitResult{}, ErrFinishQuestSettlementStale
		}
	}
	finalCurrency := make(map[string]FinishCommittedCurrency, len(receipt.Currency))
	for _, currency := range receipt.Currency {
		if currency.PostValue < 0 {
			return FinishCommitResult{}, ErrFinishQuestSettlementCorrupt
		}
		name := strings.ToLower(strings.TrimSpace(currency.Name))
		if name != "gold" {
			return FinishCommitResult{}, ErrFinishQuestSettlementCorrupt
		}
		finalCurrency[name] = currency
	}
	if currency, exists := finalCurrency["gold"]; exists && character.Stats["gold"] != currency.PostValue {
		return FinishCommitResult{}, ErrFinishQuestSettlementStale
	}
	for _, child := range receipt.TerminalChildren {
		if child.QuestID <= 0 || child.CompletionKey != terminalChildCompletionKey(receipt.CompletionKey, child.QuestID) ||
			child.Source == "" {
			return FinishCommitResult{}, ErrFinishQuestSettlementCorrupt
		}
	}
	return finishResultFromCommitted(receipt, true, character, skill, inventory, accountInventory, quests), nil
}

func validateFinishReceiptHonorExpert(receipt finishSettlementReceipt, stats map[string]int64) error {
	if receipt.PostHonorLevel == nil && receipt.PostHonorProgress == nil {
		if receipt.HonorExpertGain != 0 {
			return ErrFinishQuestSettlementCorrupt
		}
		// Receipts written before HonorExpert settlement have neither field.
		return nil
	}
	if receipt.PostHonorLevel == nil || receipt.PostHonorProgress == nil {
		return ErrFinishQuestSettlementCorrupt
	}
	current, err := dnfhonor.ExpertProgressFromStats(stats)
	if err != nil {
		return ErrFinishQuestSettlementStale
	}
	if current.Level != *receipt.PostHonorLevel ||
		current.CurrentLevelExperience != *receipt.PostHonorProgress {
		return ErrFinishQuestSettlementStale
	}
	return nil
}

func applyFinishRewardCurrency(
	character *dnfrepo.CharacterRecord,
	tables *progression.Tables,
	reward FinishRewardPlan,
) ([]FinishCommittedCurrency, error) {
	if character == nil || !reward.HasGoldReward {
		return nil, nil
	}
	goldDelta, err := tables.QuestGold(character.Level, reward.QuestLevel, reward.GoldMultiple, reward.IgnoreLevel4Exp)
	if err != nil {
		return nil, err
	}
	if goldDelta == 0 {
		return nil, nil
	}
	if character.Stats == nil {
		character.Stats = make(map[string]int64, 1)
	}
	before := character.Stats["gold"]
	delta := int64(goldDelta)
	if before < 0 || before > (1<<63-1)-delta {
		return nil, ErrQuestRewardMalformed
	}
	after := before + delta
	character.Stats["gold"] = after
	return []FinishCommittedCurrency{{
		Name:      "gold",
		Delta:     delta,
		PostValue: after,
	}}, nil
}

func finishResultFromCommitted(
	receipt finishSettlementReceipt,
	replayed bool,
	character dnfrepo.CharacterRecord,
	skill dnfrepo.SkillRecord,
	inventory dnfrepo.InventoryRecord,
	accountInventory dnfrepo.AccountInventoryRecord,
	quests dnfrepo.QuestRecord,
) FinishCommitResult {
	return FinishCommitResult{
		ResumedStoryQuestIDs: append([]int64(nil), receipt.ResumedStoryQuestIDs...),
		CharacterID:          receipt.CharacterID, CompletionKey: receipt.CompletionKey, Source: receipt.Source,
		QuestID: receipt.QuestID, Replayed: replayed,
		BaseExperienceDelta: receipt.BaseExperienceDelta, ExperienceBonusDelta: receipt.ExperienceBonusDelta,
		ExperienceDelta: receipt.ExperienceDelta, HonorExpertGain: receipt.HonorExpertGain,
		PreviousLevel: receipt.PreviousLevel, NewLevel: receipt.NewLevel,
		PreviousExperience: receipt.PreviousExperience, NewExperience: receipt.NewExperience,
		SPDelta: receipt.SPDelta, TPDelta: receipt.TPDelta,
		Items: cloneFinishItems(receipt.Items), ConsumedItems: cloneFinishConsumedItems(receipt.ConsumedItems),
		Currency:         append([]FinishCommittedCurrency(nil), receipt.Currency...),
		TerminalChildren: cloneFinishTerminalChildren(receipt.TerminalChildren),
		Profession:       receipt.Profession, ProfessionGrants: cloneProfessionGrants(receipt.ProfessionGrants),
		HasProfession: receipt.HasProfession,
		ExpertJobType: receipt.ExpertJobType, HasExpertJob: receipt.HasExpertJob,
		HasSlotExpansion: receipt.HasSlotExpansion, SlotExpansionIndex: receipt.SlotExpansionIndex,
		SlotExpansionBit:    receipt.SlotExpansionBit,
		HasHellChallenge:    receipt.HasHellChallenge,
		HellChallengeValue:  receipt.HellChallengeValue,
		PostCommitCharacter: dnfrepo.CloneCharacter(character), PostCommitSkill: dnfrepo.CloneSkill(skill),
		PostCommitInventory:        dnfrepo.CloneInventory(inventory),
		PostCommitAccountInventory: dnfrepo.CloneAccountInventory(accountInventory),
		PostCommitQuest:            dnfrepo.CloneQuest(quests),
	}
}

func finishProfessionGrants(before dnfrepo.SkillRecord, after dnfrepo.SkillRecord, enabled bool) ([]profession.Grant, error) {
	if !enabled {
		return nil, nil
	}
	grants := make([]profession.Grant, 0)
	for rawSkillID, state := range after.Skills {
		previous := before.Skills[rawSkillID]
		if !state.Enabled || (previous.Enabled && previous.Level >= state.Level) {
			continue
		}
		if rawSkillID <= 0 || rawSkillID > math.MaxUint16 || state.Level <= 0 || state.Level > math.MaxUint8 {
			return nil, fmt.Errorf("%w: profession skill=%d level=%d", ErrQuestRewardMalformed, rawSkillID, state.Level)
		}
		grants = append(grants, profession.Grant{SkillID: uint16(rawSkillID), Level: state.Level})
	}
	sort.Slice(grants, func(i, j int) bool {
		return grants[i].SkillID < grants[j].SkillID
	})
	return grants, nil
}

func validFinishProfessionGrants(grants []profession.Grant, hasProfession bool) bool {
	if !hasProfession {
		return len(grants) == 0
	}
	var previous uint16
	for index, grant := range grants {
		if grant.SkillID == 0 || grant.Level <= 0 || grant.Level > math.MaxUint8 ||
			(index != 0 && grant.SkillID <= previous) {
			return false
		}
		previous = grant.SkillID
	}
	return len(grants) <= math.MaxUint8
}

func cloneProfessionGrants(grants []profession.Grant) []profession.Grant {
	if len(grants) == 0 {
		return nil
	}
	return append([]profession.Grant(nil), grants...)
}

func cloneFinishItems(items []FinishCommittedItem) []FinishCommittedItem {
	if len(items) == 0 {
		return nil
	}
	out := append([]FinishCommittedItem(nil), items...)
	for index := range out {
		out[index].RawEntry = append([]byte(nil), out[index].RawEntry...)
	}
	return out
}

func cloneFinishConsumedItems(items []FinishConsumedItem) []FinishConsumedItem {
	if len(items) == 0 {
		return nil
	}
	out := append([]FinishConsumedItem(nil), items...)
	for index := range out {
		out[index].RawEntry = append([]byte(nil), out[index].RawEntry...)
	}
	return out
}

func cloneFinishTerminalChildren(children []FinishTerminalChildSettlement) []FinishTerminalChildSettlement {
	if len(children) == 0 {
		return nil
	}
	out := make([]FinishTerminalChildSettlement, len(children))
	for index, child := range children {
		out[index] = child
		out[index].Items = cloneFinishItems(child.Items)
		out[index].ConsumedItems = cloneFinishConsumedItems(child.ConsumedItems)
		out[index].Currency = append([]FinishCommittedCurrency(nil), child.Currency...)
	}
	return out
}

func cloneFinishCommitResult(result FinishCommitResult) FinishCommitResult {
	result.ResumedStoryQuestIDs = append([]int64(nil), result.ResumedStoryQuestIDs...)
	result.Items = cloneFinishItems(result.Items)
	result.ConsumedItems = cloneFinishConsumedItems(result.ConsumedItems)
	result.Currency = append([]FinishCommittedCurrency(nil), result.Currency...)
	result.TerminalChildren = cloneFinishTerminalChildren(result.TerminalChildren)
	result.PostCommitCharacter = dnfrepo.CloneCharacter(result.PostCommitCharacter)
	result.PostCommitSkill = dnfrepo.CloneSkill(result.PostCommitSkill)
	result.PostCommitInventory = dnfrepo.CloneInventory(result.PostCommitInventory)
	result.PostCommitAccountInventory = dnfrepo.CloneAccountInventory(result.PostCommitAccountInventory)
	result.PostCommitQuest = dnfrepo.CloneQuest(result.PostCommitQuest)
	result.PostCommitStoryBooks = append(StoryBooks(nil), result.PostCommitStoryBooks...)
	return result
}
