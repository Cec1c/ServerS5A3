package dnfbridge

import (
	repo "longheng.io/server/internal/modules/dnf/repository"
)

type currentRaidPersonalRewardRefreshReceipt struct {
	Identity    currentRaidProjectionIdentity
	Fingerprint [32]byte
}

// A nil placement receipt on a replay cannot distinguish a bag grant from
// overflow mail. Use the existing selected lists once for that card.
func currentRaidRewardRefreshLists(card *currentAntonRewardCard) []byte {
	if !card.RefreshRecorded {
		return currentSelectedItemListTypes
	}
	return card.RefreshListTypes
}

func recordCurrentAntonRewardCardRefresh(card *currentAntonRewardCard, result currentAntonRewardGrantResult) {
	if result.Replayed {
		return
	}
	changed := map[byte]struct{}{}
	if result.AccountChanged {
		// Account-shared reward rows are projected through the merged list 0.
		changed[repo.MainInventoryListType] = struct{}{}
	}
	for _, refresh := range result.GrantSlots {
		changed[refresh.ListType] = struct{}{}
	}
	card.RefreshListTypes = orderCurrentContainerListTypes(changed)
	card.RefreshRecorded = len(card.RefreshListTypes) == len(changed)
}

func (s *Service) refreshCurrentAntonPersonalRewardEffectsLocked(
	session *gameSession,
	state runtimeRaidState,
	o *currentRaidProjectionOwner,
	source string,
) error {
	if session == nil || o == nil || state.Battle == nil || state.Battle.Phase > 1 {
		return nil
	}
	f := state.Battle.RewardFlow[state.Battle.Phase]
	for _, member := range f.Recipients {
		if member.CharacterID == session.selectedCharacterID {
			return s.refreshCurrentAntonRewardCardsLocked(session, state, o, source, f.Party[member.CharacterID], f.Squad[member.CharacterID])
		}
	}
	return nil
}

func (s *Service) refreshCurrentAntonManualRewardEffects(session *gameSession, state runtimeRaidState, card currentAntonRewardCard, source string) error {
	if session == nil || state.Battle == nil || state.Battle.Phase > 1 || !card.Committed {
		return nil
	}
	o := &session.raidProjection
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.failed {
		return nil
	}
	latest, err := s.latestCurrentRaidProjectionState(session, state)
	if err != nil || latest.Battle == nil {
		// A delayed manual return from an old instance/phase must not replace
		// the receipt or refresh effects owned by the newer projection.
		return nil
	}
	return s.refreshCurrentAntonRewardCardsLocked(session, latest, o, source, &card, nil)
}

// The two receipt positions correspond to the personal party and squad cards.
// Publish receipts together only after all required sends succeed.
func (s *Service) refreshCurrentAntonRewardCardsLocked(session *gameSession, state runtimeRaidState, o *currentRaidProjectionOwner, source string, party, squad *currentAntonRewardCard) error {
	identity := currentRaidProjectionIdentity{InstanceID: state.Battle.InstanceID, Phase: state.Battle.Phase, CharID: session.selectedCharacterID, Generation: session.characterGeneration}
	next := o.rewardRefreshReceipts
	changed := map[byte]struct{}{}
	var fate, wallet bool
	for index, card := range [2]*currentAntonRewardCard{party, squad} {
		if card == nil || !card.Committed {
			continue
		}
		receipt := currentRaidPersonalRewardRefreshReceipt{Identity: identity, Fingerprint: card.Plan.Fingerprint}
		if next[index] == receipt {
			continue
		}
		next[index] = receipt
		for _, list := range currentRaidRewardRefreshLists(card) {
			changed[list] = struct{}{}
		}
		fate = fate || currentAntonPlanContainsFate(card.Plan)
		wallet = wallet || !currentRaidRewardVouchers(card.Plan).IsZero()
	}
	if next == o.rewardRefreshReceipts {
		return nil
	}
	// A first Fate projection can precede inventory bootstrap on a restored
	// connection. The main bag builder materializes the ticket's native use
	// period bytes. Preserve that initialization before sending list 44.
	if fate && !session.selectedItemListRefreshSent {
		changed[repo.MainInventoryListType] = struct{}{}
	}
	if len(changed) > 0 {
		if err := s.sendCurrentContainerListTypesWithRefresh(session, source, true, orderCurrentContainerListTypes(changed)); err != nil {
			o.failed = true
			session.closeGameTransport()
			return err
		}
	}
	if fate {
		if err := s.refreshCurrentFateSnapshot(session); err != nil {
			return err
		}
	}
	if wallet {
		if err := s.sendCurrentAccountWallet(session); err != nil {
			o.failed = true
			session.closeGameTransport()
			return err
		}
	}
	o.rewardRefreshReceipts = next
	return nil
}
