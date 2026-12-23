package dnfbridge

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/inventory"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

const currentPermanentWeaponAction uint32 = 88
const currentPermanentArmorAction uint32 = 135
const currentNPCFavorItemAction uint32 = 159

func eventItemGameplayModule() gameplayModuleDefinition {
	op := uint16(dnfenum.CmdPacketUpgradeInventory)
	handler := func(s *Service, p *gameSession, body []byte) error { return s.handleCurrentEventItem(p, op, body) }
	return gameplayModuleDefinition{Name: "event-container-item", LegacyHandlers: map[uint16]gameplayHandler{op: func(s *Service, p *gameSession, r gameplayRequest) error { return handler(s, p, r.Body) }}, UpperHandlers: map[uint16]gameplayHandler{op: defaultClassGameplayHandler("event-item-class-rejected", "op430_requires_class1", handler)}, LegacyNormalizers: map[uint16]gameplayLegacyNormalizer{op: func(b []byte) []byte { return stripLegacyTransportTrailer(b, 2) }}}
}

// Matching native writers: op430=u16 slot; permanent equipment actions' two u32 arguments are
// target list and slot. They are not reserved zeros as in the quest coupons.
func parseCurrentEventItemRequest(op uint16, body []byte) (inventory.EventItemKind, int16, int16, error) {
	if op == 515 && len(body) == 19 && body[2] == 0 && binary.LittleEndian.Uint16(body) <= math.MaxInt16 && binary.LittleEndian.Uint32(body[3:7]) == 0 && binary.LittleEndian.Uint32(body[7:11]) == currentNPCFavorItemAction && binary.LittleEndian.Uint32(body[11:15]) != 0 && binary.LittleEndian.Uint32(body[15:]) == 0 {
		return inventory.EventNPCFavor, int16(binary.LittleEndian.Uint16(body)), 0, nil
	}
	if (op == 430 || op == 160) && len(body) == 2 && binary.LittleEndian.Uint16(body) <= math.MaxInt16 {
		kind := inventory.EventInventoryExpansion
		if op == 160 {
			kind = inventory.EventSilverCargo
		}
		return kind, int16(binary.LittleEndian.Uint16(body)), 0, nil
	}
	if op == 515 && len(body) == 19 && body[2] == 0 && binary.LittleEndian.Uint32(body[3:7]) == 0 && binary.LittleEndian.Uint32(body[11:15]) == 0 {
		src, dst := binary.LittleEndian.Uint16(body), binary.LittleEndian.Uint32(body[15:])
		if src > math.MaxInt16 || dst > math.MaxInt16 {
			return 0, 0, 0, inventory.ErrEventItem
		}
		switch binary.LittleEndian.Uint32(body[7:11]) {
		case currentPermanentWeaponAction:
			return inventory.EventPermanentWeapon, int16(src), int16(dst), nil
		case currentPermanentArmorAction:
			return inventory.EventPermanentArmor, int16(src), int16(dst), nil
		}
	}
	return 0, 0, 0, inventory.ErrEventItem
}

// Compatibility entry for the aligned fallback: it claims the growth weapon
// (88) and the limited armor period change (135) on op515.
func (s *Service) handleCurrentPermanentEquipment(session *gameSession, body []byte) (bool, error) {
	if len(body) < 11 {
		return false, nil
	}
	switch binary.LittleEndian.Uint32(body[7:11]) {
	case currentPermanentWeaponAction, currentPermanentArmorAction:
		return true, s.handleCurrentEventItem(session, 515, body)
	}
	return false, nil
}

func (s *Service) handleCurrentNPCFavorItem(session *gameSession, body []byte) (bool, error) {
	if len(body) < 11 || binary.LittleEndian.Uint32(body[7:11]) != currentNPCFavorItemAction {
		return false, nil
	}
	return true, s.handleCurrentEventItem(session, 515, body)
}

func (s *Service) handleCurrentEventItem(p *gameSession, op uint16, body []byte) error {
	if op == uint16(dnfenum.CmdPacketUpgradeInventory) {
		// The registered event module runs before the aligned fallback. Route
		// every inventory ticket through the same PVF/transaction/ACK owner.
		_, err := s.handleCurrentContainerUpgradeTicket(p, 1, op, body)
		return err
	}
	kind, slot, targetSlot, err := parseCurrentEventItemRequest(op, body)
	var action uint32
	if op == 515 && len(body) >= 11 {
		action = binary.LittleEndian.Uint32(body[7:11])
	}
	reject := func(reason any) error {
		s.logGameEvent(p, "game-event-item-rejected", "opcode", op, "action", action, "reason", reason)
		if action == currentPermanentArmorAction {
			s.logInfo("dnfbridge armor exchange rejected", "action", action, "source_slot", slot, "target_slot", targetSlot, "body_len", len(body))
		}
		if op == 515 && len(body) >= 3 {
			return s.sendGameUpperRawClass(p, op, inventory.BuildStackableActionFailure(int16(binary.LittleEndian.Uint16(body)), body[2], byte(action), 17), 1)
		}
		return s.sendGameUpperFailure(p, op, 17)
	}
	if err != nil {
		return reject(err)
	}
	identity, bound := s.boundGameSessionCharacterSnapshot(p)
	if !bound || identity.generation == 0 {
		return reject("unbound_character")
	}
	g, ok := s.repositoryGroup()
	if !ok || g.CeraShopAssets == nil {
		return reject("asset_transaction_unavailable")
	}
	catalog, err := s.currentPVFItemCatalog()
	if err != nil {
		return reject(err)
	}
	ctx, cancel := s.currentGuildContext()
	defer cancel()
	release, err := s.reserveCurrentGuildParticipants(ctx, []boundGameSessionCharacter{identity})
	if err != nil {
		return reject(err)
	}
	defer release()
	if !p.townMu.TryLock() {
		return reject("town_transition")
	}
	if !p.dungeon.mu.TryLock() {
		p.townMu.Unlock()
		return reject("dungeon_transition")
	}
	r, err := func() (inventory.EventItemResult, error) {
		defer p.dungeon.mu.Unlock()
		defer p.townMu.Unlock()
		area, found := s.townArea(int64(p.townPositionSnapshot.TownID), int64(p.townPositionSnapshot.AreaID))
		if !found || area.MapPath == "" || !p.townPositionSnapshot.PositionValid || p.townSceneReadyCharacterID != identity.character || p.dungeon.runtime != nil {
			return inventory.EventItemResult{}, fmt.Errorf("event item requires village or Seria room")
		}
		place := "[village]"
		if townMapPathLooksLikeSeria(area.MapPath) {
			place = "[seria room]"
		}
		now := s.gameplayNow()
		return inventory.ApplyEventItem(ctx, g, inventory.EventItemRequest{AccountID: s.accountIDForSession(p), CharacterID: strconv.Itoa(int(identity.character)), SourceSlot: slot, TargetSlot: targetSlot, Kind: kind, Revalidate: func() bool { return s.boundGameSessionCharacterCurrent(identity) && p.dungeon.runtime == nil }, Resolve: func(_ repo.CharacterRecord, source, target repo.ItemStack) (inventory.EventItemPolicy, repo.ItemStack, repo.ItemStack, error) {
			if kind == inventory.EventNPCFavor {
				return currentNPCFavorItemPolicy(catalog, source, binary.LittleEndian.Uint32(body[11:15]), now, place)
			}
			return currentEventItemPolicy(catalog, kind, source, target, now, place)
		}}, now)
	}()
	if err != nil {
		return reject(err)
	}
	s.logGameEvent(p, "game-event-item-committed", "opcode", op, "action", action, "source_item", r.SourceItemID, "source_slot", slot, "remaining", r.Remaining, "target_item", r.Target.ItemID, "target_slot", targetSlot, "main_expansion", r.MainExpansion, "cargo_slots", r.CargoSlots)
	if kind == inventory.EventPermanentArmor {
		s.logInfo("dnfbridge armor exchange committed", "action", action, "source_item", r.SourceItemID, "target_item", r.Target.ItemID, "remaining", r.Remaining)
	}
	switch kind {
	case inventory.EventNPCFavor:
		// The client resolves the source slot before dispatching action159.
		// Commit first, but write the ACK before removing that slot on screen.
		if err := s.sendGameUpperRawClass(p, op, inventory.BuildStackableActionAck(slot, 0, currentNPCFavorItemAction), 1); err != nil {
			return err
		}
		if err := s.sendCurrentNPCFavorState(p, r.Character); err != nil {
			return err
		}
	case inventory.EventPermanentWeapon, inventory.EventPermanentArmor:
		if err := s.sendGameUpperRawClass(p, op, inventory.BuildStackableActionAck(slot, 0, action), 1); err != nil {
			return err
		}
		var removed currentItemListEntry
		removed.patchCore(targetSlot, math.MaxUint32, 0)
		if err := s.sendGameUpperRawClass(p, 14, buildCurrentItemUpdateBody(0, []currentItemListEntry{removed}), 0); err != nil {
			return err
		}
	case inventory.EventSilverCargo:
		result := currentBoosterCommitResult{SourceItemID: uint32(r.SourceItemID), SourceSlot: slot, SourceRemaining: uint32(r.Remaining)}
		if err := s.sendGameUpperSuccess(p, op, buildCurrentBoosterSuccessBody(result)); err != nil {
			return err
		}
	case inventory.EventInventoryExpansion:
		// No dedicated op430 callback is registered in the matched client.
		// Capacity and source removal are carried by the authoritative op13.
	}
	if r.CargoSlots != 0 {
		if err := s.sendCurrentCeraShopCargoRefresh(ctx, p, currentCeraShopCommitResult{PersonalCargoSlotCount: r.CargoSlots}); err != nil {
			return err
		}
	}
	if r.MainExpansion != 0 {
		b, _, _, ok := s.buildCurrentItemListBodyForSession(ctx, p, 0)
		if !ok {
			return errCurrentBoosterOwnerUnavailable
		}
		return s.sendCurrentSceneItemList(p, 13, b)
	}
	slots := []alignedcmd.ItemSlotRefresh{{ListType: 0, SlotIndex: slot}}
	if kind == inventory.EventPermanentWeapon || kind == inventory.EventPermanentArmor {
		slots = append(slots, alignedcmd.ItemSlotRefresh{ListType: 0, SlotIndex: targetSlot})
	}
	return s.sendSelectedIncrementalItemSlotRefreshes(p, "event_item", slots)
}
