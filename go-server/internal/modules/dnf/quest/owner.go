package quest

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/wedding"
)

var (
	ErrPVPRankRequired    = errors.New("quest requires current PVP grade")
	ErrOwnerUnavailable   = errors.New("quest owner unavailable")
	ErrCharacterRequired  = errors.New("selected character id required")
	ErrQuestIDRequired    = errors.New("quest id required")
	ErrCharacterNotFound  = errors.New("character record not found")
	ErrQuestPersistVerify = errors.New("persisted quest state verification failed")
	ErrQuestNotActive     = errors.New("quest is not active")
	ErrQuestCannotGiveUp  = errors.New("quest cannot be given up")
	ErrGiveUpNeedsAssets  = errors.New("quest give-up requires an inventory transaction")
)

type Owner struct {
	repositories dnfrepo.Group
	characters   dnfrepo.CharacterRepository
	quests       dnfrepo.QuestRepository
	inventory    dnfrepo.InventoryRepository
}

type PlanResult struct {
	AccountID   string
	CharacterID string
	Operation   string
	QuestID     int64
	Known       bool
	// StateChanged is true only after ApplySetTrigger has durably updated the
	// active quest state. A valid replay at the already-persisted state is not
	// a new client-success boundary.
	StateChanged bool
	// EchoOnly marks an authoritative persisted value that may be returned to
	// the client once without treating the client trigger as progress.
	EchoOnly          bool
	RankEcho          bool
	Status            string
	TriggerType       byte
	ProgressValue     int64
	RewardSelectIndex int64
	HasRewardSelect   bool
	Multiplier        int64
}

type AcceptResult struct {
	AccountID   string
	CharacterID string
	QuestID     uint16
	InitTrigger uint32
	Idempotent  bool
	PVFPath     string
	QuestType   string
}

type GiveUpResult struct {
	AccountID   string
	CharacterID string
	QuestID     uint16
}

func NewOwner(repos dnfrepo.Group) (*Owner, error) {
	if repos.Character == nil || repos.Quest == nil {
		return nil, ErrOwnerUnavailable
	}
	return &Owner{repositories: repos, characters: repos.Character, quests: repos.Quest, inventory: repos.Inventory}, nil
}

func (o *Owner) Plan(ctx context.Context, cmd Command) (PlanResult, error) {
	if o == nil || o.characters == nil || o.quests == nil {
		return PlanResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return PlanResult{}, ErrCharacterRequired
	}
	if cmd.QuestID == 0 {
		return PlanResult{}, ErrQuestIDRequired
	}
	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	character, ok, err := dnfrepo.LoadCharacterIdentity(ctx, o.characters, characterID)
	if err != nil {
		return PlanResult{}, err
	}
	if !ok {
		return PlanResult{}, ErrCharacterNotFound
	}
	record, ok, err := o.quests.Load(ctx, characterID)
	if err != nil {
		return PlanResult{}, err
	}
	state, known := questStateFor(record, int64(cmd.QuestID))
	result := PlanResult{
		AccountID:         character.AccountID,
		CharacterID:       characterID,
		Operation:         cmd.Operation,
		QuestID:           int64(cmd.QuestID),
		Known:             ok && known,
		Status:            state.Status,
		TriggerType:       state.TriggerType,
		ProgressValue:     state.ProgressValue,
		RewardSelectIndex: int64(cmd.RewardSelectIndex),
		HasRewardSelect:   cmd.HasRewardSelect,
		Multiplier:        int64(cmd.Multiplier),
	}
	if result.Multiplier == 0 {
		result.Multiplier = 1
	}
	if result.Status == "" {
		result.Status = "unknown"
	}
	if cmd.Operation == "set_quest_trigger" {
		result.TriggerType = cmd.TriggerType
	}
	return result, nil
}

// ApplyAccept closes the no-event-item accept path with one quest-row upsert.
// The ACK owner must call this first and may report success only after the
// persisted active state has been reloaded and verified.
//
// The wall clock stays here so existing callers and the deterministic 06:00
// boundary tests keep the old API; multi-service-day lifecycle tests use
// ApplyAcceptAt with an explicit clock.
func (o *Owner) ApplyAccept(ctx context.Context, catalog *Catalog, eligibility CharacterEligibility, cmd Command) (AcceptResult, error) {
	return o.ApplyAcceptAt(ctx, catalog, eligibility, cmd, time.Now())
}

// ApplyAcceptAt is ApplyAccept with an explicit accept time. The accepted row's
// UpdatedAt and the daily rollover share this single reading, so a fence that
// uses a fake gameplay clock can pin the accept to one service day.
func (o *Owner) ApplyAcceptAt(ctx context.Context, catalog *Catalog, eligibility CharacterEligibility, cmd Command, now time.Time) (AcceptResult, error) {
	if o == nil || o.characters == nil || o.quests == nil {
		return AcceptResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return AcceptResult{}, ErrCharacterRequired
	}
	if cmd.QuestID == 0 {
		return AcceptResult{}, ErrQuestIDRequired
	}
	definition, found := catalog.Find(int64(cmd.QuestID))
	if found && isPVPRank(definition) && o.repositories.CharacterSettlement != nil {
		// Serialize the grade read and activation against book/match promotion.
		var result AcceptResult
		err := o.repositories.CharacterSettlement.WithinCharacterSettlement(ctx, strconv.Itoa(int(cmd.SelectedCharacterID)), func(tx dnfrepo.Group) error {
			scoped, err := NewOwner(tx)
			if err != nil {
				return err
			}
			result, err = scoped.applyAcceptAt(ctx, catalog, eligibility, cmd, now, false)
			return err
		})
		return result, err
	}
	if found && catalog.IsStoryBookQuest(definition.ID) {
		// Serialize the account check with op34 on every character.
		if o.repositories.CharacterSettlement == nil {
			return AcceptResult{}, ErrOwnerUnavailable
		}
		var result AcceptResult
		err := o.repositories.CharacterSettlement.WithinCharacterSettlement(ctx, strconv.Itoa(int(cmd.SelectedCharacterID)), func(tx dnfrepo.Group) error {
			owner, err := NewOwner(tx)
			if err != nil {
				return err
			}
			eligibility.StoryBooks, err = LoadStoryBooks(ctx, tx.Account, cmd.AccountID)
			if err != nil {
				return err
			}
			result, err = owner.applyAcceptAt(ctx, catalog, eligibility, cmd, now, false)
			return err
		})
		return result, err
	}
	if !found || !weddingPreparationDefinition(definition) {
		return o.applyAcceptAt(ctx, catalog, eligibility, cmd, now, false)
	}
	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	character, found, err := o.characters.Load(ctx, characterID)
	if err != nil {
		return AcceptResult{}, err
	}
	if !found || character.CharacterID != characterID || character.AccountID == "" || character.AccountID != cmd.AccountID {
		return AcceptResult{}, ErrCharacterNotFound
	}
	hint, err := wedding.Read(character)
	if err != nil || hint.Phase != wedding.Engaged {
		return AcceptResult{}, ErrQuestNotAcceptable
	}
	partnerID := strconv.FormatInt(hint.PartnerID, 10)
	ids := []string{characterID, partnerID}
	if _, err := dnfrepo.WeddingPairScope(ids); err != nil {
		return AcceptResult{}, ErrQuestNotAcceptable
	}
	unit, available := o.repositories.CharacterTrade.(dnfrepo.WeddingQuestUnitOfWork)
	if !available {
		return AcceptResult{}, ErrOwnerUnavailable
	}
	ids, _ = dnfrepo.CharacterInventoryGroupIDs(ids)
	var result AcceptResult
	err = unit.WithinWeddingQuests(ctx, ids, func(characters dnfrepo.CharacterRepository, quests dnfrepo.QuestRepository) error {
		if characters == nil || quests == nil {
			return ErrOwnerUnavailable
		}
		var current dnfrepo.CharacterRecord
		for _, id := range ids {
			row, found, err := characters.Load(ctx, id)
			if err != nil {
				return err
			}
			if !found || row.CharacterID != id {
				return ErrQuestNotAcceptable
			}
			if id == characterID {
				current = row
			}
		}
		// The pre-transaction partner was only a lock hint. A cancellation or
		// different engagement must be observed before any task is inserted.
		state, err := wedding.Read(current)
		if err != nil || state.Phase != wedding.Engaged || strconv.FormatInt(state.PartnerID, 10) != partnerID {
			return ErrQuestNotAcceptable
		}
		scoped := *o
		scoped.characters, scoped.quests = characters, quests
		scoped.repositories.Character, scoped.repositories.Quest = characters, quests
		scoped.repositories.CharacterTrade = nil
		result, err = scoped.applyAcceptAt(ctx, catalog, eligibility, cmd, now, true)
		return err
	})
	if err != nil {
		return AcceptResult{}, err
	}
	return result, nil
}

func (o *Owner) applyAcceptAt(ctx context.Context, catalog *Catalog, eligibility CharacterEligibility, cmd Command, now time.Time, pairLocked bool) (AcceptResult, error) {
	if o == nil || o.characters == nil || o.quests == nil {
		return AcceptResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return AcceptResult{}, ErrCharacterRequired
	}
	if cmd.QuestID == 0 {
		return AcceptResult{}, ErrQuestIDRequired
	}
	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	character, ok, err := o.characters.Load(ctx, characterID)
	if err != nil {
		return AcceptResult{}, err
	}
	if !ok {
		return AcceptResult{}, ErrCharacterNotFound
	}
	record, hasRecord, err := o.quests.Load(ctx, characterID)
	if err != nil {
		return AcceptResult{}, err
	}
	if !hasRecord {
		record = dnfrepo.QuestRecord{CharacterID: characterID}
	}
	before := record
	record = dnfrepo.CloneQuest(record)
	// Account unlocks and recognized event prerequisites retain exact physical ownership.
	// This narrow policy does not change ordinary legacy quest acceptance.
	if cmd.QuestID == 5578 || cmd.QuestID == 5579 || (eligibility.bastetOrdealEvent2471Recognized && catalog.IsBastetOrdealQuest(int64(cmd.QuestID))) || catalog.IsStoryBookQuest(int64(cmd.QuestID)) {
		if strings.TrimSpace(character.CharacterID) != characterID || strings.TrimSpace(cmd.AccountID) == "" || strings.TrimSpace(character.AccountID) != strings.TrimSpace(cmd.AccountID) {
			return AcceptResult{}, ErrCharacterNotFound
		}
		if strings.TrimSpace(record.CharacterID) != characterID {
			return AcceptResult{}, ErrQuestPersistVerify
		}
	}
	definition, definitionKnown := catalog.Find(int64(cmd.QuestID))
	if !definitionKnown {
		return AcceptResult{}, ErrQuestDefinitionMissing
	}
	if weddingPreparationDefinition(definition) {
		if character.CharacterID != characterID || character.AccountID == "" || character.AccountID != cmd.AccountID {
			return AcceptResult{}, ErrCharacterNotFound
		}
		eligibility, err = WithWeddingEligibility(ctx, o.characters, character, eligibility)
		if err != nil {
			return AcceptResult{}, err
		}
		if eligibility.weddingPartner == "" {
			return AcceptResult{}, ErrQuestNotAcceptable
		}
	}
	// 一次接取只取一次时钟：Decide 与 Plan 必须用同一个服务日做每日投影，
	// 否则恰好跨 06:00 换日时两边可能对“今天还能不能接”给出不同答案。
	// DecideAccept is the same authority the client-facing acceptable-quest list
	// runs (Catalog.QuestList). Routing both sides through it is what keeps
	// "the client was told it may accept this" and "the server accepts this"
	// from drifting apart.
	decision, err := catalog.DecideAcceptAt(eligibility, record, int64(cmd.QuestID), now)
	if err != nil {
		return AcceptResult{}, err
	}
	if decision == AcceptIdempotent {
		existing, known := questStateFor(record, int64(cmd.QuestID))
		if !known || !isActiveQuestStatus(existing.Status) {
			return AcceptResult{}, ErrQuestPersistVerify
		}
		if existing.ProgressValue < 0 || existing.ProgressValue > int64(^uint32(0)) {
			return AcceptResult{}, ErrQuestPersistVerify
		}
		return AcceptResult{
			AccountID:   character.AccountID,
			CharacterID: characterID,
			QuestID:     cmd.QuestID,
			InitTrigger: uint32(existing.ProgressValue),
			Idempotent:  true,
			PVFPath:     definition.Path,
			QuestType:   definition.Type,
		}, nil
	}
	eligibility.PVPGrade = character.Stats["pvp_grade"]
	plan, err := catalog.PlanAcceptAt(eligibility, record, int64(cmd.QuestID), now)
	if err != nil {
		return AcceptResult{}, err
	}
	if record.States == nil {
		record.States = make(map[int64]dnfrepo.QuestState, 1)
	}
	record.States[int64(cmd.QuestID)] = dnfrepo.QuestState{
		Status:        "active",
		ProgressValue: int64(plan.InitTrigger),
		UpdatedAt:     now,
		Extra: map[string]string{
			"pvf_path":   plan.Path,
			"quest_type": plan.Type,
		},
	}
	if isPVPRank(definition) {
		record.States[plan.QuestID] = projectRank(record.States[plan.QuestID], definition, eligibility.PVPGrade, now)
	}
	if weddingPreparationDefinition(definition) {
		record.States[int64(cmd.QuestID)].Extra["wedding_partner"] = eligibility.weddingPartner
	}
	if catalog.IsWorldMapHuntQuest(int64(cmd.QuestID)) {
		record.States[int64(cmd.QuestID)].Extra[worldMapHuntProgressKey] = "1"
	}
	for _, linked := range plan.LinkedSubQuests {
		record.States[linked.QuestID] = dnfrepo.QuestState{
			Status:        "active",
			ProgressValue: int64(linked.InitTrigger),
			UpdatedAt:     now,
			Extra: map[string]string{
				"pvf_path":                     linked.Path,
				"quest_type":                   linked.Type,
				"main_quest_id":                strconv.FormatInt(plan.QuestID, 10),
				"auto_activated_by_main_quest": "true",
			},
		}
	}
	record.CharacterID = characterID
	record.UpdatedAt = now
	if _, delta := o.quests.(dnfrepo.QuestDeltaWriter); !delta && !pairLocked &&
		(clearMapRecordHasWeddingPreparation(before) || clearMapRecordHasWeddingPreparation(record)) {
		return AcceptResult{}, ErrOwnerUnavailable
	}
	// Existing rows use the complete before/after delta, including linked
	// activations. Preserve the original first-row upsert for ordinary accepts:
	// the SQL delta writer requires an existing quest parent to lock.
	if !hasRecord && !pairLocked {
		err = dnfrepo.SaveQuestFields(ctx, o.quests, record, dnfrepo.QuestFieldStates)
	} else {
		err = dnfrepo.SaveQuestChanges(ctx, o.quests, before, record, dnfrepo.QuestFieldStates)
	}
	if err != nil {
		return AcceptResult{}, err
	}
	persisted, ok, err := o.quests.Load(ctx, characterID)
	if err != nil {
		return AcceptResult{}, err
	}
	state, known := questStateFor(persisted, int64(cmd.QuestID))
	if !ok || !known || !isActiveQuestStatus(state.Status) || state.ProgressValue != int64(plan.InitTrigger) {
		return AcceptResult{}, ErrQuestPersistVerify
	}
	for _, linked := range plan.LinkedSubQuests {
		state, known := questStateFor(persisted, linked.QuestID)
		if !known || !isActiveQuestStatus(state.Status) || state.ProgressValue != int64(linked.InitTrigger) {
			return AcceptResult{}, ErrQuestPersistVerify
		}
	}
	return AcceptResult{
		AccountID:   character.AccountID,
		CharacterID: characterID,
		QuestID:     cmd.QuestID,
		InitTrigger: plan.InitTrigger,
		PVFPath:     plan.Path,
		QuestType:   plan.Type,
	}, nil
}

func isActiveQuestStatus(status string) bool {
	switch normalizeStatus(status) {
	case "active", "accepted", "inprogress", "progress":
		return true
	default:
		return false
	}
}

// ApplyGiveUp closes the current no-asset quest-abandon path. It deletes the
// active state from both repository projections, persists the complete changed
// fields, and verifies that the quest is absent before an ACK can be emitted.
// Quests whose PVF definition can own quest items fail closed until their
// inventory reclamation can share the same transaction.
func (o *Owner) ApplyGiveUp(ctx context.Context, catalog *Catalog, cmd Command) (GiveUpResult, error) {
	return o.ApplyGiveUpWithMaterialResolver(ctx, catalog, cmd, nil)
}

// ApplyGiveUpWithMaterialResolver also admits collection quests whose targets
// are proven ordinary materials. The reference recovery policy retains these
// items on abandonment. Activation grants, quest drops and quest items still
// require an inventory transaction and remain rejected on this no-asset path.
func (o *Owner) ApplyGiveUpWithMaterialResolver(ctx context.Context, catalog *Catalog, cmd Command, ordinaryMaterial func(int64) (bool, error)) (GiveUpResult, error) {
	if o == nil || o.characters == nil || o.quests == nil {
		return GiveUpResult{}, ErrOwnerUnavailable
	}
	if cmd.SelectedCharacterID == 0 {
		return GiveUpResult{}, ErrCharacterRequired
	}
	if cmd.QuestID == 0 {
		return GiveUpResult{}, ErrQuestIDRequired
	}
	if catalog == nil {
		return GiveUpResult{}, ErrQuestDefinitionMissing
	}
	definition, known := catalog.Find(int64(cmd.QuestID))
	if !known {
		return GiveUpResult{}, ErrQuestDefinitionMissing
	}
	if definition.CantGiveUp {
		return GiveUpResult{}, ErrQuestCannotGiveUp
	}
	if questGiveUpNeedsAssetTransaction(definition) {
		if !giveUpCanRetainOrdinaryMaterials(definition, ordinaryMaterial) {
			return GiveUpResult{}, ErrGiveUpNeedsAssets
		}
	}

	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	character, found, err := o.characters.Load(ctx, characterID)
	if err != nil {
		return GiveUpResult{}, err
	}
	if !found {
		return GiveUpResult{}, ErrCharacterNotFound
	}
	record, found, err := o.quests.Load(ctx, characterID)
	if err != nil {
		return GiveUpResult{}, err
	}
	if !found {
		return GiveUpResult{}, ErrQuestNotActive
	}
	record = dnfrepo.CloneQuest(record)
	before := dnfrepo.CloneQuest(record)
	questID := int64(cmd.QuestID)
	state, known := questStateFor(record, questID)
	if !known || !isActiveQuestStatus(state.Status) {
		return GiveUpResult{}, ErrQuestNotActive
	}

	changedFields := make([]dnfrepo.QuestField, 0, 2)
	if _, exists := record.States[questID]; exists {
		delete(record.States, questID)
		changedFields = append(changedFields, dnfrepo.QuestFieldStates)
	}
	if _, exists := record.Progress[questID]; exists {
		delete(record.Progress, questID)
		changedFields = append(changedFields, dnfrepo.QuestFieldProgress)
	}
	if len(changedFields) == 0 {
		return GiveUpResult{}, ErrQuestNotActive
	}
	record.CharacterID = characterID
	record.UpdatedAt = time.Now()
	if err := dnfrepo.SaveQuestChanges(ctx, o.quests, before, record, changedFields...); err != nil {
		return GiveUpResult{}, err
	}
	persisted, found, err := o.quests.Load(ctx, characterID)
	if err != nil {
		return GiveUpResult{}, err
	}
	if !found {
		return GiveUpResult{}, ErrQuestPersistVerify
	}
	if persistedState, exists := questStateFor(persisted, questID); exists && isActiveQuestStatus(persistedState.Status) {
		return GiveUpResult{}, ErrQuestPersistVerify
	}
	return GiveUpResult{
		AccountID:   character.AccountID,
		CharacterID: characterID,
		QuestID:     cmd.QuestID,
	}, nil
}

func giveUpCanRetainOrdinaryMaterials(definition Definition, resolve func(int64) (bool, error)) bool {
	if resolve == nil || definition.HasDependGiveItem || len(definition.MonsterRewardItems) != 0 || len(definition.EnemyRewardItems) != 0 {
		return false
	}
	// Admit only understood, complete item/count pairs. Other quest types and
	// missing item metadata retain the conservative reclamation boundary.
	switch normalizeQuestTag(definition.Type) {
	case "seeking":
		if len(definition.IntData) == 0 || len(definition.IntData)%2 != 0 {
			return false
		}
	case "seek n meet npc":
		if len(definition.IntData) < 2 {
			return false
		}
	default:
		return false
	}
	rules := finishDefinitionSeekingRules(definition)
	if len(rules) == 0 {
		return false
	}
	if normalizeQuestTag(definition.Type) == "seeking" && len(rules)*2 != len(definition.IntData) {
		return false
	}
	for _, rule := range rules {
		if rule.ItemID <= 0 || rule.Count <= 0 {
			return false
		}
		ordinary, err := resolve(rule.ItemID)
		if err != nil || !ordinary {
			return false
		}
	}
	return true
}

func questGiveUpNeedsAssetTransaction(definition Definition) bool {
	if definition.HasDependGiveItem || len(definition.MonsterRewardItems) != 0 || len(definition.EnemyRewardItems) != 0 {
		return true
	}
	switch normalizeQuestTag(definition.Type) {
	case "seeking", "get item", "seek n meet npc":
		return true
	default:
		return false
	}
}

// ApplySetTrigger 按旧客户端 SET_TRIGGER 语义更新任务进度，但不代表 handler 已允许成功 ACK。
func (o *Owner) ApplySetTrigger(ctx context.Context, cmd Command) (PlanResult, error) {
	return o.ApplySetTriggerWithCatalog(ctx, cmd, nil)
}

func (o *Owner) ApplySetTriggerWithCatalog(ctx context.Context, cmd Command, catalog *Catalog) (PlanResult, error) {
	result, err := o.Plan(ctx, cmd)
	if err != nil {
		return PlanResult{}, err
	}
	if cmd.Operation != "set_quest_trigger" || !result.Known || !isActiveQuestStatus(result.Status) {
		return result, nil
	}

	characterID := strconv.FormatUint(uint64(cmd.SelectedCharacterID), 10)
	record, ok, err := o.quests.Load(ctx, characterID)
	if err != nil {
		return PlanResult{}, err
	}
	if !ok {
		return result, nil
	}
	record = dnfrepo.CloneQuest(record)
	before := dnfrepo.CloneQuest(record)
	state, field, known := mutableQuestState(&record, int64(cmd.QuestID))
	if !known {
		return result, nil
	}
	if catalog != nil {
		if def, ok := catalog.Find(int64(cmd.QuestID)); ok && isPVPRank(def) {
			return o.applyRankTrigger(ctx, cmd, def, result)
		}
	}
	if knownRankID(int64(cmd.QuestID)) || normalizeQuestTag(state.Extra["quest_type"]) == "pvp rank" || catalog == nil && normalizeQuestTag(state.Extra["quest_type"]) == "pvp quest" {
		return PlanResult{}, ErrPVPRankRequired
	}
	if isRentalGuideQuestState(state) {
		// A successful equipment rental is the only authority that advances
		// this guide. Echo the committed remaining count without mutating it.
		result.ProgressValue = state.ProgressValue
		result.TriggerType = state.TriggerType
		result.EchoOnly = true
		return result, nil
	}
	if normalizeQuestTag(state.Extra["quest_type"]) == "raid phase clear" || state.Extra[worldMapHuntProgressKey] == "1" || cmd.QuestID == 20737 {
		// A client trigger can echo the authoritative remaining count, but
		// cannot substitute for a committed raid result or worldmap kill.
		return result, nil
	}

	oldProgress := state.ProgressValue
	newProgress := clampQuestProgress(nextTriggerProgress(ctx, o.inventory, characterID, state, cmd))
	if newProgress == oldProgress && state.TriggerType == cmd.TriggerType {
		result.ProgressValue = newProgress
		return result, nil
	}

	state.TriggerType = cmd.TriggerType
	state.ProgressValue = newProgress
	state.UpdatedAt = time.Now()
	if state.Extra == nil {
		state.Extra = make(map[string]string, 2)
	}
	state.Extra["last_set_trigger_type"] = strconv.Itoa(int(cmd.TriggerType))
	state.Extra["last_set_trigger_increment"] = strconv.FormatBool(cmd.IsIncrement)
	switch field {
	case dnfrepo.QuestFieldStates:
		record.States[int64(cmd.QuestID)] = state
	case dnfrepo.QuestFieldProgress:
		record.Progress[int64(cmd.QuestID)] = state
	}
	record.UpdatedAt = time.Now()
	if err := dnfrepo.SaveQuestChanges(ctx, o.quests, before, record, field); err != nil {
		return PlanResult{}, err
	}
	result.StateChanged = true
	result.TriggerType = state.TriggerType
	result.ProgressValue = state.ProgressValue
	return result, nil
}

func questStateFor(record dnfrepo.QuestRecord, questID int64) (dnfrepo.QuestState, bool) {
	if state, ok := record.States[questID]; ok {
		return state, true
	}
	if state, ok := record.Progress[questID]; ok {
		return state, true
	}
	return dnfrepo.QuestState{}, false
}

func mutableQuestState(record *dnfrepo.QuestRecord, questID int64) (dnfrepo.QuestState, dnfrepo.QuestField, bool) {
	if record == nil {
		return dnfrepo.QuestState{}, "", false
	}
	if state, ok := record.States[questID]; ok {
		return state, dnfrepo.QuestFieldStates, true
	}
	if state, ok := record.Progress[questID]; ok {
		return state, dnfrepo.QuestFieldProgress, true
	}
	return dnfrepo.QuestState{}, "", false
}

func nextTriggerProgress(ctx context.Context, inventory dnfrepo.InventoryRepository, characterID string, state dnfrepo.QuestState, cmd Command) int64 {
	if cmd.TriggerType == 1 {
		itemIDs := parseSeekingItemIDs(state.Extra)
		if len(itemIDs) > 0 && inventory != nil {
			return seekingMissingMask(ctx, inventory, characterID, itemIDs, parseSeekingItemCounts(state.Extra, len(itemIDs)))
		}
	}
	if channel, ok := setTriggerPackedChannel(cmd.TriggerType); ok {
		if state.ProgressValue < 0 || state.ProgressValue > int64(^uint32(0)) {
			return state.ProgressValue
		}
		progress := uint32(state.ProgressValue)
		if cmd.IsIncrement {
			return int64(incrementPackedTriggerChannel(progress, channel))
		}
		return int64(decrementPackedTriggerChannel(progress, channel))
	}
	if cmd.IsIncrement {
		return state.ProgressValue + 1
	}
	if state.ProgressValue > 0 {
		return state.ProgressValue - 1
	}
	return 0
}

// Current-client op33 uses one-hot trigger types for the three 9-bit channels
// stored in the active quest's packed u32 trigger value. Treating those values
// as one scalar counter pollutes adjacent channels and makes the client feed
// the malformed value back through op33 indefinitely.
func setTriggerPackedChannel(triggerType byte) (int, bool) {
	switch triggerType {
	case 0x10:
		return 0, true
	case 0x20:
		return 1, true
	case 0x40:
		return 2, true
	default:
		return 0, false
	}
}

func incrementPackedTriggerChannel(trigger uint32, channel int) uint32 {
	if channel < 0 || channel > 2 {
		return trigger
	}
	shift := channel * 9
	current := (trigger >> shift) & 0x1ff
	if current == 0x1ff {
		return trigger
	}
	trigger &^= 0x1ff << shift
	trigger |= (current + 1) << shift
	return trigger
}

// clampQuestProgress ensures quest progress never goes negative (defensive
// guard against malformed client triggers or dungeon-ID leakage).
func clampQuestProgress(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

func parseSeekingItemIDs(extra map[string]string) []int64 {
	for _, key := range []string{"seeking_item_ids", "seek_item_ids", "required_item_ids", "item_ids"} {
		if values := parseIntList(extra[key]); len(values) > 0 {
			return values
		}
	}
	return nil
}

func parseSeekingItemCounts(extra map[string]string, n int) []int64 {
	for _, key := range []string{"seeking_item_counts", "seek_item_counts", "required_item_counts", "item_counts"} {
		values := parseIntList(extra[key])
		if len(values) > 0 {
			for len(values) < n {
				values = append(values, 1)
			}
			return values[:n]
		}
	}
	values := make([]int64, n)
	for i := range values {
		values[i] = 1
	}
	return values
}

func parseIntList(raw string) []int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case ',', ';', '|', ' ', '\t', '\n', '\r':
			return true
		default:
			return false
		}
	})
	out := make([]int64, 0, len(parts))
	for _, part := range parts {
		value, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err == nil && value > 0 {
			out = append(out, value)
		}
	}
	return out
}

func seekingMissingMask(ctx context.Context, inventory dnfrepo.InventoryRepository, characterID string, itemIDs []int64, counts []int64) int64 {
	record, ok, err := inventory.Load(ctx, characterID)
	if err != nil || !ok {
		return 0
	}
	now := time.Now().UTC()
	var mask int64
	for index, itemID := range itemIDs {
		required := int64(1)
		if index < len(counts) && counts[index] > 0 {
			required = counts[index]
		}
		if countItemInMainAt(record, itemID, now) < required && index < 63 {
			mask |= 1 << index
		}
	}
	return mask
}

func countItemInMain(record dnfrepo.InventoryRecord, itemID int64) int64 {
	return countItemInMainAt(record, itemID, time.Now().UTC())
}

func countItemInMainAt(record dnfrepo.InventoryRecord, itemID int64, now time.Time) int64 {
	var total int64
	for key, stack := range record.Slots {
		if !strings.HasPrefix(key, "0:") || stack.ItemID != itemID {
			continue
		}
		if !now.IsZero() && !stack.ExpireAt.IsZero() && !now.Before(stack.ExpireAt.UTC()) {
			continue
		}
		if stack.Count <= 0 {
			total++
			continue
		}
		total += stack.Count
	}
	return total
}

func planError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, err)
}
