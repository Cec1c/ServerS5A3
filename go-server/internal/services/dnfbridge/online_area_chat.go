package dnfbridge

import (
	"context"
	"sort"
	"strconv"
	"strings"
)

// Type 3 and the message-only body are established by the current player's
// normal-chat op17 request. Other channels require their own recipient owner;
// they must not accidentally broadcast private/party/guild text to a town.
const (
	currentAreaChatMessageType  byte = 3
	currentAreaChatNotifyOpcode      = uint16(12)
	currentAreaChatMessageLimit      = 512
)

// Current NOTI12 / 2035370 resolves the sender from the scene actor registry.
// It reads type(u8), sender(u16), character server group(u8), message(DSTR),
// extra(DSTR). 20354AB stores that byte in chat record+1C. It is not the
// connection's channel: confusing them makes a local name a foreign-server
// menu target. Delivery scope is still the authoritative channel/area bucket.
// NOTI118 is a megaphone route and can discard ordinary type-3 messages.
func buildCurrentAreaChatNoticeBody(serverGroup byte, senderID uint16, message []byte) []byte {
	var writer packetWriter
	writer.writeByte(currentAreaChatMessageType)
	writer.writeUint16(senderID)
	writer.writeByte(serverGroup)
	writer.writeRawDstr(message)
	writer.writeRawDstr(nil)
	return writer.bytes()
}

func (s *Service) handleCurrentAreaChat(session *gameSession, typ uint16, request currentPeerChatRequest) error {
	sourceID := selectedCharacterID(session)
	if session == nil || sourceID == 0 || request.MessageType != currentAreaChatMessageType ||
		len(request.Message) == 0 || len(request.Message) > currentAreaChatMessageLimit {
		s.logGameEvent(session, "game-area-chat-request-rejected", "message_type", request.MessageType,
			"message_len", len(request.Message), "reason", "selected_normal_chat_required")
		return s.sendGameUpperFailure(session, typ, 1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	repositories, available := s.repositoryGroup()
	if !available || repositories.Character == nil || strings.TrimSpace(s.accountIDForSession(session)) == "" {
		return s.sendGameUpperFailure(session, typ, 1)
	}
	character, found, err := repositories.Character.Load(ctx, strconv.Itoa(int(sourceID)))
	if err != nil || !found || strings.TrimSpace(character.AccountID) != strings.TrimSpace(s.accountIDForSession(session)) {
		return s.sendGameUpperFailure(session, typ, 1)
	}
	group, groupOK := currentChatCharacterServerGroup(character)
	if !groupOK {
		return s.sendGameUpperFailure(session, typ, 1)
	}
	if err := s.sendGameUpperSuccess(session, typ, nil); err != nil {
		return err
	}
	// Always echo the authoritative sender name/message to its own information
	// panel, including private rooms where the shared-area roster is empty.
	body := buildCurrentAreaChatNoticeBody(group, sourceID, request.Message)
	if err := s.sendGameUpperRawClassCodec(session, currentAreaChatNotifyOpcode, body, 0, true); err != nil {
		return err
	}
	s.pinTownSpeaker(session)
	peers := s.currentAreaChatPeerSessions(session, sourceID)
	for _, recipient := range peers {
		peerIdentity, bound := s.boundGameSessionCharacterSnapshot(recipient)
		if !bound || peerIdentity.character == 0 {
			continue
		}
		id := peerIdentity.character
		if recipient.events != nil && recipient.events.loop != nil {
			peerInfo, ok := s.onlinePlayers.PlayerForCharacter(id)
			if !ok || peerInfo.Session != recipient {
				continue
			}
			peer := recipient
			peerID := id
			s.queueTownPeerDeliveryPolicy(peerInfo, "town_area_chat_peer", nil, func() error {
				if err := s.ensureTownNoticeActor(peerInfo, session, sourceID); err != nil {
					return err
				}
				if err := s.sendGameUpperRawClassCodec(peer, currentAreaChatNotifyOpcode, body, 0, true); err != nil {
					s.logWarn("dnfbridge area chat peer send failed", "source_char_id", sourceID, "target_char_id", peerID, "error", err)
				}
				return nil
			}, true, nil)
			continue
		}
		if peer, ok := s.onlinePlayers.PlayerForCharacter(id); ok && peer.Session == recipient {
			if err := s.ensureTownNoticeActor(peer, session, sourceID); err != nil {
				continue
			}
		}
		if err := s.sendGameUpperRawClassCodec(recipient, currentAreaChatNotifyOpcode, body, 0, true); err != nil {
			s.logWarn("dnfbridge area chat peer send failed", "source_char_id", sourceID, "target_char_id", id, "error", err)
		}
	}
	s.logGameEvent(session, "game-area-chat-forwarded", "source_char_id", sourceID,
		"message_type", request.MessageType, "message_len", len(request.Message), "recipients", len(peers)+1,
		"sender_server_group", group,
		"body_source", "current_exe_cmd17_noti12_type_sender_server_group_two_dstr")
	return nil
}

// currentAreaChatPeerSessions returns only current, canonically bound sessions
// in the source's exact town/area/channel/instance bucket. Self is handled by
// callers separately, so a stale socket can never be selected by character ID.
func (s *Service) currentAreaChatPeerSessions(source *gameSession, sourceID uint16) []*gameSession {
	if s == nil || s.onlinePlayers == nil || source == nil || sourceID == 0 {
		return nil
	}
	info, found := s.onlinePlayers.PlayerForCharacter(sourceID)
	if !found || info.Session != source {
		return nil
	}
	seen := make(map[uint16]struct{})
	peers := make([]*gameSession, 0, 4)
	for _, peer := range s.onlinePlayers.GetAreaScopePlayers(
		info.TownID, info.AreaID, info.ChannelID, info.Instance, info.RaidBattleInstance,
	) {
		if peer.CharacterID == sourceID || peer.Session == nil || !s.onlinePlayers.PeerInSameArea(sourceID, peer.CharacterID) {
			continue
		}
		identity, bound := s.onlineGameSessionCharacterSnapshot(peer.CharacterID)
		if !bound || identity.session != peer.Session || !s.boundGameSessionCharacterCurrent(identity) {
			continue
		}
		if _, duplicate := seen[peer.CharacterID]; duplicate {
			continue
		}
		seen[peer.CharacterID] = struct{}{}
		peers = append(peers, peer.Session)
	}
	sort.Slice(peers, func(i, j int) bool {
		return selectedCharacterID(peers[i]) < selectedCharacterID(peers[j])
	})
	return peers
}
