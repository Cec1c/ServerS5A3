package dnfbridge

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/inventory"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// The matching EXE maps [add mileage] to token 0x2b9f (VA 0x3ad7a1f), then
// action 0x48 = 72 (VA 0x3ada380). Its op515 success ACK reader (VA 0x24f3580)
// reads only u16 slot, u8 list, u32 action with no extra payload bytes.
const currentMileageItemAction uint32 = 72

func parseCurrentMileageItem(doc *dnfpvf.Document, def *dungeonDropItemDefinition) error {
	if !strings.EqualFold(def.ActionType, "[add mileage]") {
		return nil
	}
	action, _ := doc.Section("action type")
	places := doc.Texts("action usable place")
	packet, _ := doc.Int("use action packet")
	minimum, _ := doc.Int("minimum level")
	if normalizeDungeonDropStackableType(def.StackableType) != "[waste]" ||
		len(action) != 2 || action[1].Kind != dnfpvf.TokenInt ||
		action[1].Int <= 0 || action[1].Int > math.MaxUint32 ||
		packet != 1 || minimum < 0 {
		return fmt.Errorf("incomplete mileage item action/amount/packet contract")
	}
	allowVillage := false
	allowSeria := false
	if len(places) == 0 {
		allowVillage = true
		allowSeria = true
	} else {
		for _, place := range places {
			switch strings.ToLower(strings.TrimSpace(place)) {
			case "[village]":
				allowVillage = true
			case "[seria room]":
				allowSeria = true
			}
		}
	}
	if !allowVillage && !allowSeria {
		return fmt.Errorf("mileage item has no supported usable place")
	}
	def.MileageItem = &inventory.MileageItemDefinition{
		ItemID:         int64(def.ItemID),
		PVFPath:        def.PVFPath,
		Amount:         uint32(action[1].Int),
		MinimumLevel:   minimum,
		AllowVillage:   allowVillage,
		AllowSeriaRoom: allowSeria,
	}
	return nil
}

func (s *Service) handleCurrentMileageItem(session *gameSession, body []byte) (bool, error) {
	if len(body) < 11 || binary.LittleEndian.Uint32(body[7:11]) != currentMileageItemAction {
		return false, nil
	}
	op := uint16(dnfenum.CmdPacketUseStackableAction)
	reject := func(reason any) (bool, error) {
		s.logGameEvent(session, "game-mileage-item-rejected", "reason", reason)
		return true, s.sendGameUpperRawClass(session, op, buildCurrentMileageItemFailure(body, 17), 1)
	}
	if len(body) != 19 || body[2] != dnfrepo.MainInventoryListType ||
		binary.LittleEndian.Uint32(body[3:7]) != 0 ||
		binary.LittleEndian.Uint32(body[11:15]) != 0 ||
		binary.LittleEndian.Uint32(body[15:19]) != 0 {
		return reject("invalid_action_envelope")
	}
	slot := int16(binary.LittleEndian.Uint16(body))
	identity, bound := s.boundGameSessionCharacterSnapshot(session)
	if !bound || identity.generation == 0 || slot < 0 {
		return reject("unbound_character_or_slot")
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.Inventory == nil || repos.Account == nil {
		return reject("repository_unavailable")
	}
	accountID := s.accountIDForSession(session)
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	reservation, err := s.reserveCurrentCharacterAssets(ctx, identity, accountID)
	if err != nil {
		return reject(err)
	}
	defer s.releaseCurrentCharacterAssets(reservation)
	if !session.townMu.TryLock() {
		return reject("town_transition_in_progress")
	}
	result, itemID, amount, err := func() (inventory.MileageItemResult, uint32, uint32, error) {
		defer session.townMu.Unlock()
		characterID := strconv.FormatUint(uint64(identity.character), 10)
		record, found, err := repos.Inventory.Load(ctx, characterID)
		if err != nil {
			return inventory.MileageItemResult{}, 0, 0, err
		}
		stack, exists := record.Slots["0:"+strconv.Itoa(int(slot))]
		if !found || !exists || stack.Count <= 0 || stack.ItemID <= 0 || stack.ItemID > math.MaxUint32 {
			return inventory.MileageItemResult{}, 0, 0, inventory.ErrMileageItem
		}
		catalog, err := s.currentPVFItemCatalog()
		if err != nil {
			return inventory.MileageItemResult{}, 0, 0, err
		}
		def, err := catalog.ResolveItem(uint32(stack.ItemID))
		if err != nil {
			return inventory.MileageItemResult{}, 0, 0, err
		}
		if def.MileageItem == nil {
			return inventory.MileageItemResult{}, 0, 0, inventory.ErrMileageItem
		}
		mileageDef := *def.MileageItem
		revalidate := func() bool {
			if !s.boundGameSessionCharacterCurrent(identity) ||
				session.townSceneReadyCharacterID != identity.character ||
				!session.townPositionSnapshot.PositionValid {
				return false
			}
			if !session.dungeon.mu.TryLock() {
				return false
			}
			inDungeon := session.dungeon.runtime != nil
			session.dungeon.mu.Unlock()
			if inDungeon {
				return false
			}
			area, areaFound := s.townArea(int64(session.townPositionSnapshot.TownID), int64(session.townPositionSnapshot.AreaID))
			if !areaFound || area.MapPath == "" {
				return false
			}
			if townMapPathLooksLikeSeria(area.MapPath) {
				return mileageDef.AllowSeriaRoom
			}
			return mileageDef.AllowVillage
		}
		if !revalidate() {
			return inventory.MileageItemResult{}, 0, 0, fmt.Errorf("mileage bag requires an allowed village or seria room scene")
		}
		itemOwner, err := inventory.NewOwner(repos)
		if err != nil {
			return inventory.MileageItemResult{}, 0, 0, err
		}
		res, err := itemOwner.UseMileageItem(ctx, inventory.MileageItemRequest{
			AccountID:   accountID,
			CharacterID: characterID,
			SlotIndex:   slot,
			Definition:  mileageDef,
			Revalidate:  revalidate,
		}, s.gameplayNow())
		if err != nil {
			return inventory.MileageItemResult{}, 0, 0, err
		}
		return res, uint32(stack.ItemID), mileageDef.Amount, nil
	}()
	if err != nil {
		return reject(err)
	}
	s.logGameEvent(session, "game-mileage-item-used",
		"character_id", identity.character,
		"item_id", itemID,
		"amount", amount,
		"balance", result.State.Balance,
		"remaining", result.Remaining,
	)
	if err := s.sendGameUpperRawClass(session, op, buildCurrentMileageItemAck(slot), 1); err != nil {
		return true, err
	}
	if err := s.sendSelectedIncrementalItemSlotRefreshes(session, "mileage_item_after_ack", []alignedcmd.ItemSlotRefresh{{ListType: 0, SlotIndex: slot}}); err != nil {
		return true, err
	}
	return true, s.sendGameUpperRawClass(session, currentMileageStateMsgID, buildCurrentMileageStateBody(result.State), 0)
}

func buildCurrentMileageItemAck(slot int16) []byte {
	return inventory.BuildStackableActionAck(slot, dnfrepo.MainInventoryListType, currentMileageItemAction)
}

func buildCurrentMileageItemFailure(request []byte, code byte) []byte {
	return inventory.BuildStackableActionFailure(int16(binary.LittleEndian.Uint16(request)), request[2], byte(currentMileageItemAction), code)
}
