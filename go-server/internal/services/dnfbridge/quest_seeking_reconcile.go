package dnfbridge

import (
	"context"
	"math"
	"strings"

	dnfquest "longheng.io/server/internal/modules/dnf/quest"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func currentActiveQuestRecordHasZeroProgress(record dnfrepo.QuestRecord) bool {
	for questID, state := range record.States {
		if questID > 0 && questStatusActive(state.Status) && state.ProgressValue == 0 &&
			strings.TrimSpace(state.Extra["reward_state"]) == "" &&
			strings.TrimSpace(state.Extra["completion_key"]) == "" {
			return true
		}
	}
	for questID, state := range record.Progress {
		if _, shadowed := record.States[questID]; shadowed {
			continue
		}
		if questID > 0 && questStatusActive(state.Status) && state.ProgressValue == 0 &&
			strings.TrimSpace(state.Extra["reward_state"]) == "" &&
			strings.TrimSpace(state.Extra["completion_key"]) == "" {
			return true
		}
	}
	return false
}

func (s *Service) reconcileStaleSeekingActiveQuestTriggers(
	ctx context.Context,
	session *gameSession,
	repositories dnfrepo.Group,
	record dnfrepo.QuestRecord,
	source string,
) (dnfrepo.QuestRecord, bool) {
	if s == nil || repositories.Quest == nil || repositories.Inventory == nil || !currentActiveQuestRecordHasZeroProgress(record) {
		return record, false
	}
	catalog, err := s.loadQuestCatalog(ctx)
	if err != nil {
		s.logGameEvent(session, "game-current-active-quest-seeking-reconcile-skipped",
			"character_id", record.CharacterID,
			"source", source,
			"reason", "quest_catalog_unavailable",
			"error", err)
		return record, false
	}
	return s.reconcileStaleSeekingActiveQuestTriggersWithCatalog(ctx, session, repositories, catalog, record, source)
}

func (s *Service) reconcileStaleSeekingActiveQuestTriggersWithCatalog(
	ctx context.Context,
	session *gameSession,
	repositories dnfrepo.Group,
	catalog *dnfquest.Catalog,
	record dnfrepo.QuestRecord,
	source string,
) (dnfrepo.QuestRecord, bool) {
	if s == nil || catalog == nil || repositories.Quest == nil || repositories.Inventory == nil || !currentActiveQuestRecordHasZeroProgress(record) {
		return record, false
	}
	inventory, invFound, err := repositories.Inventory.Load(ctx, record.CharacterID)
	if err != nil {
		s.logGameEvent(session, "game-current-active-quest-seeking-reconcile-skipped",
			"character_id", record.CharacterID,
			"source", source,
			"reason", "inventory_load_failed",
			"error", err)
		return record, false
	}
	if !invFound {
		return record, false
	}
	var characterPtr *dnfrepo.CharacterRecord
	if repositories.Character != nil {
		loadedCharacter, charFound, charErr := repositories.Character.Load(ctx, record.CharacterID)
		if charErr != nil {
			s.logGameEvent(session, "game-current-active-quest-seeking-reconcile-skipped",
				"character_id", record.CharacterID,
				"source", source,
				"reason", "character_load_failed",
				"error", charErr)
			return record, false
		}
		if charFound && loadedCharacter.CharacterID == record.CharacterID {
			characterPtr = &loadedCharacter
		}
	}
	var accountInventory dnfrepo.AccountInventoryRecord
	accountID := s.accountIDForSession(session)
	if repositories.AccountInventory != nil && accountID != "" {
		loadedAccount, accFound, accErr := repositories.AccountInventory.Load(ctx, accountID)
		if accErr != nil {
			s.logGameEvent(session, "game-current-active-quest-seeking-reconcile-skipped",
				"character_id", record.CharacterID,
				"account_id", accountID,
				"source", source,
				"reason", "account_inventory_load_failed",
				"error", accErr)
			return record, false
		}
		if accFound {
			accountInventory = loadedAccount
		}
	}
	plan, err := catalog.PlanStaleSeekingActiveTriggerRepairWithCharacter(record, characterPtr, inventory, accountInventory, s.gameplayNow().UTC())
	if err != nil || len(plan.ChangedFields) == 0 {
		return record, false
	}
	if err := dnfrepo.SaveQuestFields(ctx, repositories.Quest, plan.Record, plan.ChangedFields...); err != nil {
		s.logGameEvent(session, "game-current-active-quest-seeking-reconcile-skipped",
			"character_id", record.CharacterID,
			"source", source,
			"repair_count", len(plan.Repairs),
			"reason", "quest_state_save_failed",
			"error", err)
		return record, false
	}
	questIDs := make([]int64, 0, len(plan.Repairs))
	reasons := make([]string, 0, len(plan.Repairs))
	for _, repair := range plan.Repairs {
		questIDs = append(questIDs, repair.QuestID)
		if repair.Reason != "" {
			reasons = append(reasons, repair.Reason)
		}
		// 复位后必须同步清掉本会话的 op33 终态重放抑制，
		// 否则玩家不小退重新刷齐材料或补足金币时，op33 会被 triggerNoop 静默吞掉。
		if session != nil && repair.QuestID > 0 && repair.QuestID <= math.MaxUint16 {
			session.clearCurrentSetQuestTriggerReplayForQuest(session.selectedCharacterID, uint16(repair.QuestID))
		}
	}
	s.logGameEvent(session, "game-current-active-quest-seeking-reconciled",
		"character_id", record.CharacterID,
		"source", source,
		"repair_count", len(plan.Repairs),
		"quest_ids", questIDs,
		"repair_reasons", reasons,
		"changed_fields", plan.ChangedFields,
		"reason", "missing_required_seeking_conditions")
	return plan.Record, true
}
