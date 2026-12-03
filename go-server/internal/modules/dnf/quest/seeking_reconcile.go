package quest

import (
	"math"
	"strconv"
	"strings"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// StaleSeekingTriggerRepair records one active [seeking] quest whose persisted
// progress claimed completion (trigger 0) while the character's live non-expired
// main inventory, account shared inventory, or character gold no longer satisfied
// the required PVF seeking conditions (for example, a [daily delete item] such as
// Anton's 10157840 expired at 06:00, or gold for slot-expansion quests 649/650/2636
// was spent after reaching trigger 0).
type StaleSeekingTriggerRepair struct {
	QuestID         int64
	Field           dnfrepo.QuestField
	PreviousTrigger int64
	CurrentTrigger  int64
	PVFPath         string
	Reason          string
}

type StaleSeekingTriggerRepairPlan struct {
	Record        dnfrepo.QuestRecord
	Repairs       []StaleSeekingTriggerRepair
	ChangedFields []dnfrepo.QuestField
}

func seekingOnlyRequiredItemRules(definition Definition) []RewardItemRule {
	if normalizeQuestTag(definition.Type) != "seeking" {
		return nil
	}
	return itemPairRulesFromInts(definition.IntData)
}

func seekingOnlyRequiredGold(definition Definition) (int64, bool) {
	if normalizeQuestTag(definition.Type) != "seeking" || len(definition.IntData) < 2 {
		return 0, false
	}
	var cost int64
	for index := 0; index+1 < len(definition.IntData); index += 2 {
		if definition.IntData[index] != 0 {
			continue
		}
		amount := definition.IntData[index+1]
		if amount <= 0 || amount > math.MaxInt32-cost {
			continue
		}
		cost += amount
	}
	return cost, cost > 0
}

func hasRequiredSeekingItemsAt(
	inventory dnfrepo.InventoryRecord,
	accountInventory dnfrepo.AccountInventoryRecord,
	rules []RewardItemRule,
	now time.Time,
) bool {
	if len(rules) == 0 {
		return true
	}
	required := make(map[int64]int64, len(rules))
	for _, rule := range rules {
		if rule.ItemID <= 0 || rule.Count <= 0 || rule.Count > math.MaxUint32 {
			continue
		}
		if required[rule.ItemID] > math.MaxUint32-rule.Count {
			return false
		}
		required[rule.ItemID] += rule.Count
	}
	if len(required) == 0 {
		return true
	}
	held := make(map[int64]int64, len(required))
	for key, stack := range inventory.Slots {
		slot, ok := parseFinishMainInventorySlotKey(key)
		if !ok || finishSlotIsAccountShared(slot) || stack.ItemID <= 0 {
			continue
		}
		if _, needed := required[stack.ItemID]; !needed {
			continue
		}
		held[stack.ItemID] += finishRequiredItemAvailableCountAt(stack, false, now)
	}
	for key, stack := range accountInventory.Slots {
		slot, ok := parseFinishMainInventorySlotKey(key)
		if !ok || !finishSlotIsAccountShared(slot) || stack.ItemID <= 0 {
			continue
		}
		if _, needed := required[stack.ItemID]; !needed {
			continue
		}
		held[stack.ItemID] += finishRequiredItemAvailableCountAt(stack, true, now)
	}
	for itemID, count := range required {
		if held[itemID] < count {
			return false
		}
	}
	return true
}

func evaluateSeekingRequirementsAt(
	definition Definition,
	character *dnfrepo.CharacterRecord,
	inventory dnfrepo.InventoryRecord,
	accountInventory dnfrepo.AccountInventoryRecord,
	now time.Time,
) (hasRequirement bool, satisfied bool, reason string) {
	rules := seekingOnlyRequiredItemRules(definition)
	goldCost, hasGold := seekingOnlyRequiredGold(definition)
	if len(rules) == 0 && !hasGold {
		return false, true, ""
	}
	itemsOK := hasRequiredSeekingItemsAt(inventory, accountInventory, rules, now)
	goldOK := true
	if hasGold && character != nil {
		goldOK = character.Stats["gold"] >= goldCost
	}
	switch {
	case !itemsOK && !goldOK:
		return true, false, "missing_required_seeking_items_and_gold"
	case !itemsOK:
		return true, false, "missing_required_seeking_items"
	case !goldOK:
		return true, false, "missing_required_seeking_gold"
	default:
		return true, true, ""
	}
}

// IsSeekingItemQuest reports whether questID is a [seeking] quest with at least
// one positive PVF item requirement (excluding gold-only seeking rules).
func (c *Catalog) IsSeekingItemQuest(questID int64) bool {
	if c == nil || questID <= 0 {
		return false
	}
	definition, ok := c.byID[questID]
	if !ok {
		return false
	}
	return len(seekingOnlyRequiredItemRules(definition)) > 0
}

// IsSeekingRequirementQuest reports whether questID is a [seeking] quest with
// at least one positive PVF item or gold requirement.
func (c *Catalog) IsSeekingRequirementQuest(questID int64) bool {
	if c == nil || questID <= 0 {
		return false
	}
	definition, ok := c.byID[questID]
	if !ok {
		return false
	}
	if len(seekingOnlyRequiredItemRules(definition)) > 0 {
		return true
	}
	_, hasGold := seekingOnlyRequiredGold(definition)
	return hasGold
}

// HasRequiredSeekingItems reports whether questID is a [seeking] quest with
// positive item requirements and whether the character's non-expired main
// inventory and account shared inventory currently satisfy those requirements.
func (c *Catalog) HasRequiredSeekingItems(
	questID int64,
	inventory dnfrepo.InventoryRecord,
	accountInventory dnfrepo.AccountInventoryRecord,
	now time.Time,
) (seeking bool, satisfied bool) {
	if c == nil || questID <= 0 {
		return false, true
	}
	definition, ok := c.byID[questID]
	if !ok {
		return false, true
	}
	rules := seekingOnlyRequiredItemRules(definition)
	if len(rules) == 0 {
		return false, true
	}
	return true, hasRequiredSeekingItemsAt(inventory, accountInventory, rules, now.UTC())
}

// HasRequiredSeekingState reports whether questID is a [seeking] quest with
// positive item or gold requirements and whether the character's live gold and
// non-expired main + account shared inventories currently satisfy them.
// Passing a nil character checks item requirements only.
func (c *Catalog) HasRequiredSeekingState(
	questID int64,
	character *dnfrepo.CharacterRecord,
	inventory dnfrepo.InventoryRecord,
	accountInventory dnfrepo.AccountInventoryRecord,
	now time.Time,
) (seeking bool, satisfied bool) {
	if c == nil || questID <= 0 {
		return false, true
	}
	definition, ok := c.byID[questID]
	if !ok {
		return false, true
	}
	hasReq, okState, _ := evaluateSeekingRequirementsAt(definition, character, inventory, accountInventory, now.UTC())
	return hasReq, okState
}

// PlanStaleSeekingActiveTriggerRepair reconciles active [seeking] quests whose
// persisted trigger is already zero (client displays "已完成") even though the
// character's non-expired main inventory and account shared inventory do not
// hold the required PVF seeking items.
func (c *Catalog) PlanStaleSeekingActiveTriggerRepair(
	record dnfrepo.QuestRecord,
	inventory dnfrepo.InventoryRecord,
	accountInventory dnfrepo.AccountInventoryRecord,
	now time.Time,
) (StaleSeekingTriggerRepairPlan, error) {
	return c.PlanStaleSeekingActiveTriggerRepairWithCharacter(record, nil, inventory, accountInventory, now)
}

// PlanStaleSeekingActiveTriggerRepairWithCharacter reconciles active [seeking]
// quests whose persisted trigger is already zero even though the character's
// live non-expired items or (when character != nil) gold no longer satisfy the
// PVF seeking requirements.
//
// Only active rows without an existing reward_state or completion_key are
// touched, so in-flight receipts and completed rows remain untouched.
func (c *Catalog) PlanStaleSeekingActiveTriggerRepairWithCharacter(
	record dnfrepo.QuestRecord,
	character *dnfrepo.CharacterRecord,
	inventory dnfrepo.InventoryRecord,
	accountInventory dnfrepo.AccountInventoryRecord,
	now time.Time,
) (StaleSeekingTriggerRepairPlan, error) {
	if c == nil {
		return StaleSeekingTriggerRepairPlan{}, ErrCatalogEmpty
	}
	plan := StaleSeekingTriggerRepairPlan{Record: dnfrepo.CloneQuest(record)}
	changed := make(map[dnfrepo.QuestField]bool, 2)
	repairedAt := now.UTC()

	reconcile := func(states map[int64]dnfrepo.QuestState, field dnfrepo.QuestField) {
		for questID, state := range states {
			if questID <= 0 || !isActiveQuestStatus(state.Status) || state.ProgressValue != 0 {
				continue
			}
			if field == dnfrepo.QuestFieldProgress {
				if _, shadowed := plan.Record.States[questID]; shadowed {
					continue
				}
			}
			if strings.TrimSpace(state.Extra["reward_state"]) != "" || strings.TrimSpace(state.Extra["completion_key"]) != "" {
				continue
			}
			definition, ok := c.byID[questID]
			if !ok {
				continue
			}
			hasReq, satisfied, reason := evaluateSeekingRequirementsAt(definition, character, inventory, accountInventory, repairedAt)
			if !hasReq || satisfied {
				continue
			}
			nextTrigger := int64(definitionInitialTrigger(definition, nil))
			if nextTrigger <= 0 {
				nextTrigger = 1
			}
			previous := state.ProgressValue
			state.ProgressValue = nextTrigger
			if !repairedAt.IsZero() {
				state.UpdatedAt = repairedAt
			}
			if state.Extra == nil {
				state.Extra = make(map[string]string, 4)
			}
			state.Extra["seeking_reconcile_reason"] = reason
			state.Extra["seeking_reconcile_previous"] = strconv.FormatInt(previous, 10)
			if definition.Path != "" {
				state.Extra["pvf_path"] = definition.Path
			}
			if definition.Type != "" {
				state.Extra["quest_type"] = definition.Type
			}
			states[questID] = state
			changed[field] = true
			plan.Repairs = append(plan.Repairs, StaleSeekingTriggerRepair{
				QuestID:         questID,
				Field:           field,
				PreviousTrigger: previous,
				CurrentTrigger:  nextTrigger,
				PVFPath:         definition.Path,
				Reason:          reason,
			})
		}
	}

	reconcile(plan.Record.States, dnfrepo.QuestFieldStates)
	reconcile(plan.Record.Progress, dnfrepo.QuestFieldProgress)
	for _, field := range []dnfrepo.QuestField{dnfrepo.QuestFieldStates, dnfrepo.QuestFieldProgress} {
		if changed[field] {
			plan.ChangedFields = append(plan.ChangedFields, field)
		}
	}
	if len(plan.ChangedFields) > 0 && !repairedAt.IsZero() {
		plan.Record.UpdatedAt = repairedAt
	}
	return plan, nil
}
