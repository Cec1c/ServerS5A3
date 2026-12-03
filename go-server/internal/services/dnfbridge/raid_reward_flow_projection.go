package dnfbridge

import (
	"crypto/sha256"
	"fmt"
	"time"

	"longheng.io/server/internal/modules/dnf/raid"
)

// Restore only committed rewards and the current phase-break deadline. The
// owned result must precede this screen; reconnects never run a reward grant.
func (s *Service) sendCurrentAntonRewardFlowProjection(session *gameSession, captured runtimeRaidState) error {
	if captured.Battle == nil || captured.Battle.Phase > 1 || captured.Battle.RewardFlow[captured.Battle.Phase] == nil {
		return nil
	}
	if !s.currentRaidAuthenticated(session) {
		return raid.ErrRewardOwnership
	}
	o := &session.raidProjection
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.failed {
		return fmt.Errorf("Anton flow projection transport previously failed")
	}
	state, err := s.latestCurrentRaidProjectionState(session, captured)
	if err != nil {
		return err
	}
	b := state.Battle
	f := b.RewardFlow[b.Phase]
	if f == nil {
		return nil
	}
	identity := currentRaidProjectionIdentity{InstanceID: b.InstanceID, Phase: b.Phase, CharID: session.selectedCharacterID, Generation: session.characterGeneration}
	if !o.resultSent || o.resultIdentity != identity {
		return nil
	}
	var owner *currentAntonRewardRecipient
	for i := range f.Recipients {
		if f.Recipients[i].CharacterID == session.selectedCharacterID {
			owner = &f.Recipients[i]
			break
		}
	}
	var packets []currentAntonRewardPacket
	lukePartyOnly := b.Mode == 2 && b.Phase == 0 && !f.Single
	lukeFinal := b.Mode == 2 && b.Phase == 1 && !f.Single
	antonFinal := b.Mode == 1 && b.Phase == 1 && !f.Single
	fiendWar := b.Mode == 3
	synced := currentRaidSyncedAntonFlow(f)
	if currentRaidOwnerRewardsCommitted(f, session.selectedCharacterID) && f.squadRequired() && currentRaidOwnerSquadReady(f, session.selectedCharacterID, time.Now()) {
		var cards []raid.RewardDisplayCard
		for _, recipient := range f.Recipients {
			card := f.Squad[recipient.CharacterID]
			display := raid.RewardDisplayCard{CharacterID: recipient.CharacterID, CardType: 1}
			if card != nil && card.Committed {
				display.Items = currentAntonPartyDisplayItems(card.Plan)
			}
			// A failed peer remains pending; never advertise an uncommitted plan
			// as awarded, and never hold another owner's display for its retry.
			cards = append(cards, display)
		}
		body, err := raid.BuildRewardListBody(3, cards)
		if err != nil {
			return err
		}
		packets = append(packets, currentAntonRewardPacket{opcode: 587, body: []byte{4, 0}})
		if !f.Single && owner != nil {
			// Fiend War and final team Anton/Luke can commit both pools in one advance.
			// Native kind3 populates category2 only; it cannot reveal the
			// committed party items in category0. Restore both displays from
			// their committed plans, without repeating either asset grant.
			var partyCards []raid.RewardDisplayCard
			if synced {
				partyCards = s.currentAntonSyncedVisibleCommittedPartyCards(session, state)
			} else {
				visible := s.currentRaidPartyRewardDisplayMembers(session, state)
				for _, recipient := range f.Recipients {
					if !visible[recipient.CharacterID] {
						continue
					}
					card := f.Party[recipient.CharacterID]
					display := raid.RewardDisplayCard{CharacterID: recipient.CharacterID, CardType: byte(len(partyCards) + 1)}
					if card != nil && card.Committed {
						display.CardType, display.Items = card.Card, currentAntonPartyDisplayItems(card.Plan)
					}
					partyCards = append(partyCards, display)
				}
			}
			if !synced || len(partyCards) > 0 {
				partyBody, err := raid.BuildRewardListBody(1, partyCards)
				if err != nil {
					return err
				}
				packets = append(packets, currentAntonRewardPacket{opcode: 600, body: partyBody})
			}
		}
		packets = append(packets, currentAntonRewardPacket{opcode: 600, body: body})
	} else if synced && !f.PartyOpenAt.IsZero() || !synced && (!time.Now().Before(f.AutoSelectAt) || owner != nil && b.RewardCardReady[b.Phase][owner.CharacterID]) {
		packets = append(packets, currentAntonRewardPacket{opcode: 587, body: []byte{4, 0}})
		if owner != nil {
			var cards []raid.RewardDisplayCard
			var visible map[uint16]bool
			if synced {
				// 已翻牌门禁，仅当接收者本人普通牌已提交后才下发同队已翻开的 NOTI600 kind=1。
				cards = s.currentAntonSyncedVisibleCommittedPartyCards(session, state)
			} else {
				visible = s.currentRaidPartyRewardDisplayMembers(session, state)
				for _, recipient := range f.Recipients {
					if !visible[recipient.CharacterID] {
						continue
					}
					card := raid.RewardDisplayCard{CharacterID: recipient.CharacterID, CardType: byte(len(cards) + 1)}
					if selected := f.Party[recipient.CharacterID]; selected != nil && selected.Committed {
						card.CardType = selected.Card
						card.Items = currentAntonPartyDisplayItems(selected.Plan)
					}
					cards = append(cards, card)
				}
			}
			if !synced || len(cards) > 0 {
				body, err := raid.BuildRewardListBody(1, cards)
				if err != nil {
					return err
				}
				packets = append(packets, currentAntonRewardPacket{opcode: 600, body: body})
			}
			if lukePartyOnly && currentLukeLocalPartyDisplayCommitted(f, owner.CharacterID, visible) {
				// The native no-team decision belongs to this displayed party.
				// Another raid group choosing its own cards must not hold this
				// page until the unattended grant deadline. Phase progression
				// still requires every frozen recipient's committed reward.
				// The native no-team decision runs on category2 delivery,
				// after the local party reward has populated category0.
				// This is a UI completion notice, not a squad grant.
				emptyTeam, err := raid.BuildRewardListBody(3, nil)
				if err != nil {
					return err
				}
				packets = append(packets, currentAntonRewardPacket{opcode: 600, body: emptyTeam})
			}
		}
	}
	if !f.FinishedAt.IsZero() {
		if f.Mode != 3 && !f.Single && f.Phase == 0 {
			packets = append(packets, currentAntonRewardPacket{opcode: 587, body: []byte{5, 0}}, currentAntonRewardPacket{opcode: 596, body: raid.BuildTimerBody(0, 0, uint32(f.BreakUntil.Unix()), currentRaidNativeDuration(f.Mode, f.BreakUntil, f.Configuration.PhaseBreakSeconds, time.Now()))})
		}
		// Final/single completion keeps the committed reward screen above.
		// Re-entering state4 after NOTI600 restarts that same screen when the
		// first projection arrives after the display window has already ended.
	}
	// Compare the complete authoritative projection before removing an already
	// delivered card list. Otherwise the filtered second send has a different
	// signature and replays the same standby transition/inventory refresh.
	hash := sha256.New()
	for _, packet := range packets {
		hash.Write([]byte{byte(packet.opcode), byte(packet.opcode >> 8)})
		body := packet.body
		if b.Mode == 2 && packet.opcode == 596 && len(body) == 13 {
			// Luke starts this duration at receive time. The absolute end
			// identifies the clock; elapsed time alone is not a new transition.
			body = body[:9]
		}
		hash.Write(body)
	}
	var signature [32]byte
	copy(signature[:], hash.Sum(nil))
	if o.rewardFlowIdentity == identity && o.rewardFlowSignature == signature {
		return s.refreshCurrentAntonPersonalRewardEffectsLocked(session, state, o, "raid_owned_reward_flow_after_commit")
	}
	// The authoritative card list and the later phase-break transition are
	// distinct deliveries. Finishing the display must not replay the same
	// list just because its break/timer packets changed the full signature.
	var displaySignature [32]byte
	var displayBodies [][]byte
	for _, packet := range packets {
		if packet.opcode == 600 {
			displayBodies = append(displayBodies, packet.body)
		}
	}
	if len(displayBodies) == 1 {
		// Manual party sends share this single-body cache contract.
		displaySignature = sha256.Sum256(displayBodies[0])
	} else if len(displayBodies) > 1 {
		displayHash := sha256.New()
		for _, body := range displayBodies {
			// Frame each body so the signature covers both categories,
			// including Luke's empty kind3 completion notice.
			fmt.Fprintf(displayHash, "%d:", len(body))
			displayHash.Write(body)
		}
		copy(displaySignature[:], displayHash.Sum(nil))
	}
	if displaySignature != [32]byte{} && o.rewardDisplayIdentity == identity && o.rewardDisplaySignature == displaySignature {
		filtered := packets[:0]
		for _, packet := range packets {
			if packet.opcode == 600 || packet.opcode == 587 && len(packet.body) == 2 && packet.body[0] == 4 && packet.body[1] == 0 {
				continue
			}
			filtered = append(filtered, packet)
		}
		packets = filtered
	} else if !f.Single && len(displayBodies) == 2 && o.rewardDisplayIdentity == identity && o.rewardDisplaySignature == sha256.Sum256(displayBodies[0]) {
		// A successful manual/earlier party projection already delivered
		// this exact kind1. Append only its missing team list; never
		// replay the flip. A new connection must receive both in order.
		filtered := packets[:0]
		for _, packet := range packets {
			if packet.opcode == 600 && len(packet.body) > 0 && packet.body[0] == 1 || packet.opcode == 587 && len(packet.body) == 2 && packet.body[0] == 4 && packet.body[1] == 0 {
				continue
			}
			filtered = append(filtered, packet)
		}
		packets = filtered
	}
	trackedScreen := lukePartyOnly || lukeFinal || antonFinal || fiendWar || b.Mode == 1 && (!currentRaidOwnerRewardsCommitted(f, session.selectedCharacterID) || b.Phase == 0 && !f.Single)
	if trackedScreen && o.rewardScreenSent && o.rewardScreenIdentity == identity {
		// Normal Anton phase zero keeps the same open panel for kind3. Its
		// native consumer updates that panel; another state4 has unrelated
		// reset side effects. A fresh connection still needs state4 first.
		// Normal Luke also keeps its current panel when either pool arrives.
		// Single Anton and single Luke retain their existing behavior.
		filtered := packets[:0]
		for _, packet := range packets {
			if packet.opcode == 587 && len(packet.body) == 2 && packet.body[0] == 4 && packet.body[1] == 0 {
				continue
			}
			filtered = append(filtered, packet)
		}
		packets = filtered
	}
	if o.rewardListIdentity == identity {
		filtered := packets[:0]
		for _, packet := range packets {
			if packet.opcode == 600 && len(packet.body) > 0 && packet.body[0] < 4 && o.rewardListSignatures[packet.body[0]] == sha256.Sum256(packet.body) {
				continue
			}
			filtered = append(filtered, packet)
		}
		packets = filtered
	}
	if len(packets) == 0 {
		return s.refreshCurrentAntonPersonalRewardEffectsLocked(session, state, o, "raid_owned_reward_flow_after_commit")
	}
	if !f.FinishedAt.IsZero() && f.Mode != 3 && !f.Single && f.Phase == 0 {
		remaining := int64(time.Until(f.BreakUntil).Seconds())
		if remaining < 0 {
			remaining = 0
		}
		packets = append(packets, currentAntonRewardPacket{opcode: 597, body: raid.BuildRemainingTimeBody(1, uint32(remaining))})
	}
	// NOTI115 acknowledges a real boss-death request. It is neither a raid
	// completion nor a town-return packet; even status zero consumes another
	// byte in the current native reader. Reward projection must not replay it.

	for _, packet := range packets {
		if err := s.sendGameUpperRawClassCodec(session, packet.opcode, packet.body, packet.class, true); err != nil {
			s.logCurrentRaidRewardWire(session, packet, b.InstanceID, b.Mode, b.Phase, false, "send_failed")
			o.failed = true
			if session.conn != nil {
				_ = session.conn.Close()
			}
			return err
		}
		s.logCurrentRaidRewardWire(session, packet, b.InstanceID, b.Mode, b.Phase, true, "")
	}
	for _, packet := range packets {
		if packet.opcode == 600 && len(packet.body) > 0 && packet.body[0] == 1 ||
			synced && packet.opcode == 587 && len(packet.body) == 2 && packet.body[0] == 4 && packet.body[1] == 0 {
			s.raidMu.Lock()
			s.markCurrentAntonPartyShownLocked(b.InstanceID, b.Phase, time.Now())
			if owner != nil && !currentRaidOwnerRewardsCommitted(f, session.selectedCharacterID) {
				s.markCurrentRaidPartySelectionShownLocked(b.InstanceID, b.Phase, owner.CharacterID, time.Now())
			}
			s.raidMu.Unlock()
			break
		}
	}
	if err := s.refreshCurrentAntonPersonalRewardEffectsLocked(session, state, o, "raid_owned_reward_flow_after_commit"); err != nil {
		return err
	}
	if trackedScreen {
		for _, packet := range packets {
			if packet.opcode == 587 && len(packet.body) == 2 && packet.body[0] == 4 && packet.body[1] == 0 {
				o.rewardScreenIdentity, o.rewardScreenSent = identity, true
			}
		}
	}
	o.rewardFlowIdentity, o.rewardFlowSignature = identity, signature
	if o.rewardListIdentity != identity {
		o.rewardListIdentity, o.rewardListSignatures = identity, [4][32]byte{}
	}
	for _, packet := range packets {
		if packet.opcode == 600 && len(packet.body) > 0 && packet.body[0] < 4 {
			o.rewardListSignatures[packet.body[0]] = sha256.Sum256(packet.body)
		}
	}
	if displaySignature != [32]byte{} {
		if o.rewardDisplayIdentity != identity || o.rewardDisplaySignature != displaySignature {
			o.rewardDisplayShownAt = time.Now()
		}
		o.rewardDisplayIdentity, o.rewardDisplaySignature = identity, displaySignature
	}
	// Keep an independent receipt for the actually written final team list.
	// Normal phase two also projects a mutable local-party list; its combined
	// dedup signature is not an ownership proof for automatic return.
	for _, packet := range packets {
		if packet.opcode == 600 && len(packet.body) > 0 && packet.body[0] == 3 {
			squadSignature := currentRaidOwnerSquadDisplaySignature(f, session.selectedCharacterID)
			if !f.squadRequired() {
				squadSignature = sha256.Sum256(packet.body)
			}
			if o.rewardSquadDisplayIdentity != identity || o.rewardSquadDisplaySignature != squadSignature {
				o.rewardSquadDisplayShownAt = time.Now()
			}
			o.rewardSquadDisplayIdentity, o.rewardSquadDisplaySignature = identity, squadSignature
		}
	}
	return nil
}
