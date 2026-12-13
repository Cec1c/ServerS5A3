package dnfbridge

import (
	"errors"

	"longheng.io/server/internal/modules/dnf/party"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
)

func (s *Service) currentOrdinaryPeerMode(mode byte) bool {
	return s.options.currentClientVersion == "official-24.9" && (mode == 0 || mode == 12)
}

func (s *Service) sendOrdinaryPeerFailure(session *gameSession, typ uint16, code, mode byte) error {
	return s.sendGameUpperRawClassCodec(session, typ, []byte{0, code, mode}, dnfproto.DefaultChannelClassification, true)
}

func (s *Service) rejectPeerAcrossChannels(source, target *gameSession, typ uint16, operation string, mode byte) error {
	s.logGameEvent(source, "game-party-command-rejected", "operation", operation, "error_code", partyCommandFailureGeneric,
		"source_char_id", selectedCharacterID(source), "target_id", selectedCharacterID(target), "mode", mode,
		"source_channel", currentTownPresenceChannelID(source), "target_channel", currentTownPresenceChannelID(target),
		"reason", partyMemberChannelMismatchReason)
	if s.currentOrdinaryPeerMode(mode) {
		return s.sendOrdinaryPeerFailure(source, typ, partyCommandFailureGeneric, mode)
	}
	return s.sendPartyCommandFailure(source, typ, partyCommandFailureGeneric)
}

// Recheck the exact binding after waiting for the wire. A terminal frame
// belongs only to the two sessions that owned this prompt.
func (s *Service) sendBoundPeerFrame(peer boundGameSessionCharacter, typ uint16, class byte, body []byte) error {
	return s.withGameWire(peer.session, func() error {
		if !s.boundGameSessionCharacterCurrent(peer) {
			return nil
		}
		return s.sendGameUpperRawClassCodecLocked(peer.session, typ, body, class, true)
	})
}

func (s *Service) finishOrdinaryPeerFailure(responder, requester boundGameSessionCharacter, mode, responseCode, requestCode byte) error {
	err := s.sendBoundPeerFrame(responder, 11, 1, []byte{0, responseCode, mode})
	if peerErr := s.sendBoundPeerFrame(requester, 10, 1, []byte{0, requestCode, mode}); peerErr != nil {
		s.logGameEvent(requester.session, "game-party-invite-failure-notice-write-failed", "mode", mode, "error", peerErr)
	}
	return err
}

func (s *Service) rejectOrdinaryPeerInvite(session *gameSession, response party.ResponsePeerRequest) error {
	responder, current := s.boundGameSessionCharacterSnapshot(session)
	requester, online := s.onlineGameSessionCharacterSnapshot(response.TargetID)
	if !current || !online {
		return nil
	}
	if _, ok := s.runtimePartyManagerForService().ConsumePeerRequest(responder.character, responder.generation,
		requester.character, requester.generation, response.Mode); !ok {
		return nil
	}
	// 19 selects the native ordinary request failure path. The responder's
	// 133 is a decline reason, never a successful NOTI 8 or a mode conversion.
	return s.finishOrdinaryPeerFailure(responder, requester, response.Mode, byte(response.RejectReason), 19)
}

func (s *Service) acceptOrdinaryPeerInvite(responder, requester boundGameSessionCharacter, response party.ResponsePeerRequest, request party.RuntimePeerRequest) error {
	joiner, anchor := responder, requester
	if request.JoinerID == requester.character {
		joiner, anchor = requester, responder
	}
	joinerMember, joinerOK := s.runtimePartyMemberForIdentity(joiner)
	anchorMember, anchorOK := s.runtimePartyMemberForIdentity(anchor)
	if !joinerOK || !anchorOK {
		return nil
	}
	manager := s.runtimePartyManagerForService()
	settings := runtimePartyStateSnapshot(anchor.session)
	result, _ := s.runPartyMutationWithoutStartingRaid([]uint16{joiner.character, anchor.character}, func() party.RuntimePartyResult {
		if !s.boundGameSessionCharacterCurrent(joiner) || !s.boundGameSessionCharacterCurrent(anchor) {
			return party.RuntimePartyResult{Reason: "stale_session"}
		}
		if s.currentFiendWarAutomaticPartyOnly(anchor.session) || s.currentFiendWarAutomaticPartyOnly(joiner.session) ||
			s.partyChannelMismatch(joiner.session, anchor.session) {
			return party.RuntimePartyResult{Reason: "party_admission_changed"}
		}
		return manager.JoinPeerRequest(request, joinerMember, anchorMember, settings)
	})
	if !result.OK {
		s.logGameEvent(responder.session, "game-party-invite-commit-rejected", "char_id", responder.character,
			"target_id", requester.character, "party_id", request.PartyID, "reason", result.Reason)
		switch result.Reason {
		case "peer_target_changed", "stale_session", "stale_member_session":
			return nil
		}
		return s.finishOrdinaryPeerFailure(responder, requester, response.Mode, partyCommandFailureGeneric, partyCommandFailureGeneric)
	}

	// Membership is final. Failure of one delivery must not trigger another
	// Join or a failure ACK, or suppress publication to the other members.
	ack := upperSuccessBody(party.BuildResponsePeerAckPayload(requester.character, response.Mode))
	ackErr := s.sendBoundPeerFrame(responder, 11, 1, ack)
	notice := party.BuildResponsePeerNotice(responder.character, response.Mode, response.Value)
	if err := s.sendBoundPeerFrame(requester, 8, 0, notice); err != nil {
		s.logGameEvent(requester.session, "game-party-accept-notice-write-failed", "party_id", result.Party.ID, "error", err)
	}
	if err := s.reconcileManagedPriorPartyLeave(result.PriorLeave, joiner.character); err != nil {
		s.logGameEvent(joiner.session, "game-party-prior-leave-projection-failed", "party_id", result.Party.ID, "error", err)
	}
	state := s.publishRuntimePartySnapshot(result.Party)
	projectionErr := s.projectAcceptedParty(responder.session, joiner.session, anchor.session, 11, state, result)
	return errors.Join(ackErr, projectionErr)
}
