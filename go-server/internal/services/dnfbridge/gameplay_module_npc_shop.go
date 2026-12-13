package dnfbridge

import (
	"context"
	"errors"
	"strconv"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfnpcshop "longheng.io/server/internal/modules/dnf/npcshop"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	"longheng.io/server/internal/modules/dnf/raidcurrency"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func npcShopGameplayModule() gameplayModuleDefinition {
	buyOpcode := uint16(dnfenum.CmdPacketBuyItem)
	purchaseCountOpcode := uint16(dnfenum.CmdPacketShopPurchaseCount)
	sellOpcode := uint16(dnfenum.CmdPacketSellItem)
	return gameplayModuleDefinition{
		Name: "npc-shop",
		LegacyHandlers: map[uint16]gameplayHandler{
			buyOpcode: func(service *Service, session *gameSession, request gameplayRequest) error {
				return service.handleCurrentNPCShopBuy(session, request.Body)
			},
			purchaseCountOpcode: func(service *Service, session *gameSession, request gameplayRequest) error {
				return service.handleCurrentNPCShopPurchaseCount(session, request.Body)
			},
			sellOpcode: func(service *Service, session *gameSession, request gameplayRequest) error {
				return service.handleCurrentNPCShopSell(session, request.Body)
			},
		},
		UpperHandlers: map[uint16]gameplayHandler{
			buyOpcode: func(service *Service, session *gameSession, request gameplayRequest) error {
				if !requireDefaultGameplayClassification(service, session, request, "game-npc-shop-buy-blocked", "current_exe_op21_command_class_mismatch") {
					return nil
				}
				return service.handleCurrentNPCShopBuy(session, request.Body)
			},
			purchaseCountOpcode: func(service *Service, session *gameSession, request gameplayRequest) error {
				if !requireDefaultGameplayClassification(service, session, request, "game-npc-shop-purchase-count-blocked", "current_exe_op715_command_class_mismatch") {
					return nil
				}
				return service.handleCurrentNPCShopPurchaseCount(session, request.Body)
			},
			sellOpcode: func(service *Service, session *gameSession, request gameplayRequest) error {
				if !requireDefaultGameplayClassification(service, session, request, "game-npc-shop-sell-blocked", "current_exe_op22_command_class_mismatch") {
					return nil
				}
				return service.handleCurrentNPCShopSell(session, request.Body)
			},
		},
		LegacyNormalizers: map[uint16]gameplayLegacyNormalizer{
			buyOpcode: func(body []byte) []byte {
				return stripLegacyTransportTrailer(body, currentNPCShopBuyRequestWireSize)
			},
			purchaseCountOpcode: func(body []byte) []byte {
				return stripLegacyTransportTrailer(body, currentNPCShopPurchaseCountRequestWireSize)
			},
			sellOpcode: func(body []byte) []byte {
				return stripLegacyTransportTrailer(body, currentNPCShopSellRequestWireSize)
			},
		},
	}
}

func (s *Service) handleCurrentNPCShopBuy(session *gameSession, body []byte) error {
	request, err := parseCurrentNPCShopBuyRequest(body)
	if err != nil {
		s.logGameEvent(session, "game-npc-shop-buy-rejected", "body_len", len(body), "reason", err)
		return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketBuyItem), currentNPCShopBuyErrorCode)
	}
	s.logAikenExchange(session, request, "aiken-exchange-request")
	shop, err := s.currentNPCShopCatalog()
	if err != nil {
		s.logAikenExchange(session, request, "aiken-exchange-rejected", "stage", "shop_catalog")
		s.logGameEvent(session, "game-npc-shop-buy-rejected", "item_id", request.ItemID, "count", request.Count, "reason", err)
		return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketBuyItem), currentNPCShopBuyErrorCode)
	}
	items, err := s.currentPVFItemCatalog()
	if err != nil {
		s.logAikenExchange(session, request, "aiken-exchange-rejected", "stage", "item_catalog")
		s.logGameEvent(session, "game-npc-shop-buy-rejected", "item_id", request.ItemID, "count", request.Count, "reason", err)
		return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketBuyItem), currentNPCShopBuyErrorCode)
	}
	rawRequest := request
	request, err = s.resolveCurrentNPCShopBuyContext(session, shop, request)
	if err != nil {
		s.logAikenExchange(session, rawRequest, "aiken-exchange-rejected", "stage", "shop_context")
		s.logCurrentNPCShopDiagnostic(session, uint16(dnfenum.CmdPacketBuyItem), "shop_context", rawRequest, 0, "context_or_shelf_unavailable")
		s.logGameEvent(session, "game-npc-shop-buy-rejected", "item_id", request.ItemID, "count", request.Count,
			"shop_context", request.ShopContext, "actor_context", request.ActorContext, "reason", err)
		return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketBuyItem), currentNPCShopContextErrorCode)
	}
	if request.ActorContext != rawRequest.ActorContext {
		s.logCurrentNPCShopDiagnostic(session, uint16(dnfenum.CmdPacketBuyItem), "context_resolved", rawRequest, request.ActorContext, "server_npc_context")
	}
	if request.ItemID == uint32(currentAikenSupportTitleOwnedID) {
		// Native itemshop 247 sends actor=0. Bind the title to Shua's
		// actual Aiken entrance scene (NPC 486) as well as its exact shelf.
		proof, sceneErr := s.currentNPCShopSceneProof(session, shop, 486)
		if sceneErr != nil || request.ShopContext != 247 || (request.ActorContext != 0 && request.ActorContext != 486) {
			s.logCurrentNPCShopDiagnostic(session, uint16(dnfenum.CmdPacketBuyItem), "title_context", rawRequest, request.ActorContext, "title_npc_scene_unavailable")
			s.logGameEvent(session, "game-npc-shop-buy-rejected", "item_id", request.ItemID,
				"shop_context", request.ShopContext, "actor_context", request.ActorContext, "reason", "Aiken title NPC scene unavailable")
			return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketBuyItem), currentNPCShopContextErrorCode)
		}
		request.contextProof = proof
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	result, err := s.commitCurrentNPCShopBuy(ctx, session, shop, items, request)
	if err != nil {
		s.logCurrentNPCShopDiagnostic(session, uint16(dnfenum.CmdPacketBuyItem), "transaction", rawRequest, request.ActorContext, currentNPCShopRejectionReason(err))
		s.logAikenExchange(session, request, "aiken-exchange-rejected", "stage", "transaction", "purchase_limit", errors.Is(err, dnfnpcshop.ErrPurchaseLimit))
		s.logGameEvent(session, "game-npc-shop-buy-rejected", "item_id", request.ItemID, "count", request.Count, "shop_context", request.ShopContext, "actor_context", request.ActorContext, "reason", err)
		if errors.Is(err, dnfnpcshop.ErrPurchaseLimit) {
			return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketBuyItem), currentNPCShopPurchaseLimitErrorCode)
		}
		if errors.Is(err, errCurrentNPCShopContextUnavailable) {
			return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketBuyItem), currentNPCShopContextErrorCode)
		}
		return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketBuyItem), currentNPCShopBuyErrorCode)
	}
	s.logAikenExchangeCommitted(session, request, result)
	if result.WeddingRoom != nil {
		// The purchase is already durable. A broken buyer socket must not
		// prevent the online spouse receiving the shared room inventory.
		defer func() {
			if err := s.publishCurrentWeddingFurnitureRoom(session); err != nil {
				s.logGameEvent(session, "game-wedding-furniture-room-publish-failed", "error", err)
			}
		}()
	}
	err = s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketBuyItem), buildCurrentNPCShopBuySuccessBody(result), dnfproto.DefaultChannelClassification)
	s.logAikenExchange(session, request, "aiken-exchange-send-result", "msg_id", 21, "committed", true, "send_ok", err == nil)
	if err != nil {
		return err
	}
	err = s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketWalkoutPartyMember), buildCurrentItemUpdateBody(dnfrepo.MainInventoryListType, result.Updates), 0)
	s.logAikenExchange(session, request, "aiken-exchange-send-result", "msg_id", 14, "committed", true, "send_ok", err == nil)
	if err != nil {
		return err
	}
	// Payment is already committed and acknowledged. A refresh error must
	// never be translated into a rejected purchase or retried as another debit.
	if result.PetInventoryChanged {
		body, _, _, ok := s.buildCurrentItemListBodyForSession(ctx, session, currentPetInventoryListType)
		if !ok {
			return errCurrentNPCShopOwnerUnavailable
		}
		if err := s.sendCurrentSceneItemList(session, uint16(dnfenum.CmdPacketLeaveParty), body); err != nil {
			return err
		}
	}
	if len(result.GuildMedalUpdates) > 0 {
		if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketWalkoutPartyMember), buildCurrentItemUpdateBody(currentGuildMedalInventoryListType, result.GuildMedalUpdates), 0); err != nil {
			return err
		}
	}
	if result.WeddingRoom != nil {
		if err := s.writeCurrentWeddingRoom(session, *result.WeddingRoom); err != nil {
			return err
		}
	}
	balances := result.MaterialBalances
	if len(balances) == 0 && result.CostItemID != 0 {
		balances = []currentNPCShopMaterialCost{{ItemID: result.CostItemID, Count: result.CostItemNewCount}}
	}
	for _, balance := range balances {
		if balance.ItemID == 10002606 {
			if err := s.sendCurrentWeddingLovePoints(session, uint32(balance.Count)); err != nil {
				return err
			}
		}
		if balance.ItemID == raidcurrency.FateItemID {
			if err := s.sendCurrentFateSnapshot(ctx, session, false); err != nil {
				return err
			}
		}
	}
	s.logGameEvent(session, "game-npc-shop-buy-committed", "item_id", result.ItemID, "count", result.Count, "slot", result.Slot, "gold_after", result.GoldAfter, "incremental_entries", len(result.Updates), "ack_body", "current_exe_sub_1D27590", "item_update_body", "current_exe_class0_op14_raw77")
	return nil
}

func (s *Service) handleCurrentNPCShopPurchaseCount(session *gameSession, body []byte) error {
	shopID, err := parseCurrentNPCShopPurchaseCountRequest(body)
	if err != nil {
		s.logGameEvent(session, "game-npc-shop-purchase-count-rejected", "body_len", len(body), "reason", err)
		return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketShopPurchaseCount), currentNPCShopBuyErrorCode)
	}
	s.logGameEvent(session, "game-npc-shop-purchase-count", "shop_id", shopID, "body_len", len(body))
	counts := make(map[uint32]uint32)
	if session != nil && session.selectedCharacterID != 0 {
		shop, loadErr := s.currentNPCShopCatalog()
		repos, ok := s.repositoryGroup()
		if loadErr != nil || !ok || repos.Character == nil || repos.Account == nil {
			return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketShopPurchaseCount), currentNPCShopBuyErrorCode)
		}
		ctx, cancel := context.WithTimeout(context.Background(), currentRepositorySnapshotTimeout)
		defer cancel()
		character, found, err := repos.Character.Load(ctx, strconv.FormatUint(uint64(session.selectedCharacterID), 10))
		if err != nil || !found || character.AccountID != s.accountIDForSession(session) {
			return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketShopPurchaseCount), currentNPCShopBuyErrorCode)
		}
		account, _, err := repos.Account.Load(ctx, character.AccountID)
		if err != nil {
			return err
		}
		items, err := s.currentPVFItemCatalog()
		if err != nil {
			return err
		}
		now := s.gameplayNow().UTC()
		for itemID := range shop.npcItems[shopID] {
			pricing, err := resolveCurrentNPCShopPricing(shop, items, itemID)
			if err != nil {
				continue
			}
			if policy := currentNPCShopPurchaseLimit(pricing, 1); policy != nil {
				count := dnfnpcshop.PurchaseCount(account, character, *policy, now)
				if count > 0 {
					counts[itemID] = uint32(count)
				}
			}
		}
	}
	// Native 190E810 lists 0/2 both call 15BB4F0 (the same item counter).
	// Normal stackable/equipment BuyItem uses 15BB530 -> 15B9150, also that
	// counter. Account/character scope is resolved by the server ledger.
	return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketShopPurchaseCount), buildCurrentNPCShopPurchaseCountBody(counts), dnfproto.DefaultChannelClassification)
}

func (s *Service) handleCurrentNPCShopSell(session *gameSession, body []byte) error {
	request, err := parseCurrentNPCShopSellRequest(body)
	if err != nil {
		s.logGameEvent(session, "game-npc-shop-sell-rejected", "body_len", len(body), "reason", err)
		return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketSellItem), currentNPCShopSellErrorCode)
	}
	shop, err := s.currentNPCShopCatalog()
	if err != nil {
		s.logGameEvent(session, "game-npc-shop-sell-rejected", "list_type", request.ListType, "slot", request.Slot, "reason", err)
		return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketSellItem), currentNPCShopSellErrorCode)
	}
	items, err := s.currentPVFItemCatalog()
	if err != nil {
		s.logGameEvent(session, "game-npc-shop-sell-rejected", "list_type", request.ListType, "slot", request.Slot, "reason", err)
		return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketSellItem), currentNPCShopSellErrorCode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	result, err := s.commitCurrentNPCShopSell(ctx, session, shop, items, request)
	if err != nil {
		s.logGameEvent(session, "game-npc-shop-sell-rejected", "list_type", request.ListType, "slot", request.Slot, "count", request.Count, "actor_context", request.ActorContext, "reason", err)
		s.logCurrentNPCShopDiagnostic(session, uint16(dnfenum.CmdPacketSellItem), "transaction", currentNPCShopBuyRequest{Count: request.Count, ActorContext: request.ActorContext}, request.ActorContext, currentNPCShopRejectionReason(err))
		return s.sendCurrentNPCShopFailure(session, uint16(dnfenum.CmdPacketSellItem), currentNPCShopSellErrorCode)
	}
	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketSellItem), buildCurrentNPCShopSellSuccessBody(result), dnfproto.DefaultChannelClassification); err != nil {
		return err
	}
	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketWalkoutPartyMember), buildCurrentItemUpdateBody(result.ListType, result.Updates), 0); err != nil {
		return err
	}
	s.logGameEvent(session, "game-npc-shop-sell-committed", "item_id", result.ItemID, "list_type", result.ListType, "slot", result.Slot, "applied", result.Applied, "gold_after", result.GoldAfter, "incremental_entries", len(result.Updates), "ack_body", "current_exe_sub_1D130A0", "item_update_body", "current_exe_class0_op14_raw77_delete_minus_one")
	return nil
}

func (s *Service) sendCurrentNPCShopFailure(session *gameSession, opcode uint16, errorCode byte) error {
	return s.sendGameUpperRawClass(session, opcode, buildCurrentNPCShopFailureBody(errorCode), dnfproto.DefaultChannelClassification)
}
