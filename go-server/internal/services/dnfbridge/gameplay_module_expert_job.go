package dnfbridge

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfexpertjob "longheng.io/server/internal/modules/dnf/expertjob"
	dnfinventory "longheng.io/server/internal/modules/dnf/inventory"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

const (
	currentExpertJobCompoundRequestSize   = 8
	currentExpertJobExtractionRequestSize = 6
)

type currentExpertJobCompoundRequest struct {
	RecipeItemID int64
	Count        int
	CardSlot     int16
}

type currentExpertJobExtractionRequest struct {
	ExtractorType byte
	ExtractorSlot int16
	TargetList    byte
	TargetSlot    int16
}

type currentExpertJobCompoundResult struct {
	Plan    dnfexpertjob.CompoundPlan
	JobType byte
}

type currentExpertJobExtractionMaterial struct {
	Slot   int16
	ItemID uint32
	Count  uint32
}

type currentExpertJobExtractionResult struct {
	JobType        byte
	TargetList     byte
	TargetSlot     int16
	Materials      []currentExpertJobExtractionMaterial
	LevelChanged   bool
	ExperienceGain int64
}

func expertJobGameplayModule() gameplayModuleDefinition {
	compound := uint16(dnfenum.CmdPacketCompoundItemByExpertJob)
	extraction := uint16(dnfenum.CmdPacketExpertExtraction)
	giveUp := uint16(dnfenum.CmdPacketGiveupExpertJob)
	handleCompound := func(service *Service, session *gameSession, request gameplayRequest) error {
		return service.handleCurrentExpertJobCompound(session, request.Body)
	}
	handleExtraction := func(service *Service, session *gameSession, request gameplayRequest) error {
		return service.handleCurrentExpertJobExtraction(session, request.Body)
	}
	module := gameplayModuleDefinition{
		Name: "expert-job",
		LegacyHandlers: map[uint16]gameplayHandler{
			compound:   handleCompound,
			extraction: handleExtraction,
			giveUp: func(service *Service, session *gameSession, request gameplayRequest) error {
				return service.handleCurrentExpertJobGiveUp(session, request.Body)
			},
		},
		UpperHandlers: map[uint16]gameplayHandler{
			compound: defaultClassGameplayHandler(
				"game-expert-job-compound-blocked",
				"current_exe_op238_command_class_mismatch",
				func(service *Service, session *gameSession, body []byte) error {
					return service.handleCurrentExpertJobCompound(session, body)
				},
			),
			extraction: defaultClassGameplayHandler(
				"game-expert-job-extraction-blocked",
				"current_exe_op416_command_class_mismatch",
				func(service *Service, session *gameSession, body []byte) error {
					return service.handleCurrentExpertJobExtraction(session, body)
				},
			),
			giveUp: defaultClassGameplayHandler(
				"game-expert-job-give-up-blocked",
				"current_exe_op239_command_class_mismatch",
				func(service *Service, session *gameSession, body []byte) error {
					return service.handleCurrentExpertJobGiveUp(session, body)
				},
			),
		},
		LegacyNormalizers: map[uint16]gameplayLegacyNormalizer{
			compound: func(body []byte) []byte {
				return stripLegacyTransportTrailer(body, currentExpertJobCompoundRequestSize)
			},
			extraction: func(body []byte) []byte {
				return stripLegacyTransportTrailer(body, currentExpertJobExtractionRequestSize)
			},
			giveUp: func(body []byte) []byte {
				return stripLegacyTransportTrailer(body, 0)
			},
		},
	}
	registerStore := func(opcode uint16, handler func(*Service, *gameSession, uint16, []byte) error) {
		captured := opcode
		module.LegacyHandlers[captured] = func(service *Service, session *gameSession, request gameplayRequest) error {
			return handler(service, session, captured, request.Body)
		}
		module.UpperHandlers[captured] = defaultClassGameplayHandler(
			"game-expert-job-store-blocked",
			"current_exe_expert_job_store_command_class_mismatch",
			func(service *Service, session *gameSession, body []byte) error {
				return handler(service, session, captured, body)
			},
		)
	}
	registerStore(uint16(dnfenum.CmdPacketCreateExpertJobStore), (*Service).handleCurrentExpertJobStoreCreate)
	registerStore(uint16(dnfenum.CmdPacketEnterExpertJobStore), (*Service).handleCurrentExpertJobStoreEnter)
	registerStore(uint16(dnfenum.CmdPacketCloseExpertJobStore), (*Service).handleCurrentExpertJobStoreClose)
	registerStore(uint16(dnfenum.CmdPacketRepairDisjointMachine), (*Service).handleCurrentExpertJobStoreRepair)
	registerStore(uint16(dnfenum.CmdPacketRepairExpertJobStore), (*Service).handleCurrentExpertJobStoreRepair)
	registerStore(uint16(dnfenum.CmdPacketUpgradeDisjointMachine), (*Service).handleCurrentExpertJobStoreUpgrade)
	// op235 与「深渊派对开始」共用 opcode（厂商 `GameProtocolHandler.cs:970-978
	// HandleSharedDisjointOrHellParty`）：包装函数先问"当前是不是带波次的深渊房间"，
	// 答不上来就原样落到既有的分解机 handler。默认档 accept、回退档
	// `DNFBRIDGE_HELL_PARTY_START_CMD=legacy`（逐字节今天）。见 dungeon_hell_party_start.go。
	registerStore(uint16(dnfenum.CmdPacketRequestDisjointItem), (*Service).handleCurrentExpertJobStoreDisjointOrHellPartyStart)
	registerStore(uint16(dnfenum.CmdPacketUseEnchantStore), (*Service).handleCurrentExpertJobStoreEnchant)
	return module
}

func parseCurrentExpertJobCompoundRequest(body []byte) (currentExpertJobCompoundRequest, error) {
	if len(body) != currentExpertJobCompoundRequestSize {
		return currentExpertJobCompoundRequest{}, fmt.Errorf("expert job compound body=%d", len(body))
	}
	request := currentExpertJobCompoundRequest{
		RecipeItemID: int64(int32(binary.LittleEndian.Uint32(body[0:4]))),
		Count:        int(binary.LittleEndian.Uint16(body[4:6])),
		CardSlot:     int16(binary.LittleEndian.Uint16(body[6:8])),
	}
	if request.RecipeItemID <= 0 || request.Count <= 0 || request.CardSlot < -1 {
		return currentExpertJobCompoundRequest{}, errors.New("expert job compound request is invalid")
	}
	return request, nil
}

func parseCurrentExpertJobExtractionRequest(body []byte) (currentExpertJobExtractionRequest, error) {
	if len(body) != currentExpertJobExtractionRequestSize {
		return currentExpertJobExtractionRequest{}, fmt.Errorf("expert job extraction body=%d", len(body))
	}
	request := currentExpertJobExtractionRequest{
		ExtractorType: body[0],
		ExtractorSlot: int16(binary.LittleEndian.Uint16(body[1:3])),
		TargetList:    body[3],
		TargetSlot:    int16(binary.LittleEndian.Uint16(body[4:6])),
	}
	if (request.ExtractorType != dnfexpertjob.EnchanterType && request.ExtractorType != dnfexpertjob.AlchemistType && request.ExtractorType != dnfexpertjob.DollControllerType) ||
		request.ExtractorSlot < 0 || request.TargetList != dnfrepo.MainInventoryListType ||
		request.TargetSlot < 0 || request.ExtractorSlot == request.TargetSlot {
		return currentExpertJobExtractionRequest{}, errors.New("expert job extraction request is invalid")
	}
	return request, nil
}

func (s *Service) handleCurrentExpertJobCompound(session *gameSession, body []byte) error {
	request, err := parseCurrentExpertJobCompoundRequest(body)
	if err != nil {
		s.logGameEvent(session, "game-expert-job-compound-rejected", "body_len", len(body), "reason", err)
		return s.sendGameUpperFailure(session, uint16(dnfenum.CmdPacketCompoundItemByExpertJob), 19)
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	result, err := s.commitCurrentExpertJobCompound(ctx, session, request)
	if err != nil {
		code := currentExpertJobCompoundError(err)
		s.logGameEvent(session, "game-expert-job-compound-rejected", "recipe", request.RecipeItemID, "count", request.Count, "error", err, "error_code", code)
		return s.sendGameUpperFailure(session, uint16(dnfenum.CmdPacketCompoundItemByExpertJob), code)
	}
	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketCompoundItemByExpertJob), buildCurrentExpertJobCompoundSuccessBody(result.Plan), dnfproto.DefaultChannelClassification); err != nil {
		return err
	}
	if err := s.sendSelectedCurrentContainerListsRefresh(session, "expert_job_compound_after_ack"); err != nil {
		return err
	}
	// The client cache also needs ordinary progress between level changes.
	// Reload only after the owner transaction commits; failed or zero-gain
	// attempts must not publish new experience.
	if result.Plan.ExperienceGain != 0 || result.Plan.LevelChanged {
		if err := s.sendCurrentExpertJobInfoFromRepository(session, result.JobType, true); err != nil {
			return err
		}
	}
	s.logGameEvent(session, "game-expert-job-compound-committed", "job_type", result.JobType, "recipe", request.RecipeItemID, "attempts", request.Count, "successes", result.Plan.SuccessCount, "failures", result.Plan.FailureCount, "experience_gain", result.Plan.ExperienceGain)
	return nil
}

func (s *Service) handleCurrentExpertJobExtraction(session *gameSession, body []byte) error {
	request, err := parseCurrentExpertJobExtractionRequest(body)
	if err != nil {
		s.logGameEvent(session, "game-expert-job-extraction-rejected", "body_len", len(body), "reason", err)
		return s.sendGameUpperFailure(session, uint16(dnfenum.CmdPacketExpertExtraction), 19)
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	var result currentExpertJobExtractionResult
	var projected *nativeExtractionOutcome
	if session.nativeExtractionReplay != nil {
		projected, err = session.nativeExtractionReplay.take(request)
		if err == nil {
			result = projected.result
		}
	} else {
		result, err = s.commitCurrentExpertJobExtraction(ctx, session, request)
	}
	if err != nil {
		code := currentExpertJobExtractionError(err)
		s.logGameEvent(session, "game-expert-job-extraction-rejected", "extractor_type", request.ExtractorType, "extractor_slot", request.ExtractorSlot, "target_slot", request.TargetSlot, "error", err, "error_code", code)
		return s.sendGameUpperFailure(session, uint16(dnfenum.CmdPacketExpertExtraction), code)
	}
	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketExpertExtraction), buildCurrentExpertJobExtractionSuccessBody(result), dnfproto.DefaultChannelClassification); err != nil {
		return err
	}
	if projected != nil {
		if err := s.sendNativeExtractionProjection(session, projected); err != nil {
			return err
		}
	} else {
		// 86 在成功应答后仅刷新来源与产物槽；整容器替换会重建原生提取窗口引用的道具对象。
		// 保留每个请求的原生应答及本次获得数量，不按时间猜测或合并选择范围。
		refreshes := make([]alignedcmd.ItemSlotRefresh, 0, len(result.Materials)+1)
		refreshes = append(refreshes, alignedcmd.ItemSlotRefresh{ListType: result.TargetList, SlotIndex: result.TargetSlot})
		for _, material := range result.Materials {
			refreshes = append(refreshes, alignedcmd.ItemSlotRefresh{ListType: dnfrepo.MainInventoryListType, SlotIndex: material.Slot})
		}
		if err := s.sendSelectedIncrementalItemSlotRefreshes(session, "expert_job_extraction_changed_slots_after_ack", refreshes); err != nil {
			return err
		}
		if result.ExperienceGain != 0 || result.LevelChanged {
			if err := s.sendCurrentExpertJobExtractionProgress(session, result.JobType, result.LevelChanged); err != nil {
				return err
			}
		}
	}
	s.logGameEvent(session, "game-expert-job-extraction-committed", "job_type", result.JobType, "extractor_slot", request.ExtractorSlot, "target_slot", request.TargetSlot, "materials", len(result.Materials))
	return nil
}

func (s *Service) commitCurrentExpertJobCompound(ctx context.Context, session *gameSession, request currentExpertJobCompoundRequest) (currentExpertJobCompoundResult, error) {
	jobCatalog, items, owner, accountID, characterID, err := s.currentExpertJobMutationContext(session)
	if err != nil {
		return currentExpertJobCompoundResult{}, err
	}
	var result currentExpertJobCompoundResult
	err = owner.Compound(ctx, dnfexpertjob.Command{AccountID: accountID, CharacterID: characterID, UpdatedAt: s.gameplayNow(), Project: func(assets *dnfexpertjob.Assets) (dnfexpertjob.Changes, error) {
		jobType, experience, err := currentExpertJobCharacterState(assets.Character)
		if err != nil {
			return dnfexpertjob.Changes{}, err
		}
		if request.CardSlot >= 0 {
			if jobType != dnfexpertjob.EnchanterType || request.Count <= 0 || request.Count > math.MaxUint16 {
				return dnfexpertjob.Changes{}, dnfexpertjob.ErrRecipeUnavailable
			}
			cardKey := currentCeraShopInventorySlotKey(dnfrepo.MainInventoryListType, request.CardSlot)
			card, found := assets.Inventory.Slots[cardKey]
			upgradeCount, validUpgrade := dnfrepo.MonsterCardUpgradeCount(card)
			if !found || card.ItemID <= 0 || card.Count < int64(request.Count) || currentNPCShopItemLocked(card) || !validUpgrade {
				return dnfexpertjob.Changes{}, dnfexpertjob.ErrRecipeUnavailable
			}
			plan, planErr := jobCatalog.PlanEnchanterBeads(experience, request.RecipeItemID, card.ItemID, request.Count, rand.IntN)
			if planErr != nil {
				return dnfexpertjob.Changes{}, planErr
			}
			card.Count -= int64(request.Count)
			if card.Count == 0 {
				delete(assets.Inventory.Slots, cardKey)
			} else {
				entry := currentItemListEntryFromStack(dnfrepo.MainInventoryListType, request.CardSlot, card)
				card.RawEntry = append([]byte(nil), entry.data[:]...)
				assets.Inventory.Slots[cardKey] = card
			}
			accountDirty, consumeErr := s.consumeCurrentRecipeMaterials(assets, plan.Materials, 0)
			if consumeErr != nil {
				return dnfexpertjob.Changes{}, consumeErr
			}
			for _, reward := range plan.Rewards {
				if reward.ItemID <= 0 || reward.ItemID > math.MaxUint32 || reward.Count <= 0 || reward.Count > math.MaxUint32 {
					return dnfexpertjob.Changes{}, dnfexpertjob.ErrRecipeUnavailable
				}
				definition, resolveErr := items.ResolveItem(uint32(reward.ItemID))
				if resolveErr != nil {
					return dnfexpertjob.Changes{}, resolveErr
				}
				if err := grantCurrentExpertJobBeads(assets.Inventory, definition, uint32(reward.Count), upgradeCount, s.gameplayNow()); err != nil {
					return dnfexpertjob.Changes{}, err
				}
			}
			if assets.Character.Stats == nil {
				assets.Character.Stats = make(map[string]int64)
			}
			assets.Character.Stats["expert_job_exp"] = plan.FinalExperience
			result = currentExpertJobCompoundResult{Plan: plan, JobType: jobType}
			return dnfexpertjob.Changes{Character: plan.ExperienceGain != 0, Inventory: true, AccountInventory: accountDirty}, nil
		}
		learned := assets.Character.Stats[currentExpertJobRecipeStatKey(jobType, request.RecipeItemID)] != 0
		plan, err := jobCatalog.PlanCompoundWithLearned(jobType, experience, request.RecipeItemID, request.Count, learned, rand.IntN)
		if err != nil {
			return dnfexpertjob.Changes{}, err
		}
		accountDirty, err := s.consumeCurrentRecipeMaterials(assets, plan.Materials, plan.GoldCost)
		if err != nil {
			return dnfexpertjob.Changes{}, err
		}
		for _, reward := range plan.Rewards {
			if reward.ItemID <= 0 || reward.ItemID > math.MaxUint32 || reward.Count <= 0 || reward.Count > math.MaxUint32 {
				return dnfexpertjob.Changes{}, dnfexpertjob.ErrRecipeUnavailable
			}
			definition, resolveErr := items.ResolveItem(uint32(reward.ItemID))
			if resolveErr != nil || definition.Kind != dungeonDropItemStackable {
				return dnfexpertjob.Changes{}, dnfexpertjob.ErrRecipeUnavailable
			}
			if _, grantErr := grantCurrentCeraShopProduct(assets.Inventory, definition, uint32(reward.Count)); grantErr != nil {
				return dnfexpertjob.Changes{}, grantErr
			}
		}
		if assets.Character.Stats == nil {
			assets.Character.Stats = make(map[string]int64)
		}
		assets.Character.Stats["expert_job_exp"] = plan.FinalExperience
		result = currentExpertJobCompoundResult{Plan: plan, JobType: jobType}
		// 合成手续费现在扣在 `Character.Stats["gold"]` 上（默认档），所以只要
		// GoldCost>0 就必须把 Character 一起标脏，否则这笔记账不会落库。
		// 回退档（inventory_wallet）下多标一次 Character 只是把同一份 stats 原样
		// 写回，无副作用。
		return dnfexpertjob.Changes{Character: plan.ExperienceGain != 0 || plan.GoldCost > 0, Inventory: true, AccountInventory: accountDirty}, nil
	}})
	return result, err
}

func (s *Service) commitCurrentExpertJobExtraction(ctx context.Context, session *gameSession, request currentExpertJobExtractionRequest) (currentExpertJobExtractionResult, error) {
	jobCatalog, items, owner, accountID, characterID, err := s.currentExpertJobMutationContext(session)
	if err != nil {
		return currentExpertJobExtractionResult{}, err
	}
	var result currentExpertJobExtractionResult
	err = owner.Extract(ctx, dnfexpertjob.Command{AccountID: accountID, CharacterID: characterID, UpdatedAt: s.gameplayNow(), Project: func(assets *dnfexpertjob.Assets) (dnfexpertjob.Changes, error) {
		var changes dnfexpertjob.Changes
		var projectErr error
		result, changes, projectErr = projectCurrentExpertJobExtraction(assets, jobCatalog, items, request)
		return changes, projectErr
	}})
	return result, err
}

// 单件和连续请求共用原提取规则；调用者负责事务，产物与经验按请求顺序累加。
func projectCurrentExpertJobExtraction(assets *dnfexpertjob.Assets, jobCatalog *dnfexpertjob.Catalog, items *pvfDungeonDropCatalog, request currentExpertJobExtractionRequest) (currentExpertJobExtractionResult, dnfexpertjob.Changes, error) {
	var result currentExpertJobExtractionResult
	jobType, experience, err := currentExpertJobCharacterState(assets.Character)
	if err != nil || jobType != request.ExtractorType {
		return result, dnfexpertjob.Changes{}, dnfexpertjob.ErrJobUnsupported
	}
	extractor, extractorFound := assets.Inventory.Slots[currentCeraShopInventorySlotKey(dnfrepo.MainInventoryListType, request.ExtractorSlot)]
	targetKey := currentCeraShopInventorySlotKey(request.TargetList, request.TargetSlot)
	target, targetFound := assets.Inventory.Slots[targetKey]
	if !extractorFound || extractor.ItemID <= 0 || currentNPCShopItemLocked(extractor) || !targetFound || target.ItemID <= 0 || target.ItemID > math.MaxUint32 || target.Count != 1 || currentNPCShopItemLocked(target) || dnfrepo.IsSortLocked(target) {
		return result, dnfexpertjob.Changes{}, dnfexpertjob.ErrExtractionInvalid
	}
	if currentAikenSupportTitleDisjointForbidden(target.ItemID) {
		return result, dnfexpertjob.Changes{}, dnfexpertjob.ErrExtractionInvalid
	}
	metadata, err := jobCatalog.Equipment(target.ItemID)
	if err != nil {
		return result, dnfexpertjob.Changes{}, err
	}
	if metadata.DisjointForbidden || metadata.AttachType == "trade delete" {
		return result, dnfexpertjob.Changes{}, dnfexpertjob.ErrExtractionInvalid
	}
	metadata.State = currentExtractorEquipmentState(target)
	plan, err := jobCatalog.PlanExtraction(jobType, experience, extractor.ItemID, metadata, rand.IntN)
	if err != nil {
		return result, dnfexpertjob.Changes{}, err
	}
	delete(assets.Inventory.Slots, targetKey)
	rewards := make([]currentDisjointReward, 0, len(plan.Materials))
	for _, reward := range plan.Materials {
		if reward.ItemID <= 0 || reward.ItemID > math.MaxUint32 || reward.Count <= 0 || reward.Count > math.MaxUint32 {
			return result, dnfexpertjob.Changes{}, dnfexpertjob.ErrExtractionInvalid
		}
		currentDisjointMergeReward(&rewards, currentDisjointReward{ItemID: uint32(reward.ItemID), Count: uint32(reward.Count)})
	}
	rows, accountDirty, grantErr := currentGrantDisjointRewards(assets.Inventory, assets.AccountInventory, items, rewards)
	if grantErr != nil {
		return result, dnfexpertjob.Changes{}, grantErr
	}
	for _, row := range rows {
		result.Materials = append(result.Materials, currentExpertJobExtractionMaterial{Slot: row.Slot, ItemID: row.ItemID, Count: row.Granted})
	}
	if assets.Character.Stats == nil {
		assets.Character.Stats = make(map[string]int64)
	}
	assets.Character.Stats["expert_job_exp"] = plan.FinalExperience
	result.JobType = jobType
	result.TargetList = request.TargetList
	result.TargetSlot = request.TargetSlot
	result.LevelChanged = plan.LevelChanged
	result.ExperienceGain = plan.ExperienceGain
	sort.Slice(result.Materials, func(i, j int) bool { return result.Materials[i].Slot < result.Materials[j].Slot })
	return result, dnfexpertjob.Changes{ExpertExperience: plan.ExperienceGain != 0, Inventory: true, AccountInventory: accountDirty}, nil
}

func (s *Service) currentExpertJobMutationContext(session *gameSession) (*dnfexpertjob.Catalog, *pvfDungeonDropCatalog, *dnfexpertjob.Owner, string, string, error) {
	if s == nil || session == nil || session.selectedCharacterID == 0 {
		return nil, nil, nil, "", "", dnfexpertjob.ErrOwnerUnavailable
	}
	jobCatalog, err := s.currentExpertJobCatalog()
	if err != nil {
		return nil, nil, nil, "", "", err
	}
	items, err := s.currentPVFItemCatalog()
	if err != nil {
		return nil, nil, nil, "", "", err
	}
	repositories, ok := s.repositoryGroup()
	if !ok {
		return nil, nil, nil, "", "", dnfexpertjob.ErrOwnerUnavailable
	}
	owner, err := dnfexpertjob.NewOwner(repositories)
	if err != nil {
		return nil, nil, nil, "", "", err
	}
	accountID := strings.TrimSpace(s.accountIDForSession(session))
	characterID := strconv.FormatUint(uint64(session.selectedCharacterID), 10)
	if accountID == "" {
		return nil, nil, nil, "", "", dnfexpertjob.ErrOwnerUnavailable
	}
	return jobCatalog, items, owner, accountID, characterID, nil
}

func currentExpertJobCharacterState(character *dnfrepo.CharacterRecord) (byte, int64, error) {
	if character == nil {
		return 0, 0, dnfexpertjob.ErrCharacterNotFound
	}
	rawJobType := character.Stats["expert_job_type"]
	if rawJobType < int64(dnfexpertjob.EnchanterType) || rawJobType > int64(dnfexpertjob.DollControllerType) {
		return 0, 0, dnfexpertjob.ErrJobUnsupported
	}
	jobType := byte(rawJobType)
	experience := character.Stats["expert_job_exp"]
	if experience < 0 {
		experience = 0
	}
	return jobType, experience, nil
}

// consumeCurrentExpertJobRecipe 消耗副职业合成配方的材料与金币（合成手续费）。
//
// 金币来源与分解机手续费同源：走 currentExpertJobWalletGold / SetWalletGold，
// 默认读 `Character.Stats["gold"]`（= `dnf_characters.gold`），可用
// DNFBRIDGE_EXPERT_JOB_GOLD_SOURCE=inventory_wallet 一键回退到改动前的背包伪槽读法。
// 改动前这里直接读 `inventory.Slots["0:0"]`：在香港那种"金币只在 gold 列、背包里
// 没有 0:0 行"的部署上，任何 `GoldCost > 0` 的配方都会被判成
// errCurrentExpertJobInsufficientMaterials（→ 失败码 21 → 客户端「金币不足」），
// 与分解机那条是**同一个缺陷的第二处现场**。见 expert_job_gold_source.go 文件头。
func (s *Service) consumeCurrentExpertJobRecipe(character *dnfrepo.CharacterRecord, inventory *dnfrepo.InventoryRecord, materials []dnfexpertjob.RecipeEntry, gold int64) error {
	if inventory == nil {
		return dnfexpertjob.ErrInventoryNotFound
	}
	required := make(map[int64]int64, len(materials))
	for _, material := range materials {
		if material.ItemID <= 0 || material.Count <= 0 || required[material.ItemID] > math.MaxInt64-material.Count {
			return dnfexpertjob.ErrRecipeUnavailable
		}
		required[material.ItemID] += material.Count
	}
	if gold < 0 {
		return dnfexpertjob.ErrRecipeUnavailable
	}
	walletGold := int64(0)
	if gold > 0 {
		readGold, goldErr := s.currentExpertJobWalletGold(character, inventory)
		// 回退档里"读不到钱包槽"回的 ErrInsufficientGold 也在这里归一到
		// errCurrentExpertJobInsufficientMaterials：改动前这一支就是
		// `!found ⇒ 材料不足`，对外码值（21）必须逐字节不变。
		if goldErr != nil || readGold < gold {
			return errCurrentExpertJobInsufficientMaterials
		}
		walletGold = readGold
	}
	type candidate struct {
		key  string
		slot int16
	}
	candidates := make(map[int64][]candidate, len(required))
	available := make(map[int64]int64, len(required))
	for key, stack := range inventory.Slots {
		listType, slot, ok := parseSceneInventorySlotKey(key)
		if !ok || listType != dnfrepo.MainInventoryListType || slot <= 0 || stack.Count <= 0 || currentNPCShopItemLocked(stack) {
			continue
		}
		if _, needed := required[stack.ItemID]; !needed {
			continue
		}
		available[stack.ItemID] += stack.Count
		candidates[stack.ItemID] = append(candidates[stack.ItemID], candidate{key, slot})
	}
	for itemID, count := range required {
		if available[itemID] < count {
			return errCurrentExpertJobInsufficientMaterials
		}
	}
	for itemID, count := range required {
		sort.Slice(candidates[itemID], func(i, j int) bool { return candidates[itemID][i].slot < candidates[itemID][j].slot })
		remaining := count
		for _, candidate := range candidates[itemID] {
			stack := inventory.Slots[candidate.key]
			consumed := min(remaining, stack.Count)
			stack.Count -= consumed
			remaining -= consumed
			if stack.Count == 0 {
				delete(inventory.Slots, candidate.key)
			} else {
				entry := currentItemListEntryFromStack(dnfrepo.MainInventoryListType, candidate.slot, stack)
				stack.RawEntry = append([]byte(nil), entry.data[:]...)
				inventory.Slots[candidate.key] = stack
			}
			if remaining == 0 {
				break
			}
		}
	}
	if gold > 0 {
		s.currentExpertJobSetWalletGold(character, inventory, walletGold-gold)
	}
	return nil
}

func currentEquipmentAmplifyState(stack dnfrepo.ItemStack) (ampType byte, ampLevel int) {
	return dnfinventory.AmplifyTypeOfStack(stack), int(dnfinventory.UpgradeLevelOfStack(stack))
}

func currentDisjointAmplifyState(ampType byte) dnfexpertjob.AmplifyState {
	switch {
	case ampType&dnfinventory.UnidentifiedAmplifyFlag != 0:
		return dnfexpertjob.AmplifyUnidentified
	case ampType >= 1 && ampType <= 4:
		return dnfexpertjob.AmplifyPurified
	}
	return dnfexpertjob.AmplifyNone
}

func currentExpertJobEquipmentState(stack dnfrepo.ItemStack) int {
	kind, _ := currentEquipmentAmplifyState(stack)
	if currentDisjointAmplifyState(kind) != dnfexpertjob.AmplifyNone {
		return 1
	}
	if sceneInventoryExtraUint32(stack.Extra, "chronicle_option_count", "chronicle_count") > 0 {
		return 2
	}
	return 0
}

// Extractors use their own EXJ state keys, independent of the disjointer gate.
func currentExtractorEquipmentState(stack dnfrepo.ItemStack) int {
	if sceneInventoryExtraUint32(stack.Extra, "chronicle_option_count", "chronicle_count") > 0 {
		return 2
	}
	if sceneInventoryExtraByte(stack.Extra, "amplify_type", "amplification_type", "byte_13", "value_13", "value_c")&0x80 != 0 {
		return 1
	}
	return 0
}

func currentExpertJobEnchantUpgradeCount(stack dnfrepo.ItemStack) byte {
	if value := sceneInventoryExtraByte(stack.Extra, "byte_12", "value_12", "enchant_upgrade_count"); value != 0 {
		return value
	}
	if len(stack.RawEntry) > 0x12 {
		return stack.RawEntry[0x12]
	}
	return 0
}

func currentExpertJobSetEnchantUpgradeCount(stack *dnfrepo.ItemStack, value byte) {
	if stack == nil {
		return
	}
	if stack.Extra == nil {
		stack.Extra = make(map[string]string, 2)
	}
	stack.Extra["byte_12"] = strconv.Itoa(int(value))
	stack.Extra["enchant_upgrade_count"] = strconv.Itoa(int(value))
	if len(stack.RawEntry) == currentItemListEntryWireSize {
		stack.RawEntry = append([]byte(nil), stack.RawEntry...)
		stack.RawEntry[0x12] = value
	}
}

var errCurrentExpertJobInsufficientMaterials = errors.New("expert job materials are insufficient")

func currentExpertJobCompoundError(err error) byte {
	switch {
	case errors.Is(err, errCurrentExpertJobInsufficientMaterials):
		return 21
	case errors.Is(err, dnfexpertjob.ErrLevelTooLow):
		return 14
	case errors.Is(err, errDungeonPickupInventoryFull), errors.Is(err, errCurrentDisjointRewardInvalid):
		return 4
	default:
		return 19
	}
}

func currentExpertJobExtractionError(err error) byte {
	switch {
	case errors.Is(err, errDungeonPickupInventoryFull), errors.Is(err, errCurrentDisjointRewardInvalid):
		return 4
	case errors.Is(err, dnfexpertjob.ErrExtractorInvalid), errors.Is(err, dnfexpertjob.ErrExtractionInvalid):
		return 13
	default:
		return 19
	}
}

func buildCurrentExpertJobCompoundSuccessBody(plan dnfexpertjob.CompoundPlan) []byte {
	w := packetWriter{}
	w.writeByte(1)
	w.writeByte(byte(len(plan.AttemptedOutputs)))
	for _, output := range plan.AttemptedOutputs {
		w.writeUint32(uint32(output.ItemID))
		w.writeUint32(uint32(output.Count))
	}
	w.writeUint32(uint32(plan.SuccessCount))
	w.writeUint32(uint32(plan.FailureCount))
	w.writeByte(0)
	return w.bytes()
}

func buildCurrentExpertJobExtractionSuccessBody(result currentExpertJobExtractionResult) []byte {
	w := packetWriter{}
	w.writeByte(1)
	w.writeByte(result.TargetList)
	w.writeUint16(uint16(result.TargetSlot))
	w.writeByte(byte(len(result.Materials)))
	for _, material := range result.Materials {
		w.writeUint16(uint16(material.Slot))
		w.writeUint32(material.ItemID)
		w.writeUint32(material.Count)
	}
	return w.bytes()
}
