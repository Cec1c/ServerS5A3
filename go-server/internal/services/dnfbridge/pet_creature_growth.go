package dnfbridge

// 机械宠物「迷你战争领主」型号升级（op515 / CmdPacketUseStackableAction，
// ActionIndex=106）。服务端原先没有 [creature growth] 分支，请求落到
// ownerBlockedResult 静默丢弃，客户端表现「点升级没反应、矿石不消耗、宠物不变」。
//
// wire 判据（193 现场 + S4A21 1.7 反编译，逐字节一致）：
//   cmd=1, type=515, body 19 字节
//   body[0:2] source slot (Main 背包矿石), body[2] listType=0
//   body[3:7] instance=0, body[7:11]=106 (action)
//   body[11:15] petSlot（Pet 栏 7:x 的槽号）, body[15:19] branchChoice
//
// 业务规则全部来自运行时 PVF + pet 包的型号链推导，不硬编码 item id。

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfinventory "longheng.io/server/internal/modules/dnf/inventory"
	dnfpet "longheng.io/server/internal/modules/dnf/pet"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// creatureGrowthActionIndex 是客户端按 [creature growth] 硬编码的 op515 action 号。
const creatureGrowthActionIndex uint32 = 106

// creatureGrowthReject 把玩家可见文案和底层原因分开：玩家看到中文提示，日志保留细节。
type creatureGrowthReject struct {
	player string
	cause  error
}

func (e *creatureGrowthReject) Error() string {
	if e.cause != nil {
		return e.player + ": " + e.cause.Error()
	}
	return e.player
}

func (e *creatureGrowthReject) Unwrap() error { return e.cause }

func rejectGrowth(player string, detail error) error {
	return &creatureGrowthReject{player: player, cause: detail}
}

// sendCreatureGrowthNotice 走 town_quest_text 同款 NOTI12 系统文字，
// 让"升级成功/失败原因"直接显示在客户端聊天区（GB18030 本地码页）。
func (s *Service) sendCreatureGrowthNotice(p *gameSession, message string) {
	if p == nil || message == "" {
		return
	}
	encoded, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(message))
	if err != nil {
		return
	}
	if err := s.sendGameUpperRawClass(p, currentAreaChatNotifyOpcode, buildBroadcastSystemNoticeBody(encoded), 0); err != nil {
		s.logGameEvent(p, "game-pet-creature-growth-notice-deferred", "reason", err.Error())
	}
}

func creatureGrowthFailure(s *Service, p *gameSession, slot int16, list byte, code byte, cause error) (bool, error) {
	message := "宠物升级失败，请检查矿石数量与宠物位置。"
	var reject *creatureGrowthReject
	if errors.As(cause, &reject) && reject.player != "" {
		message = reject.player
	}
	s.sendCreatureGrowthNotice(p, message)
	op := uint16(dnfenum.CmdPacketUseStackableAction)
	return true, s.sendGameUpperRawClass(p, op,
		dnfinventory.BuildStackableActionFailure(slot, list, byte(creatureGrowthActionIndex), code), 1)
}

// handleCurrentCreatureGrowth 截获 op515 action106。非 106 请求原样放行。
func (s *Service) handleCurrentCreatureGrowth(p *gameSession, body []byte) (bool, error) {
	if p == nil || len(body) != 19 || binary.LittleEndian.Uint32(body[7:11]) != creatureGrowthActionIndex {
		return false, nil
	}
	sourceSlot := int16(binary.LittleEndian.Uint16(body[0:2]))
	listType := body[2]
	petSlot := int16(binary.LittleEndian.Uint32(body[11:15]))
	branchChoice := int(binary.LittleEndian.Uint32(body[15:19]))
	if sourceSlot < 0 || petSlot < 0 || branchChoice < 0 || branchChoice > 32 {
		return creatureGrowthFailure(s, p, sourceSlot, listType, 1, rejectGrowth("宠物升级失败：升级请求参数无效。", nil))
	}
	// 材料必须在 Main 背包；客户端不会从仓库升级。
	if listType != dnfrepo.MainInventoryListType {
		return creatureGrowthFailure(s, p, sourceSlot, listType, 1, rejectGrowth("宠物升级失败：请把矿石放在背包内再使用。", nil))
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()

	items, err := s.currentPVFItemCatalog()
	if err != nil {
		return creatureGrowthFailure(s, p, sourceSlot, listType, 1, rejectGrowth("宠物升级失败：道具数据暂不可用。", err))
	}
	petCatalog, err := s.currentPetPVFCatalog()
	if err != nil {
		return creatureGrowthFailure(s, p, sourceSlot, listType, 1, rejectGrowth("宠物升级失败：宠物数据暂不可用。", err))
	}
	chain, err := dnfpet.BuildCreatureGrowthChain(petCatalog)
	if err != nil {
		s.logGameEvent(p, "game-pet-creature-growth-unavailable", "reason", err.Error())
		return creatureGrowthFailure(s, p, sourceSlot, listType, 1, rejectGrowth("宠物升级失败：型号数据暂不可用。", err))
	}

	var result creatureGrowthCommitResult
	err = s.withCurrentCreatureGrowthSettlement(ctx, p, func(tx dnfrepo.Group, characterID string, bag *dnfrepo.InventoryRecord) error {
		materialKey := inventorySlotKey(listType, sourceSlot)
		material, found := bag.Slots[materialKey]
		if !found || material.ItemID <= 0 {
			return rejectGrowth("宠物升级失败：背包该位置没有矿石。", fmt.Errorf("material slot empty: %s", materialKey))
		}
		itemDefinition, resolveErr := items.ResolveItem(uint32(material.ItemID))
		if resolveErr != nil || itemDefinition.PVFPath == "" {
			return rejectGrowth("宠物升级失败：升级材料无效。", fmt.Errorf("material not in PVF: id=%d", material.ItemID))
		}
		text, readErr := items.source.ReadText(itemDefinition.PVFPath)
		if readErr != nil {
			return rejectGrowth("宠物升级失败：材料数据读取失败。", readErr)
		}
		doc, parseErr := dnfpvf.Parse(itemDefinition.PVFPath, text)
		if parseErr != nil {
			return rejectGrowth("宠物升级失败：材料数据解析失败。", parseErr)
		}
		mode, isGrowth := dnfpet.IsCreatureGrowthMaterialDocument(doc)
		if !isGrowth || mode != 0 {
			return rejectGrowth("宠物升级失败：该道具不是宠物升级材料。", fmt.Errorf("mode mismatch: id=%d mode=%d", material.ItemID, mode))
		}
		petKey := inventorySlotKey(dnfrepo.PetInventoryListType, petSlot)
		pet, found := bag.Slots[petKey]
		if !found || pet.ItemID <= 0 {
			return rejectGrowth("宠物升级失败：请先在宠物栏放入要升级的宠物。", fmt.Errorf("pet slot empty: %s", petKey))
		}
		next, ok := dnfpet.ResolveCreatureGrowthNext(chain, pet.ItemID, branchChoice, s.creatureGrowthRand())
		if !ok {
			return rejectGrowth("宠物升级失败：该宠物已是最高型号，或无可用升级路线。", fmt.Errorf("no next model: item=%d", pet.ItemID))
		}
		required := dnfpet.CreatureGrowthRequiredCount(next.Tier)
		if material.Count < int64(required) {
			return rejectGrowth(fmt.Sprintf("宠物升级失败：矿石不足，需要 %d 个，当前 %d 个。", required, material.Count),
				fmt.Errorf("insufficient material: have=%d need=%d", material.Count, required))
		}
		// 新型号的装备定义（取 pvf_path 用；同时确认 PVF 可解析该型号）。
		newDefinition, definitionErr := petCatalog.ResolveCreature(next.NextItemID)
		if definitionErr != nil || strings.TrimSpace(newDefinition.PVFPath) == "" {
			return rejectGrowth("宠物升级失败：新型号数据不可用。",
				fmt.Errorf("resolve next creature item=%d: %v", next.NextItemID, definitionErr))
		}
		// 同步 dnf_pet_entries 的 ItemID：否则 creaturestate.ReconcileInventory 会以
		// serial/pet_item/inventory_item 不一致拒绝该角色全部宠物操作（2026-12-17 193）。
		if syncErr := syncCreatureGrowthPetEntry(ctx, tx, characterID, pet, next.NextItemID); syncErr != nil {
			return rejectGrowth("宠物升级失败：宠物记录同步失败。", syncErr)
		}
		// 先换宠物再扣材料；任一步失败由事务整体回滚。
		updatedPet := pet
		updatedPet.ItemID = next.NextItemID
		updatedExtra := make(map[string]string, len(pet.Extra)+1)
		for key, value := range pet.Extra {
			updatedExtra[key] = value
		}
		updatedExtra["pvf_path"] = newDefinition.PVFPath
		updatedPet.Extra = updatedExtra
		bag.Slots[petKey] = updatedPet
		material.Count -= int64(required)
		bag.Slots[materialKey] = material
		result = creatureGrowthCommitResult{
			SourceSlot: sourceSlot, PetSlot: petSlot,
			MaterialItemID: material.ItemID, MaterialRemaining: material.Count,
			MaterialStack: material,
			PreviousItemID: pet.ItemID, NextItemID: next.NextItemID,
			PetStack: updatedPet,
			Required: required, Branch: next.BranchName,
		}
		return nil
	})
	if err != nil {
		s.logGameEvent(p, "game-pet-creature-growth-rejected",
			"source_slot", sourceSlot, "pet_slot", petSlot, "reason", err.Error())
		return creatureGrowthFailure(s, p, sourceSlot, listType, 1, err)
	}
	s.logGameEvent(p, "game-pet-creature-growth-committed",
		"source_slot", sourceSlot, "pet_slot", petSlot,
		"material_item", result.MaterialItemID, "consumed", result.Required,
		"remaining", result.MaterialRemaining,
		"from_item", result.PreviousItemID, "to_item", result.NextItemID,
		"branch", result.Branch)
	if err := s.sendGameUpperRawClass(p, uint16(dnfenum.CmdPacketUseStackableAction),
		dnfinventory.BuildStackableActionAck(sourceSlot, listType, creatureGrowthActionIndex), 1); err != nil {
		return true, err
	}
	// 成功提示：读取新宠物的 PVF 名称，给玩家可见的文字反馈。
	petName := "新宠物"
	if definition, nameErr := petCatalog.ResolveCreature(result.NextItemID); nameErr == nil && definition.Name != "" {
		petName = definition.Name
	}
	s.sendCreatureGrowthNotice(p, fmt.Sprintf("宠物升级成功：%s，消耗矿石 %d 个。", petName, result.Required))
	// 权威物品投影：材料剩余（Main）+ 新型号宠物（Pet），客户端据此刷新图标/属性。
	materialBody := buildCurrentItemUpdateBody(listType, []currentItemListEntry{
		currentItemListEntryFromStack(listType, sourceSlot, result.MaterialStack),
	})
	if err := s.sendCurrentSceneItemList(p, 14, materialBody); err != nil {
		return true, err
	}
	petBody := buildCurrentItemUpdateBody(dnfrepo.PetInventoryListType, []currentItemListEntry{
		currentItemListEntryFromStack(dnfrepo.PetInventoryListType, result.PetSlot, result.PetStack),
	})
	return true, s.sendCurrentSceneItemList(p, 14, petBody)
}

type creatureGrowthCommitResult struct {
	SourceSlot        int16
	PetSlot           int16
	MaterialItemID    int64
	MaterialRemaining int64
	MaterialStack     dnfrepo.ItemStack
	PreviousItemID    int64
	NextItemID        int64
	PetStack          dnfrepo.ItemStack
	Required          int
	Branch            string
}

// withCurrentCreatureGrowthSettlement 在角色资产事务内加载背包并交给 fn 修改。
func (s *Service) withCurrentCreatureGrowthSettlement(ctx context.Context, p *gameSession, fn func(tx dnfrepo.Group, characterID string, bag *dnfrepo.InventoryRecord) error) error {
	identity, bound := s.boundGameSessionCharacterSnapshot(p)
	if !bound || identity.generation == 0 {
		return fmt.Errorf("creature growth character unbound")
	}
	g, ok := s.repositoryGroup()
	if !ok || g.Inventory == nil || g.CharacterSettlement == nil {
		return fmt.Errorf("creature growth repository unavailable")
	}
	id := strconv.Itoa(int(identity.character))
	return g.CharacterSettlement.WithinCharacterSettlement(ctx, id, func(tx dnfrepo.Group) error {
		if tx.Inventory == nil {
			return fmt.Errorf("creature growth transaction inventory unavailable")
		}
		bag, found, err := tx.Inventory.Load(ctx, id)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("creature growth inventory not found: %s", id)
		}
		if err := fn(tx, id, &bag); err != nil {
			return err
		}
		return dnfrepo.SaveInventoryFields(ctx, tx.Inventory, bag, dnfrepo.InventoryFieldSlots)
	})
}

// creatureGrowthPetSerial 从背包宠物物品的 Extra 读取 creature serial，
// 口径与 creaturestate.stackSerial 一致。
func creatureGrowthPetSerial(extra map[string]string) (uint32, bool) {
	for _, key := range []string{"creature_serial_or_handle", "creature_serial", "pet_serial", "serial", "handle", "instance_value", "item_uid"} {
		value, err := strconv.ParseUint(strings.TrimSpace(extra[key]), 0, 32)
		if err == nil && value != 0 {
			return uint32(value), true
		}
	}
	return 0, false
}

// creatureGrowthPetEntryKey 在 pet_entries 里找 serial 对应的 key
// （与 creaturestate.petEntrySerial 同口径：先按 PetKey，再按 CreatureKey）。
func creatureGrowthPetEntryKey(entries map[string]dnfrepo.PetEntry, serial uint32) (string, bool) {
	direct := strconv.FormatUint(uint64(serial), 10)
	if _, ok := entries[direct]; ok {
		return direct, true
	}
	for key, entry := range entries {
		if entry.CreatureKey == serial {
			return key, true
		}
	}
	return "", false
}

// syncCreatureGrowthPetEntry 把背包宠物栏升级后的 item_id 同步到 dnf_pet_entries。
// 不做这一步，creaturestate.ReconcileInventory 会以 serial/pet_item/inventory_item
// 不一致拒绝该角色全部宠物操作（2026-12-17 193 现场）。
func syncCreatureGrowthPetEntry(ctx context.Context, tx dnfrepo.Group, characterID string, pet dnfrepo.ItemStack, nextItemID int64) error {
	if tx.Pet == nil {
		return fmt.Errorf("creature growth pet repository unavailable")
	}
	serial, ok := creatureGrowthPetSerial(pet.Extra)
	if !ok {
		return nil
	}
	record, found, err := tx.Pet.Load(ctx, characterID)
	if err != nil {
		return err
	}
	if !found || len(record.Entries) == 0 {
		return nil
	}
	key, matched := creatureGrowthPetEntryKey(record.Entries, serial)
	if !matched {
		return nil
	}
	entry := record.Entries[key]
	if entry.ItemID == nextItemID {
		return nil
	}
	entry.ItemID = nextItemID
	record.Entries[key] = entry
	record.CharacterID = characterID
	record.UpdatedAt = time.Now()
	return dnfrepo.SavePetFields(ctx, tx.Pet, record, dnfrepo.PetFieldEntries)
}

func (s *Service) creatureGrowthRand() *rand.Rand {
	return rand.New(rand.NewSource(time.Now().UnixNano()))
}
