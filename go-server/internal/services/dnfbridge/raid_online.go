// raid_online.go 负责当前 game 连接内的攻坚队运行态流程。
// 这里只保存在线会话可见的短生命周期攻坚队，不落 DB；跨服持久 owner 后续再替换该边界。
package dnfbridge

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/party"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	"longheng.io/server/internal/modules/dnf/raid"
	"longheng.io/server/internal/platform/eventloop"
)

const (
	runtimeRaidDefaultGroup = 1
	runtimeRaidMaxGroups    = 10
	runtimeRaidGroupSize    = 4
	runtimeRaidFailureCode  = 3
)

type runtimeRaidState struct {
	rosterGeneration uint64
	RaidKey         uint32
	LeaderID        uint16
	RouteOrRaidType byte
	NameBytes       []byte
	TailFlag        byte
	Members         []runtimeRaidMemberState
	Started         bool
	Starting        bool
	CurrentLayout   bool
	CurrentUIFlags  [3]byte
	Battle          *runtimeRaidBattle
}

type runtimeRaidMemberState struct {
	CharID     uint16
	Name       string
	GroupIndex byte
	SlotOrder  byte
	UserState  byte
	HPPercent  byte
	MPPercent  byte
	Job        byte
	GrowType   byte
	Level      uint32
	// OrdinaryPartySolo reflects actual party membership or explicit recruiting
	// intent. Normal current-client raid start keeps these members independent;
	// its automatic admission seats are not requests to form an ordinary party.
	// GroupIndex/SlotOrder remain planned seats, and Battle.MemberGroups remains
	// the frozen reward grouping.
	OrdinaryPartySolo bool
	// A recruiting manager action owns this planned seat's display even before
	// raid start materializes ordinary parties. Automatic admission seats do not.
	RecruitingPlacementExplicit bool
}

// runtimePartyRaidExitProjection is the ordinary-party half of a successful
// op665. The manager mutation is committed before any client notification is
// attempted, so callers can keep publishing to the other survivors after one
// socket write fails.
type runtimePartyRaidExitProjection struct {
	identity boundGameSessionCharacter
	previous alignedcmd.PartyState
	next     alignedcmd.PartyState
	retired  bool
	changed  bool
	expected party.RuntimePartySnapshot
}

func (s *Service) leaveRuntimePartyForRaidExit(session *gameSession) (runtimePartyRaidExitProjection, error) {
	if s == nil || session == nil {
		return runtimePartyRaidExitProjection{}, nil
	}
	identity, current := s.boundGameSessionCharacterSnapshot(session)
	if !current || !s.boundGameSessionCharacterCurrent(identity) {
		return runtimePartyRaidExitProjection{}, nil
	}
	// Only retire the party generation this authenticated session currently
	// displays. A stale cached id must not remove a newer team created after a
	// reconnect or replacement session.
	cached := runtimePartyStateSnapshot(session)
	if cached.PartyID <= 0 || cached.PartyID >= int(^uint16(0)) {
		s.logGameEvent(session, "game-raid-leave-party-sync-skipped", "char_id", identity.character, "cached_party_id", cached.PartyID, "reason", "no_valid_cached_party")
		return runtimePartyRaidExitProjection{}, nil
	}
	manager := s.runtimePartyManagerForService()
	if manager == nil {
		return runtimePartyRaidExitProjection{}, fmt.Errorf("runtime party manager unavailable")
	}
	before, found := manager.SnapshotByUser(identity.character, identity.generation)
	if !found {
		s.logGameEvent(session, "game-raid-leave-party-sync-skipped", "char_id", identity.character, "session_generation", identity.generation, "cached_party_id", cached.PartyID, "reason", "no_matching_session_membership")
		return runtimePartyRaidExitProjection{}, nil
	}
	if before.ID != uint16(cached.PartyID) {
		s.logGameEvent(session, "game-raid-leave-party-sync-skipped",
			"char_id", identity.character,
			"session_generation", identity.generation,
			"cached_party_id", cached.PartyID,
			"current_party_id", before.ID,
			"reason", "session_party_id_does_not_match_current_manager_generation")
		return runtimePartyRaidExitProjection{}, nil
	}
	result := manager.LeaveExpected(identity.character, identity.generation, before.ID)
	if !result.OK {
		if result.Reason == "stale_session" || result.Reason == "not_in_party" || result.Reason == "stale_party" {
			s.logGameEvent(session, "game-raid-leave-party-sync-skipped", "char_id", identity.character, "cached_party_id", cached.PartyID, "reason", result.Reason)
			return runtimePartyRaidExitProjection{}, nil
		}
		return runtimePartyRaidExitProjection{}, fmt.Errorf("leave runtime party on raid exit: %s", result.Reason)
	}
	if result.Previous == nil || result.Previous.ID != before.ID {
		return runtimePartyRaidExitProjection{}, fmt.Errorf("leave runtime party on raid exit changed an unexpected generation")
	}
	s.logRuntimePartyMembershipRemoved("raid_leave_op665", identity.character, identity.generation, before, result)
	s.clearRuntimePartyProjection(identity.character, identity.generation)
	next := alignedcmd.PartyState{}
	if result.Party.ID != 0 {
		next = s.publishRuntimePartyMembershipSnapshot(result.Party)
	}
	return runtimePartyRaidExitProjection{
		identity: identity,
		previous: result.Previous.StateFor(identity.character),
		next:     next,
		retired:  result.Retired != nil,
		changed:  true,
		expected: result.Party,
	}, nil
}

func (s *Service) currentRaidExitPartyReceiver(projection runtimePartyRaidExitProjection, id uint16) (*gameSession, bool) {
	current, found := s.runtimePartyManagerForService().SnapshotByID(projection.expected.ID)
	if !found || current.Leader != projection.expected.Leader || len(current.Members) != len(projection.expected.Members) {
		return nil, false
	}
	for i, want := range projection.expected.Members {
		got := current.Members[i]
		if got.UserID != want.UserID || got.SessionGeneration != want.SessionGeneration || got.Slot != want.Slot {
			return nil, false
		}
	}
	for _, member := range current.Members {
		if member.UserID == id {
			identity, ok := s.onlineGameSessionCharacterSnapshot(id)
			return identity.session, ok && identity.generation == member.SessionGeneration && s.boundGameSessionCharacterCurrent(identity)
		}
	}
	return nil, false
}

// broadcastRuntimePartyRaidExit publishes the committed party transition to
// survivors. One failed socket does not prevent later survivors from receiving
// the removed-member projection.
func (s *Service) broadcastRuntimePartyRaidExit(projection runtimePartyRaidExitProjection, removedID uint16, skip *gameSession) error {
	if s == nil || !projection.changed {
		return nil
	}
	if projection.retired {
		s.closeRuntimePartyUDPRelay(projection.previous.PartyID)
		for _, member := range runtimePartyMembers(projection.previous) {
			if member.UserID == removedID {
				continue
			}
			peer, online := s.currentRaidExitPartyReceiver(projection, member.UserID)
			if !online || peer == skip {
				continue
			}
			if err := s.sendRuntimePartyMemberRemoved(peer, removedID, alignedcmd.PartyState{}); err != nil {
				s.failRuntimeRaidRecipient(peer, "party_exit", err)
			}
		}
		if projection.next.PartyID > 0 {
			s.syncRuntimePartyUDPRelay(projection.next)
			for _, member := range runtimePartyMembers(projection.next) {
				peer, online := s.currentRaidExitPartyReceiver(projection, member.UserID)
				if !online || peer == skip {
					continue
				}
				storeRuntimePartyState(peer, projection.next)
				if err := s.sendRuntimePartySnapshot(peer, projection.next); err != nil {
					s.failRuntimeRaidRecipient(peer, "party_exit_snapshot", err)
				}
			}
		}
	} else {
		if projection.next.PartyID > 0 {
			s.syncRuntimePartyUDPRelay(projection.next)
		} else {
			s.closeRuntimePartyUDPRelay(projection.previous.PartyID)
		}
		members := runtimePartyMembers(projection.next)
		if projection.next.PartyID <= 0 {
			members = runtimePartyMembers(projection.previous)
		}
		for _, member := range members {
			if member.UserID == removedID {
				continue
			}
			peer, online := s.currentRaidExitPartyReceiver(projection, member.UserID)
			if !online || peer == skip {
				continue
			}
			storeRuntimePartyState(peer, projection.next)
			if err := s.sendRuntimePartyMemberRemoved(peer, removedID, projection.next); err != nil {
				s.failRuntimeRaidRecipient(peer, "party_exit", err)
			}
		}
	}
	s.updateCurrentRaidSoloForPartyMembers(
		runtimePartySoloMemberIDs(projection.previous, projection.next),
		false,
	)
	return nil
}

func (s *Service) handleOnlineRaidCommand(session *gameSession, typ uint16, body []byte) (bool, error) {
	if s.options.currentClientVersion == "official-24.9" {
		if handled, err := s.handleCurrentRaidInvitationCommand(session, typ, body); handled || err != nil {
			return handled, err
		}
		if handled, err := s.handleCurrentRaidApplicationCommand(session, typ, body); handled || err != nil {
			return handled, err
		}
	}
	if s.options.currentClientVersion == "official-24.9" && dnfenum.CmdPacket(typ) == dnfenum.CmdPacketRequestRaidInfo {
		viewer, ok := s.currentRaidViewerIdentity(session)
		if !ok {
			return true, s.sendRaidCommandFailure(session,typ)
		}
		return true, s.handleCurrentRaidInfoQuery(viewer,body)
	}
	if s.options.currentClientVersion == "official-24.9" && onlineRaidCommandKnown(typ) && !s.currentRaidAuthenticated(session) {
		if dnfenum.CmdPacket(typ) == dnfenum.CmdPacketCreateRaid {
			s.logGameEvent(session, "game-current-raid-create-rejected", "op", typ, "reason", "dispatch_authentication_rejected")
		}
		return true, s.sendRaidCommandFailure(session, typ)
	}
	switch dnfenum.CmdPacket(typ) {
	case dnfenum.CmdPacketRaidSetSymbol:
		if s.options.currentClientVersion == "official-24.9" {
			if session.channel.Type == dnfenum.HiddenRaidType {
				return true, s.handleCurrentLukeGeneratorSymbol(session, body)
			}
			return true, s.handleCurrentAntonEnergySymbol(session, typ, body)
		}
		return false, nil
	case dnfenum.CmdPacketRaidBuffSystem:
		if s.options.currentClientVersion == "official-24.9" {
			return true, s.handleCurrentRaidBuffSystem(session, typ, body)
		}
		return false, nil
	case dnfenum.CmdPacketRaidMonsterHp:
		if s.options.currentClientVersion == "official-24.9" {
			return true, s.handleCurrentRaidMonsterHp(session, typ, body)
		}
		return false, nil
	case dnfenum.CmdPacketRaidMovieSkip:
		if s.options.currentClientVersion == "official-24.9" {
			return true, s.handleCurrentAntonMovieCompletion(session, typ, body)
		}
		return false, nil
	case dnfenum.CmdPacketSelectRaidRewardCard:
		if s.options.currentClientVersion == "official-24.9" {
			return true, s.handleCurrentAntonRewardCard(session, typ, body)
		}
		return false, nil
	case dnfenum.CmdPacketRaidEntryCostInfo:
		return true, s.handleOnlineRaidEntryCostInfo(session, typ, body)
	case dnfenum.CmdPacketCreateRaid:
		return true, s.handleOnlineCreateRaid(session, typ, body)
	case dnfenum.CmdPacketRequestRaidInfo:
		return true, s.handleOnlineRequestRaidInfo(session, body)
	case dnfenum.CmdPacketModifyRaidInfo:
		return true, s.handleOnlineModifyRaidInfo(session, typ, body)
	case dnfenum.CmdPacketLeaveRaid:
		return true, s.handleOnlineLeaveRaid(session, typ, body)
	case dnfenum.CmdPacketStartRaid:
		return true, s.handleOnlineStartRaid(session, typ, body)
	case dnfenum.CmdPacketRejoinRaid:
		return true, s.handleOnlineRejoinRaid(session, typ, body)
	case dnfenum.CmdPacketRaidManagerWork:
		return true, s.handleOnlineRaidManagerWork(session, typ, body)
	case dnfenum.CmdPacketRaidMemberChangeState:
		return true, s.handleOnlineRaidMemberChangeState(session, typ, body)
	case dnfenum.CmdPacketRaidOtherChannelList:
		if s.options.currentClientVersion == "official-24.9" {
			return true, s.handleCurrentRaidSearch(session, typ, body)
		}
		return false, nil
	default:
		return false, nil
	}
}

func (s *Service) handleOnlineCreateRaid(session *gameSession, typ uint16, body []byte) error {
	if s.options.currentClientVersion == "official-24.9" {
		return s.handleCurrentCreateRaid(session, typ, body)
	}
	req, err := raid.DecodeCreateRaidRequest(body)
	if err != nil {
		s.logGameEvent(session, "game-raid-create-body-invalid", "type", typ, "body_len", len(body), "error", err)
		return s.sendRaidCommandFailure(session, typ)
	}
	sourceID := selectedCharacterID(session)
	if sourceID == 0 || session == nil || (session.channel.Type != dnfenum.RaidChannelType && session.channel.Type != dnfenum.HiddenRaidType) {
		return s.sendRaidCommandFailure(session, typ)
	}
	state := s.createRuntimeRaid(session, sourceID, req)
	if err := s.sendGameUpperRawClassCodec(session, typ, raid.BuildCreateRaidResultBody(state.RaidKey), dnfproto.DefaultChannelClassification, true); err != nil {
		return err
	}
	if err := s.sendRuntimeRaidMetadata(session, state, 0); err != nil {
		return err
	}
	if err := s.broadcastRuntimeRaidRefresh(state); err != nil {
		return err
	}
	s.logGameEvent(session, "game-raid-created",
		"type", typ,
		"raid_key", state.RaidKey,
		"leader_id", state.LeaderID,
		"member_count", len(state.Members))
	return nil
}

func (s *Service) sendRuntimeRaidMetadata(session *gameSession, state runtimeRaidState, mode uint32) error {
	if s.options.currentClientVersion == "official-24.9" {
		state = s.currentRaidLivePartyProjection(state)
		body, err := buildCurrentRuntimeRaidMetadata(state, mode)
		if err != nil {
			return err
		}
		return s.sendGameUpperRawClassCodec(session, raid.RaidMemberRefreshMsgID, body, 0, true)
	}
	refresh := runtimeRaidMemberRefresh(state)
	var leader raid.MemberRecord
	for _, member := range refresh.Members {
		if member.CharKey == state.LeaderID {
			leader = member
			break
		}
	}
	body, err := raid.BuildMetadataBody(raid.Metadata{RaidKey: state.RaidKey, NameBytes: state.NameBytes, Route: state.RouteOrRaidType, TailFlag: state.TailFlag, Started: state.Started, Leader: leader, Members: refresh.Members}, mode)
	if err != nil {
		return err
	}
	return s.sendGameUpperRawClassCodec(session, raid.RaidMemberRefreshMsgID, body, 0, true)
}

// Captured current-client requests use u8(1), u32 raid key after CREATE_RAID;
// retain mode2 requests supported by the earlier client trace as well.
// Current ACK1359 returns a read-only object/roster. NOTI591 is a membership
// update: its mode3 handler assigns the client's own raid, even for a viewer.
func (s *Service) handleOnlineRequestRaidInfo(session *gameSession, body []byte) error {
	if s.options.currentClientVersion == "official-24.9" {
		viewer, ok := s.currentRaidViewerIdentity(session)
		if !ok { return nil }
		return s.handleCurrentRaidInfoQuery(viewer,body)
	}
	if len(body) != 5 || (body[0] != 1 && body[0] != 2) {
		return nil
	}
	key := binary.LittleEndian.Uint32(body[1:])
	s.raidMu.Lock()
	stored := s.raids[key]
	var state runtimeRaidState
	if stored != nil {
		state = cloneRuntimeRaidState(*stored)
	}
	s.raidMu.Unlock()
	if state.RaidKey == 0 {
		return nil
	}
	if runtimeRaidMemberIndex(state, selectedCharacterID(session)) < 0 {
		return nil
	}
	if err := s.sendRuntimeRaidMetadata(session, state, 2); err != nil {
		return err
	}
	body, err := s.buildRuntimeRaidRosterBody(state)
	if err != nil {
		return err
	}
	s.logGameEvent(session, "game-raid-info-sent", "raid_key", key, "mode", "metadata_update_then_real_roster")
	return s.sendGameUpperRawClassCodec(session, raid.RaidMemberRefreshMsgID, body, 0, true)
}

// The current search UI asks for the roster before requesting membership.
// This is read-only visibility of an existing directory object, not authority
// to mutate it. Historical layouts retain their members-only behavior.
func (s *Service) currentRaidInfoVisible(session *gameSession, state runtimeRaidState) bool {
	return s.currentRaidInfoContextVisible(session, state) && s.currentRaidAuthenticated(session)
}

// Read-only directory preview visibility across channels of the same raid route
// and server. Used exclusively for non-member C2S 1359 -> NOTI 752 + ACK 1359
// previews; member-owned operations (NOTI 591, chat, admission, applications)
// must continue to use currentRaidInfoContextVisible (same channel).
func (s *Service) currentRaidDirectoryViewContextVisible(session *gameSession, state runtimeRaidState) bool {
	if s == nil || s.options.currentClientVersion != "official-24.9" || !state.CurrentLayout || session == nil || session.channel.ID <= 0 || session.channel.ID > 255 {
		return false
	}
	route, supported := currentRaidRouteForChannel(int(session.channel.Type))
	serverID := s.channelAdvertiseID()
	return supported && route == state.RouteOrRaidType && serverID >= 0 && serverID <= 255 && byte(state.RaidKey>>24) == byte(serverID)
}

// Routing only. Callers must also supply either currentRaidAuthenticated or
// this broadcast's repository-derived owner and exact live binding proof.
func (s *Service) currentRaidInfoContextVisible(session *gameSession, state runtimeRaidState) bool {
	// 02024200 also checks the key's channel byte before reading NOTI591.
	return s.currentRaidDirectoryViewContextVisible(session, state) && byte(state.RaidKey>>16) == byte(session.channel.ID)
}

func (s *Service) handleOnlineModifyRaidInfo(session *gameSession, typ uint16, body []byte) error {
	if s.options.currentClientVersion == "official-24.9" {
		return s.handleCurrentModifyRaid(session, typ, body)
	}
	req, err := raid.DecodeModifyRaidInfoRequest(body)
	if err != nil {
		s.logGameEvent(session, "game-raid-modify-body-invalid", "type", typ, "body_len", len(body), "error", err)
		return s.sendRaidCommandFailure(session, typ)
	}
	sourceID := selectedCharacterID(session)
	state, ok := s.modifyRuntimeRaidInfo(sourceID, req)
	if !ok {
		return s.sendRaidCommandFailure(session, typ)
	}
	if err := s.sendGameUpperRawClassCodec(session, typ, []byte{1}, dnfproto.DefaultChannelClassification, true); err != nil {
		return err
	}
	return s.broadcastRuntimeRaidRefresh(state)
}

func (s *Service) handleOnlineLeaveRaid(session *gameSession, typ uint16, body []byte) error {
	req, err := raid.DecodeLeaveRaidRequest(body)
	if err != nil {
		s.logGameEvent(session, "game-raid-leave-body-invalid", "type", typ, "body_len", len(body), "error", err)
		return s.sendRaidCommandFailure(session, typ)
	}
	sourceID := selectedCharacterID(session)
	if s.options.currentClientVersion == "official-24.9" && req.RaidOrMemberKey != 0 && req.RaidOrMemberKey != sourceID {
		return s.handleCurrentRaidMemberKick(session, typ, req.RaidOrMemberKey)
	}
	wasAntonWaiting := s.currentAntonWaitingAreaPresence(session)
	state, removed, disbanded := s.removeRuntimeRaidMember(sourceID)
	if !removed {
		return s.sendRaidCommandFailure(session, typ)
	}
	forcedExit := disbanded && s.options.currentClientVersion != "official-24.9"
	return s.finishOnlineRaidDeparture(session, typ, state, disbanded, wasAntonWaiting, forcedExit)
}

// The departure notification belongs to the removed session. In particular,
// ACK665 clears the receiver's own raid UI even when it requested another UID.
func (s *Service) finishOnlineRaidDeparture(session *gameSession, typ uint16, state runtimeRaidState, disbanded, wasAntonWaiting, forcedExit bool) error {
	sourceID := selectedCharacterID(session)
	session.raidProfileView.clear()
	var errs []error
	var partyExit runtimePartyRaidExitProjection
	if s.options.currentClientVersion == "official-24.9" {
		var partyErr error
		partyExit, partyErr = s.leaveRuntimePartyForRaidExit(session)
		if partyErr != nil {
			errs = append(errs, partyErr)
		}
	}
	// Use the committed roster, not the snapshot taken before LeaveExpected.
	// A kick can already have removed the waiting-area presence at this point.
	localFirst := partyExit.changed && !currentDungeonSceneActive(session) &&
		(wasAntonWaiting || currentTownSceneReady(session))
	if localFirst {
		current := s.currentPartyRetirementGuard(session, nil)
		if _, err := s.sendLocalPartyDeparture(partyExit.identity, partyExit.previous, func() bool {
			return s.boundGameSessionCharacterCurrent(partyExit.identity) && current()
		}); err != nil {
			errs = append(errs, err)
		}
	}
	// In the current ACK665 reader the flag means forced removal (B6C7),
	// not an empty directory object. Its ordinary branch still executes
	// 01A64B80 and clears both the own-raid key and cached object pointer.
	if err := s.sendGameUpperRawClassCodec(session, typ, raid.BuildLeaveRaidResultBody(forcedExit), dnfproto.DefaultChannelClassification, true); err != nil {
		errs = append(errs, err)
	}
	if s.options.currentClientVersion != "official-24.9" {
		storeRuntimePartyState(session, alignedcmd.PartyState{})
		if err := s.sendRuntimePartyMemberRemoved(session, sourceID, alignedcmd.PartyState{}); err != nil {
			errs = append(errs, err)
		}
	} else {
		if partyExit.changed {
			if localFirst {
				if s.boundGameSessionCharacterCurrent(partyExit.identity) {
					if err := s.broadcastCurrentPartyActorProjection(session, alignedcmd.PartyState{}, "runtime_party_member_removed"); err != nil {
						errs = append(errs, err)
					}
				}
			} else if err := s.sendRuntimePartyMemberRemoved(session, sourceID, alignedcmd.PartyState{}); err != nil {
				errs = append(errs, err)
			}
			if err := s.broadcastRuntimePartyRaidExit(partyExit, sourceID, session); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if wasAntonWaiting {
		if err := s.returnCurrentAntonMemberToGate(session); err != nil {
			errs = append(errs, err)
		}
	}
	if disbanded {
		return errors.Join(errs...)
	}
	for _, member := range state.Members {
		if latest, found := s.runtimeRaidForMember(member.CharID); found {
			state = latest
			break
		}
	}
	// The waiting UI compares metadata.Leader against the local UID; the
	// roster's leader flag alone cannot enable the successor's controls.
	if s.options.currentClientVersion == "official-24.9" && state.CurrentLayout {
		if state.Started {
			for _, member := range state.Members {
				peer, online := s.onlineGameSession(member.CharID)
				if !online || !s.currentRaidAdmissionVisible(peer, state) {
					continue
				}
				if err := s.sendRuntimeRaidMetadata(peer, state, 2); err != nil {
					s.failRuntimeRaidRecipient(peer, "leave_metadata", err)
				}
			}
		} else if leader, online := s.onlineGameSession(state.LeaderID); online && s.currentRaidAdmissionVisible(leader, state) {
			if err := s.sendRuntimeRaidMetadata(leader, state, 2); err != nil {
				s.failRuntimeRaidRecipient(leader, "leave_metadata", err)
			}
		}
	}
	if s.options.currentClientVersion == "official-24.9" {
		for _, member := range state.Members {
			if viewer, online := s.onlineGameSession(member.CharID); online {
				viewer.raidProfileView.forget(state, sourceID)
			}
		}
	}
	// Removing one identity leaves the surviving profile rows unchanged.
	if s.options.currentClientVersion == "official-24.9" && state.CurrentLayout {
		if err := s.broadcastRuntimeRaidRoster(state); err != nil {
			errs = append(errs, err)
		}
	} else if err := s.broadcastRuntimeRaidRefresh(state); err != nil {
		errs = append(errs, err)
	}
	if state.Battle != nil {
		if _, hadParticipation := state.Battle.Participation[sourceID]; hadParticipation {
			s.queueCurrentRaidDungeonProgress(state)
		}
	}
	return errors.Join(errs...)
}

func (s *Service) handleOnlineStartRaid(session *gameSession, typ uint16, body []byte) error {
	if s.options.currentClientVersion == "official-24.9" && !s.currentRaidAuthenticated(session) {
		return s.sendRaidCommandFailure(session, typ)
	}
	if err := raid.DecodeStartRaidRequest(body); err != nil {
		s.logGameEvent(session, "game-raid-start-body-invalid", "type", typ, "body_len", len(body), "error", err)
		return s.sendRaidCommandFailure(session, typ)
	}
	started := time.Now()
	previous := started
	markStage := func(stage string) {
		now := time.Now()
		s.logInfo("dnfbridge raid start stage", "conn_id", session.connID, "channel_id", session.channel.ID, "stage", stage,
			"duration_ms", now.Sub(previous).Milliseconds(), "total_ms", now.Sub(started).Milliseconds())
		previous = now
	}
	sourceID := selectedCharacterID(session)
	state, entryCostChanges, ok, err := s.startRuntimeRaidWithEntryCostChanges(session)
	markStage("prepare_and_admission")
	if err != nil {
		s.logGameEvent(session, "game-raid-start-rejected", "source_char_id", sourceID, "error", err)
	}
	if !ok {
		return s.sendRaidStartRejection(session, typ, err)
	}
	if err := s.sendGameUpperRawClassCodec(session, typ, []byte{1}, dnfproto.DefaultChannelClassification, true); err != nil {
		return err
	}
	if s.options.currentClientVersion == "official-24.9" {
		for _, member := range state.Members {
			if peer, found := s.onlineGameSession(member.CharID); found {
				if err := s.sendRuntimeRaidMetadata(peer, state, 2); err != nil {
					s.failRuntimeRaidRecipient(peer, "start_metadata", err)
				}
			}
		}
	}
	markStage("metadata")
	if err := s.broadcastRuntimeRaidStartRefresh(state); err != nil {
		return err
	}
	markStage("roster_and_profiles")
	if err := s.applyRuntimeRaidParties(state); err != nil {
		return err
	}
	markStage("parties")
	if s.options.currentClientVersion == "official-24.9" {
		for _, member := range state.Members {
			peer, found := s.onlineGameSession(member.CharID)
			if member.CharID == sourceID {
				peer, found = session, true
			}
			if found {
				if err := s.sendCurrentRaidBattleState(peer, state); err != nil {
					s.failRuntimeRaidRecipient(peer, "battle_state", err)
				}
			}
		}
	}
	markStage("battle_projection")
	s.postRuntimeRaidEntryCostInventoryChanges(session, state, entryCostChanges)
	markStage("entry_cost_containers")
	s.logGameEvent(session, "game-raid-started",
		"type", typ,
		"raid_key", state.RaidKey,
		"member_count", len(state.Members))
	return nil
}

// Entry-cost admission already owns the exact rows debited by its group
// transaction. Deliver one scoped incremental refresh on each recipient's own
// event loop; a session without a loop runs inline through the same helper.
func (s *Service) postRuntimeRaidEntryCostInventoryChanges(source *gameSession, state runtimeRaidState, changes raidEntryCostChanges) {
	if s == nil || len(changes) == 0 {
		return
	}
	for _, member := range state.Members {
		refreshes := changes[member.CharID]
		if len(refreshes) == 0 {
			continue
		}
		peer, found := s.onlineGameSession(member.CharID)
		if member.CharID == selectedCharacterID(source) {
			peer, found = source, true
		}
		if !found {
			continue
		}
		identity, bound := s.boundGameSessionCharacterSnapshot(peer)
		if !bound || identity.character != member.CharID {
			continue
		}
		refreshes = append([]alignedcmd.ItemSlotRefresh(nil), refreshes...)
		s.submitRuntimeRaidEntryCostInventoryChange(peer, identity, refreshes, state.RaidKey)
	}
}

func (s *Service) submitRuntimeRaidEntryCostInventoryChange(peer *gameSession, identity boundGameSessionCharacter, refreshes []alignedcmd.ItemSlotRefresh, raidKey uint32) {
	if !s.boundGameSessionCharacterCurrent(identity) {
		return
	}
	run := func() error {
		if !s.boundGameSessionCharacterCurrent(identity) {
			return nil
		}
		if err := s.sendSelectedIncrementalItemSlotRefreshes(peer, "raid_entry_cost_after_commit", refreshes); err != nil {
			s.failRuntimeRaidRecipient(peer, "entry_cost_inventory", err)
		}
		return nil
	}
	err := s.tryPostGameSessionCharacterEvent(peer, "raid-entry-cost-inventory", identity.character, identity.generation, run)
	if err == nil {
		return
	}
	if errors.Is(err, eventloop.ErrQueueFull) {
		// The caller must not wait for another player's saturated queue. One
		// waiter per accepted entry-cost delta resumes as soon as capacity is
		// available; the event keeps the captured generation and is discarded by
		// the owner if that character has since been replaced.
		go func() {
			if !s.boundGameSessionCharacterCurrent(identity) || peer.loginRevoked.Load() {
				return
			}
			err := s.postGameSessionCharacterEvent(peer, "raid-entry-cost-inventory", identity.character, identity.generation, run)
			if err != nil && !isClosedGameSessionEventError(err) {
				s.logGameEvent(peer, "game-raid-entry-cost-inventory-refresh-deferred", "raid_key", raidKey, "character_id", identity.character, "error", err)
			}
		}()
		return
	}
	s.logGameEvent(peer, "game-raid-entry-cost-inventory-refresh-deferred", "raid_key", raidKey, "character_id", identity.character, "error", err)
}

func (s *Service) handleOnlineRejoinRaid(session *gameSession, typ uint16, body []byte) error {
	req, err := raid.DecodeRejoinRaidRequest(body)
	if err != nil {
		s.logGameEvent(session, "game-raid-rejoin-body-invalid", "type", typ, "body_len", len(body), "error", err)
		return s.sendRaidCommandFailure(session, typ)
	}
	sourceID := selectedCharacterID(session)
	var state runtimeRaidState
	var ok bool
	if s.options.currentClientVersion == "official-24.9" {
		// Rejoin restores only retained membership in the current directory.
		// Validate the snapshot before any success or peer projection; a legacy
		// object must not admit an official client through the old append path.
		state, ok = s.runtimeRaidForMember(sourceID)
		if !ok || state.RaidKey != req.RaidKey || session.channel.ID < 0 || session.channel.ID > 255 || !s.currentRaidInfoVisible(session, state) {
			return s.sendRaidCommandFailure(session, typ)
		}
		if b := state.Battle; b != nil && (b.ChannelID != session.channel.ID || b.ChannelType != session.channel.Type || b.MemberAccounts[sourceID] != s.accountIDForSession(session)) {
			return s.sendRaidCommandFailure(session, typ)
		}
	} else {
		state, ok = s.rejoinRuntimeRaid(req.RaidKey, sourceID)
		if !ok {
			return s.sendRaidCommandFailure(session, typ)
		}
	}
	if err := s.sendGameUpperRawClassCodec(session, typ, []byte{1}, dnfproto.DefaultChannelClassification, true); err != nil {
		return err
	}
	if s.options.currentClientVersion == "official-24.9" {
		// A reconnect may reuse an ID and appearance revision on a new socket.
		session.raidProfileView.clear()
		for _, member := range state.Members {
			if peer, ok := s.onlineGameSession(member.CharID); ok && peer != session {
				peer.raidProfileView.forget(state, sourceID)
			}
		}
		if err := s.broadcastRuntimeRaidProjectionForJoin(state, true, sourceID); err != nil {
			return err
		}
	} else if err := s.broadcastRuntimeRaidRefresh(state); err != nil {
		return err
	}
	if s.options.currentClientVersion == "official-24.9" && state.Started && state.Battle != nil {
		// Metadata/map/timer restoration must not replay NOTI587's start
		// animation or already completed death/movie instructions.
		if err := s.sendRuntimeRaidMetadata(session, state, 2); err != nil {
			return err
		}
		if err := s.sendCurrentRaidProgressProjection(session, state, false, true); err != nil {
			return err
		}
		if err := s.sendCurrentAntonTerminalResult(session, state); err != nil {
			return err
		}
		return s.sendCurrentAntonRewardFlowProjection(session, state)
	}
	return nil
}

func (s *Service) handleOnlineRaidManagerWork(session *gameSession, typ uint16, body []byte) error {
	req, err := raid.DecodeManagerWorkRequest(body)
	if err != nil {
		s.logGameEvent(session, "game-raid-manager-body-invalid", "type", typ, "body_len", len(body), "error", err)
		return nil
	}
	// All three native fields are u32. Validate before narrowing so an
	// out-of-range member or group cannot alias a valid manager request.
	if req.MemberCharKey == 0 || req.MemberCharKey > 0xffff || req.TargetGroup > runtimeRaidMaxGroups ||
		(req.TargetGroup == 0 && req.ActionOrMode != 0) {
		return nil
	}
	sourceID := selectedCharacterID(session)
	state, ok, projectionChanged := s.moveRuntimeRaidMember(sourceID, uint16(req.MemberCharKey), byte(req.TargetGroup))
	if !ok {
		s.logGameEvent(session, "game-raid-manager-rejected",
			"type", typ,
			"source_char_id", sourceID,
			"member_char_id", req.MemberCharKey,
			"target_group", req.TargetGroup)
		return nil
	}
	// S2C669 is DoNothing. Publish roster first, then only the changed
	// live participation projection; no phase-start/reward side effects.
	if err := s.broadcastRuntimeRaidRoster(state); err != nil {
		return err
	}
	if projectionChanged {
		s.queueCurrentRaidRosterProgress(state)
	}
	return nil
}

func (s *Service) handleOnlineRaidMemberChangeState(session *gameSession, typ uint16, body []byte) error {
	req, err := raid.DecodeMemberChangeStateRequest(body)
	if err != nil {
		s.logGameEvent(session, "game-raid-member-state-body-invalid", "type", typ, "body_len", len(body), "error", err)
		return nil
	}
	sourceID := selectedCharacterID(session)
	state, ok := s.changeRuntimeRaidMemberState(sourceID, normalizeRuntimeRaidMemberState(req.State))
	if !ok {
		s.logGameEvent(session, "game-raid-member-state-ignored",
			"type", typ,
			"source_char_id", sourceID,
			"state", req.State)
		return nil
	}
	// MCP/IDA 证据显示 823 是客户端成员状态变化；可见同步走 0x24F 成员名单刷新。
	// A status notification changes no actor identity or appearance. Replaying
	// every member's mode8 here rebuilds profiles during combat and can wait on
	// dungeon locks for the entire shared preparation budget.
	return s.broadcastRuntimeRaidRoster(state)
}

func normalizeRuntimeRaidMemberState(state byte) byte {
	if state == 0 {
		return 0
	}
	return 1
}

func (s *Service) createRuntimeRaid(session *gameSession, sourceID uint16, req raid.InfoRequest) runtimeRaidState {
	members, preload := s.preloadInitialRuntimeRaidMembers(session, sourceID)
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	s.ensureRuntimeRaidMapsLocked()
	if existing := s.runtimeRaidByMemberLocked(sourceID); existing != nil && existing.Starting {
		return cloneRuntimeRaidState(*existing)
	}
	filtered := make([]runtimeRaidMemberState, 0, len(members))
	if len(members) > 0 {
		filtered = append(filtered, members[0])
	}
	if s.initialRuntimeRaidPreloadValidLocked(session, sourceID, preload) {
		for _, member := range members[1:] {
			if member.CharID == 0 || member.CharID == sourceID {
				continue
			}
			if s.runtimeRaidByMemberLocked(member.CharID) != nil {
				continue
			}
			member.SlotOrder = byte(len(filtered) % runtimeRaidGroupSize)
			filtered = append(filtered, member)
		}
	}
	s.removeRuntimeRaidMemberLocked(sourceID)
	key := s.nextRuntimeRaidKeyLocked(session, sourceID)
	state := runtimeRaidState{
		RaidKey:         key,
		LeaderID:        sourceID,
		RouteOrRaidType: req.RouteOrRaidType,
		NameBytes:       append([]byte(nil), req.NameBytes...),
		TailFlag:        req.TailFlag,
		Members:         filtered,
	}
	s.registerRuntimeRaidLocked(&state)
	return cloneRuntimeRaidState(state)
}

func (s *Service) modifyRuntimeRaidInfo(sourceID uint16, req raid.InfoRequest) (runtimeRaidState, bool) {
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	state := s.runtimeRaidByMemberLocked(sourceID)
	if state == nil || state.LeaderID != sourceID || state.Starting {
		return runtimeRaidState{}, false
	}
	state.RouteOrRaidType = req.RouteOrRaidType
	state.NameBytes = append(state.NameBytes[:0], req.NameBytes...)
	state.TailFlag = req.TailFlag
	return cloneRuntimeRaidState(*state), true
}

func (s *Service) removeRuntimeRaidMember(sourceID uint16) (runtimeRaidState, bool, bool) {
	s.raidMu.Lock()
	if existing := s.runtimeRaidByMemberLocked(sourceID); existing != nil && existing.Starting {
		s.raidMu.Unlock()
		return runtimeRaidState{}, false, false
	}
	state, removed, disbanded := s.removeRuntimeRaidMemberLocked(sourceID)
	var snapshot runtimeRaidState
	if state != nil {
		snapshot = cloneRuntimeRaidState(*state)
	}
	var others []onlinePlayerInfo
	if removed && s.onlinePlayers != nil {
		if p, found := s.onlinePlayers.PlayerForCharacter(sourceID); found && p.Instance != 0 && s.currentAntonWaitingArea(p.TownID, p.AreaID) {
			_, others = s.onlinePlayers.LeaveArea(sourceID)
		}
	}
	s.raidMu.Unlock()
	if len(others) > 0 {
		s.broadcastTownPlayerLeave(sourceID, others)
	}
	return snapshot, removed, disbanded
}

// runtimeRaidForMember 只读地取该成员所在的攻坚队快照。
func (s *Service) runtimeRaidForMember(sourceID uint16) (runtimeRaidState, bool) {
	if sourceID == 0 {
		return runtimeRaidState{}, false
	}
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	state := s.runtimeRaidByMemberLocked(sourceID)
	if state == nil || len(state.Members) == 0 {
		return runtimeRaidState{}, false
	}
	return cloneRuntimeRaidState(*state), true
}

func (s *Service) startRuntimeRaidWithEntryCost(session *gameSession) (runtimeRaidState, bool, error) {
	state, _, ok, _, err := s.startRuntimeRaidWithEntryCostDetails(session)
	return state, ok, err
}

func (s *Service) startRuntimeRaidWithEntryCostPhase(session *gameSession) (runtimeRaidState, bool, bool, error) {
	state, _, ok, consumed, err := s.startRuntimeRaidWithEntryCostDetails(session)
	return state, ok, consumed, err
}

func (s *Service) startRuntimeRaidWithEntryCostChanges(session *gameSession) (runtimeRaidState, raidEntryCostChanges, bool, error) {
	state, changes, ok, _, err := s.startRuntimeRaidWithEntryCostDetails(session)
	return state, changes, ok, err
}

func (s *Service) startRuntimeRaidWithEntryCostDetails(session *gameSession) (runtimeRaidState, raidEntryCostChanges, bool, bool, error) {
	sourceID := selectedCharacterID(session)
	s.raidMu.Lock()
	state := s.runtimeRaidByMemberLocked(sourceID)
	if state == nil || state.LeaderID != sourceID || len(state.Members) == 0 || len(state.Members) > currentRaidMemberMaximum(*state) {
		s.raidMu.Unlock()
		return runtimeRaidState{}, nil, false, false, &raidStartRejection{message: "请由团长确认攻坚队人数后开始攻坚"}
	}
	if state.Starting {
		s.raidMu.Unlock()
		return runtimeRaidState{}, nil, false, false, &raidStartRejection{message: "攻坚队正在启动，请稍候"}
	}
	if state.Started {
		if !s.currentRaidAuthenticated(session) || state.Battle == nil || state.Battle.MemberAccounts[sourceID] != s.accountIDForSession(session) || state.Battle.ChannelID != session.channel.ID || state.Battle.ChannelType != session.channel.Type {
			s.raidMu.Unlock()
			return runtimeRaidState{}, nil, false, false, nil
		}
		ok, err := s.beginCurrentAntonNextPhaseLocked(state, time.Now())
		if !ok || err != nil {
			s.raidMu.Unlock()
			return runtimeRaidState{}, nil, false, false, err
		}
		// A next-phase start never debits another ticket and therefore has no
		// entry-cost inventory delta to refresh.
		snapshot := cloneRuntimeRaidState(*state)
		s.raidMu.Unlock()
		return snapshot, nil, true, false, nil
	}
	for _, member := range state.Members {
		// A retained offline seat is not a paid admission. Bind/restore or
		// expiry must resolve it before the current aggregate is frozen.
		if seat, reserved := s.currentRaidDisconnects[member.CharID]; state.CurrentLayout && reserved && seat.Raid == state {
			s.raidMu.Unlock()
			return runtimeRaidState{}, nil, false, false, &raidStartRejection{message: "队员尚未重新连接，请等待队员归队", members: []uint16{member.CharID}}
		}
	}
	// Mark Starting under raidMu so membership cannot mutate while bounded
	// admission/entry-cost repository I/O runs without holding the global raid lock.
	raidKey := state.RaidKey
	state.Starting = true
	working := cloneRuntimeRaidState(*state)
	s.raidMu.Unlock()

	startCommitted := false
	defer func() {
		if startCommitted {
			return
		}
		s.raidMu.Lock()
		if s.raids[raidKey] == state {
			state.Starting = false
		}
		s.raidMu.Unlock()
	}()

	preserveSolo := s.options.currentClientVersion == "official-24.9" && runtimeRaidKeepsUneditedSolos(working)
	var startProjection runtimeRaidState
	if preserveSolo {
		// Automatic admission seats do not request an ordinary party. Resolve
		// actual parties and explicit recruiting placements before start changes
		// the client projection from recruiting to active.
		var intentErr error
		startProjection, intentErr = s.prepareCurrentRaidStartPartyIntent(working)
		if intentErr != nil {
			s.logGameEvent(session, "game-raid-start-party-intent-rejected", "raid_key", working.RaidKey, "reason", intentErr)
			return runtimeRaidState{}, nil, false, false, &raidStartRejection{message: "编队状态已变化，请重新确认队伍，每队最多4人", cause: intentErr}
		}
		working.Members = append([]runtimeRaidMemberState(nil), startProjection.Members...)
	}
	if normalizeRuntimeRaidMemberGroups(&working) {
		s.logGameEvent(session, "game-raid-member-groups-normalized",
			"raid_key", working.RaidKey,
			"member_count", len(working.Members),
			"source", "raid_start_default_group_assignment")
	}
	if preserveSolo {
		for i := range working.Members {
			working.Members[i].OrdinaryPartySolo = startProjection.Members[i].OrdinaryPartySolo
		}
	}
	if runtimeRaidHasOversizedGroup(working) {
		return runtimeRaidState{}, nil, false, false, &raidStartRejection{message: "每个队伍最多编入4人，请调整编队"}
	}
	seen := make(map[uint16]bool, len(working.Members))
	for _, member := range working.Members {
		if member.CharID == 0 {
			return runtimeRaidState{}, nil, false, false, &raidStartRejection{message: "攻坚队存在无效角色，请重新确认成员名单"}
		}
		if seen[member.CharID] {
			return runtimeRaidState{}, nil, false, false, &raidStartRejection{message: "攻坚队成员重复，请重新确认成员名单", members: []uint16{member.CharID}}
		}
		if member.GroupIndex > currentRaidGroupMaximum(working) {
			return runtimeRaidState{}, nil, false, false, &raidStartRejection{message: "队员组别无效，请重新调整编队", members: []uint16{member.CharID}}
		}
		seen[member.CharID] = true
	}
	battle, err := s.prepareCurrentRaidBattle(session, cloneRuntimeRaidState(working))
	if err != nil {
		return runtimeRaidState{}, nil, false, false, err
	}
	waitingScope, err := s.prepareCurrentRaidWaitingBattleScope(session, working, battle)
	if err != nil {
		return runtimeRaidState{}, nil, false, false, err
	}
	if err := s.onlinePlayers.requireRaidStartWaitingArea(waitingScope, ""); err != nil {
		return runtimeRaidState{}, nil, false, false, err
	}
	allowed := false
	var entryCostChanges raidEntryCostChanges
	if battle != nil && battle.FiendWar != nil {
		entryCostChanges, err = s.consumeCurrentFiendWarEntryChanges(session, working, battle)
		allowed = err == nil
	} else {
		entryState := cloneRuntimeRaidState(working)
		entryState.Battle = battle
		allowed, entryCostChanges, err = s.guardRaidStartEntryCostChanges(session, entryState)
	}
	if err != nil || !allowed {
		return runtimeRaidState{}, nil, false, false, err
	}
	// Normal current-client starts retain the resolved solo/explicit-placement
	// intent. Other layouts keep their historical reset after all admission gates.
	if !preserveSolo {
		resetRuntimeRaidSoloProjection(&working)
	}
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	if s.raids[raidKey] != state {
		return runtimeRaidState{}, nil, false, false, &raidStartRejection{message: "攻坚队状态已变化，请重新确认"}
	}
	liveUserStates := make(map[uint16]byte, len(state.Members))
	for _, member := range state.Members {
		liveUserStates[member.CharID] = member.UserState
	}
	for i := range working.Members {
		if userState, ok := liveUserStates[working.Members[i].CharID]; ok {
			working.Members[i].UserState = userState
		}
	}
	state.Members = working.Members
	state.Started = true
	state.Starting = false
	state.Battle = battle
	if battle != nil {
		s.onlinePlayers.bindRaidWaitingBattleInstance(waitingScope)
	}
	startCommitted = true
	return cloneRuntimeRaidState(*state), entryCostChanges, true, true, nil
}

func (s *Service) rejoinRuntimeRaid(raidKey uint32, sourceID uint16) (runtimeRaidState, bool) {
	if sourceID == 0 {
		return runtimeRaidState{}, false
	}
	s.raidMu.Lock()
	state := s.raids[raidKey]
	if state == nil || state.Starting {
		s.raidMu.Unlock()
		return runtimeRaidState{}, false
	}
	if owner := s.runtimeRaidByMemberLocked(sourceID); owner != nil {
		if owner != state {
			s.raidMu.Unlock()
			return runtimeRaidState{}, false
		}
		snapshot := cloneRuntimeRaidState(*state)
		s.raidMu.Unlock()
		return snapshot, true
	}
	// Current rejoin restores an existing member; it is never an alternate
	// way to bypass a leader's approval of a new application.
	if state.CurrentLayout || len(state.Members) >= currentRaidMemberMaximum(*state) {
		s.raidMu.Unlock()
		return runtimeRaidState{}, false
	}
	s.raidMu.Unlock()

	profile := s.loadRuntimeRaidMemberProfile(sourceID, runtimeRaidDefaultGroup, 0)

	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	if s.raids[raidKey] != state || state.Starting {
		return runtimeRaidState{}, false
	}
	if owner := s.runtimeRaidByMemberLocked(sourceID); owner != nil {
		if owner != state {
		return runtimeRaidState{}, false
	}
	} else {
		if state.CurrentLayout || len(state.Members) >= currentRaidMemberMaximum(*state) {
			return runtimeRaidState{}, false
		}
		profile.SlotOrder = nextRuntimeRaidSlot(*state, runtimeRaidDefaultGroup)
		s.appendRuntimeRaidMemberLocked(state, profile)
	}
	return cloneRuntimeRaidState(*state), true
}

func (s *Service) changeRuntimeRaidMemberState(sourceID uint16, userState byte) (runtimeRaidState, bool) {
	if sourceID == 0 {
		return runtimeRaidState{}, false
	}
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	state := s.runtimeRaidByMemberLocked(sourceID)
	if state == nil {
		return runtimeRaidState{}, false
	}
	index := runtimeRaidMemberIndex(*state, sourceID)
	if index < 0 {
		return runtimeRaidState{}, false
	}
	state.Members[index].UserState = userState
	return cloneRuntimeRaidState(*state), true
}

func (s *Service) moveRuntimeRaidMember(sourceID uint16, memberID uint16, targetGroup byte) (runtimeRaidState, bool, bool) {
	if targetGroup > runtimeRaidMaxGroups {
		return runtimeRaidState{}, false, false
	}
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	state := s.runtimeRaidByMemberLocked(sourceID)
	if state == nil || state.LeaderID != sourceID || state.Starting {
		return runtimeRaidState{}, false, false
	}
	index := runtimeRaidMemberIndex(*state, memberID)
	if index < 0 {
		return runtimeRaidState{}, false, false
	}
	// V215's RemovePartyBtn/group selector sends {0, member, 0} for
	// every member of the selected normal raid group. Zero clears only the
	// planned placement; ordinary-party and frozen battle owners stay intact.
	if targetGroup == 0 && (!state.CurrentLayout || state.RouteOrRaidType > 1) {
		return runtimeRaidState{}, false, false
	}
	if targetGroup > currentRaidGroupMaximum(*state) {
		return runtimeRaidState{}, false, false
	}
	if state.RouteOrRaidType == 2 && state.Started {
		return runtimeRaidState{}, false, false
	}
	placement := *state
	if !state.Started && runtimeRaidKeepsUneditedSolos(*state) {
		// Match the roster's live solo projection. Automatic admission seats
		// hidden as unassigned must not occupy a manually selected group.
		placement = s.currentRaidLivePartyProjection(placement)
	}
	if targetGroup != 0 && state.RouteOrRaidType != 2 && runtimeRaidGroupAssignedCount(placement, targetGroup, memberID) >= runtimeRaidGroupSize {
		return runtimeRaidState{}, false, false
	}
	if state.RouteOrRaidType == 2 {
		for i := range state.Members {
			if state.Members[i].CharID != memberID && state.Members[i].GroupIndex == targetGroup {
				state.Members[i].GroupIndex = 0
				state.Members[i].SlotOrder = 0
			}
		}
	}
	groupChanged := state.Members[index].GroupIndex != targetGroup
	state.Members[index].GroupIndex = targetGroup
	if targetGroup == 0 {
		state.Members[index].SlotOrder = 0
		state.Members[index].OrdinaryPartySolo = true
		state.Members[index].RecruitingPlacementExplicit = false
	} else {
		state.Members[index].SlotOrder = nextRuntimeRaidSlotExcluding(placement, targetGroup, memberID)
		state.Members[index].OrdinaryPartySolo = false
		if !state.Started && state.CurrentLayout && state.RouteOrRaidType <= 1 {
			state.Members[index].RecruitingPlacementExplicit = true
		}
	}
	runtimeRaidSortMembers(state.Members)
	projectionChanged := false
	if s.options.currentClientVersion == "official-24.9" && groupChanged && state.Started && state.Battle != nil && !state.Battle.TimedOut {
		if state.Battle.FiendWar == nil && (state.Battle.Mode == 1 || state.Battle.Mode == 2) {
			state.Battle.ProgressVersion++
			projectionChanged = true
		} else if entry, occupied := state.Battle.Participation[memberID]; occupied && entry.RunID != "" && entry.Phase == state.Battle.Phase && state.Battle.MemberAccounts[memberID] != "" && (state.Battle.Anton == nil || entry.Attempt == state.Battle.Anton.Epoch()) {
			state.Battle.ProgressVersion++
			projectionChanged = true
		}
	}
	return cloneRuntimeRaidState(*state), true, projectionChanged
}

func (s *Service) broadcastRuntimeRaidRefresh(state runtimeRaidState) error {
	return s.broadcastRuntimeRaidProjection(state, true)
}

func (s *Service) broadcastRuntimeRaidStartRefresh(state runtimeRaidState) error {
	if s.options.currentClientVersion != "official-24.9" {
		return s.broadcastRuntimeRaidRefresh(state)
	}
	// All members were admitted before start. Refresh category1 properties,
	// placement and committed ticket counts, not every peer's full appearance.
	// Ordinary-party formation retains its own required actor priming below.
	return s.broadcastRuntimeRaidProjectionWithAppearance(state, true, 0, false, false)
}

func (s *Service) broadcastRuntimeRaidRoster(state runtimeRaidState) error {
	return s.broadcastRuntimeRaidProjection(state, false)
}

func (s *Service) broadcastRuntimeRaidProjection(state runtimeRaidState, includeProfiles bool) error {
	return s.broadcastRuntimeRaidProjectionWithAppearance(state, includeProfiles, 0, true, false)
}

func (s *Service) broadcastRuntimeRaidJoinRefresh(state runtimeRaidState, joined uint16) error {
	return s.broadcastRuntimeRaidProjectionWithAppearance(state, true, joined, true, true)
}

func (s *Service) broadcastRuntimeRaidProjectionForJoin(state runtimeRaidState, includeProfiles bool, joined uint16) error {
	return s.broadcastRuntimeRaidProjectionWithAppearance(state, includeProfiles, joined, true, false)
}

func (s *Service) broadcastRuntimeRaidProjectionWithAppearance(
	state runtimeRaidState,
	includeProfiles bool,
	joined uint16,
	includeAppearance bool,
	refreshLeaderMetadata bool,
) error {
	profileCtx, cancelProfiles := context.WithTimeout(context.Background(), crossSceneProfileBatchTimeout(len(state.Members)))
	defer cancelProfiles()
	return s.broadcastRuntimeRaidProjectionInContext(profileCtx, state, includeProfiles, joined, includeAppearance, refreshLeaderMetadata)
}

func (s *Service) broadcastRuntimeRaidProjectionInContext(profileCtx context.Context, state runtimeRaidState, includeProfiles bool, joined uint16, includeAppearance, refreshLeaderMetadata bool) error {
	body, err := s.buildRuntimeRaidRosterBody(state)
	if err != nil {
		return err
	}
	profiles := newCurrentRaidProfileBatch(s, profileCtx)
	// Profile identity uses its bounded admitted-member memo. Inventory remains
	// a fresh committed read scoped to this broadcast.
	admission := &currentRaidAdmissionBatch{ctx: profiles.ctx}
	for _, member := range state.Members {
		session, ok := s.onlineGameSession(member.CharID)
		if !ok {
			continue
		}
		if refreshLeaderMetadata && member.CharID == state.LeaderID && member.CharID != joined &&
			s.currentRaidAdmissionVisible(session, state) {
			// Joining used to refresh only the new member's mode2 metadata.
			// The leader then retained the previous cached roster object until
			// a town round trip. Refresh that small capability projection here.
			if err := s.sendRuntimeRaidMetadata(session, state, 2); err != nil {
				s.failRuntimeRaidRecipient(session, "join_leader_metadata", err)
				continue
			}
		}
		if includeProfiles && profiles.ctx.Err() == nil {
			var actors map[uint16]bool
			if !includeAppearance {
				actors = map[uint16]bool{}
			} else if joined != 0 && member.CharID != joined {
				actors = map[uint16]bool{joined: true}
			}
			var profileErr error
			if joined != 0 {
				deferActor := uint16(0)
				if refreshLeaderMetadata && member.CharID != joined && !state.Started && !state.Starting {
					deferActor = joined
				}
				profileErr = s.sendCurrentRaidProfileDelta(session, state, profiles, actors, deferActor)
			} else {
				profileErr = s.sendCurrentRuntimeRaidProfilesWithBatchForActors(session, state, profiles, actors)
			}
			if err := profileErr; err != nil {
				s.failRuntimeRaidRecipient(session, "profiles", err)
				if !errors.Is(err, errRaidProfilePreparation) || profiles.ctx.Err() == nil {
					continue
				}
				// The preparation budget expired. The committed roster still goes out.
			}
		}
		if err := s.sendGameUpperRawClassCodec(session, raid.RaidMemberRefreshMsgID, body, 0, true); err != nil {
			s.failRuntimeRaidRecipient(session, "roster", err)
			continue
		}
		if includeProfiles {
			if err := s.sendCurrentRuntimeRaidEntryCostWithBatch(session, state, admission); err != nil {
				s.failRuntimeRaidRecipient(session, "entry_cost", err)
			}
		}
	}
	return nil
}

func (s *Service) applyRuntimeRaidParties(state runtimeRaidState) error {
	// A manual Anton phase-two start reuses the start command, but its raid
	// seats are not authority to recreate ordinary parties formed during
	// phase one. Keep their IDs, slots and live UDP transports intact.
	if b := state.Battle; s.options.currentClientVersion == "official-24.9" &&
		b != nil && b.Mode == 1 && !b.Single && b.Phase > 0 {
		return nil
	}
	// FiendWar's 1..8 placements are personal raid seats, not ordinary party
	// rows. Its only party is the temporary combat party created from the
	// confirmed source-map encounter roster. Applying this helper at raid start
	// would form one self-only ordinary party per seat (route 2 has eight
	// single-member groups), causing the local HP bar before anyone enters.
	if state.Battle != nil && state.Battle.FiendWar != nil {
		return nil
	}
	groupStates := make([]alignedcmd.PartyState, 0)
	preserved := make(map[int]bool)
	for _, group := range runtimeRaidPartyGroups(state) {
		if len(group) == 0 {
			continue
		}
		desired := runtimeRaidGroupPartyState(state, group)
		partyState, kept := s.matchPreformedRuntimeRaidParty(state, desired)
		replaced := kept
		if !kept {
			partyState, replaced = s.replaceManagedRuntimeParty(desired)
		}
		preserved[partyState.PartyID] = kept
		if !replaced {
			return fmt.Errorf("raid party group could not be applied through runtime party manager")
		}
		groupStates = append(groupStates, partyState)
	}
	// Any prior ordinary party that still has non-raid survivors was changed by
	// the central manager while group members moved. Refresh its projections
	// from manager snapshots before writing any client-facing raid roster.
	s.publishAllManagedRuntimeParties()
	for _, partyState := range groupStates {
		for _, member := range runtimePartyMembers(partyState) {
			session, ok := s.onlineGameSession(member.UserID)
			if !ok {
				continue
			}
			var err error
			if preserved[partyState.PartyID] {
				err = s.sendRuntimePartyRosterRefresh(session, partyState, "raid_start_existing_party")
			} else {
				err = s.sendRuntimePartySnapshot(session, partyState)
			}
			if err != nil {
				s.failRuntimeRaidRecipient(session, "party_snapshot", err)
			}
		}
	}
	return nil
}

type initialRuntimeRaidPreload struct {
	hasLeaderIdentity bool
	leaderIdentity    boundGameSessionCharacter
	hasManagedParty   bool
	managedPartyID    uint16
	managedPartyRev   uint64
	cachedPartyID     int
	cachedMemberIDs   []uint16
	memberIdentities  map[uint16]boundGameSessionCharacter
}

func (s *Service) preloadInitialRuntimeRaidMembers(session *gameSession, sourceID uint16) ([]runtimeRaidMemberState, initialRuntimeRaidPreload) {
	preload := initialRuntimeRaidPreload{}
	if session != nil {
		if id, bound := s.boundGameSessionCharacterSnapshot(session); bound && id.character == sourceID {
			preload.hasLeaderIdentity = true
			preload.leaderIdentity = id
		}
	}
	if manager := s.runtimePartyManagerForService(); manager != nil && sourceID != 0 {
		if snap, found := manager.SnapshotByUser(sourceID, 0); found {
			preload.hasManagedParty = true
			preload.managedPartyID = snap.ID
			preload.managedPartyRev = snap.MembershipRevision
		}
	}
	state := runtimePartyStateSnapshot(session)
	preload.cachedPartyID = state.PartyID
	partyMembers := runtimePartyMembers(state)
	preload.cachedMemberIDs = make([]uint16, 0, len(partyMembers))
	for _, member := range partyMembers {
		preload.cachedMemberIDs = append(preload.cachedMemberIDs, member.UserID)
	}
	members := []runtimeRaidMemberState{s.loadRuntimeRaidMemberProfile(sourceID, runtimeRaidDefaultGroup, 0)}
	for _, member := range partyMembers {
		if member.UserID == 0 || member.UserID == sourceID || len(members) >= raid.MaxAttackPartyMembers {
			continue
		}
		if id, ok := s.onlineGameSessionCharacterSnapshot(member.UserID); ok {
			if preload.memberIdentities == nil {
				preload.memberIdentities = make(map[uint16]boundGameSessionCharacter)
			}
			preload.memberIdentities[member.UserID] = id
		}
		members = append(members, s.loadRuntimeRaidMemberProfile(member.UserID, runtimeRaidDefaultGroup, byte(len(members)%runtimeRaidGroupSize)))
	}
	return members, preload
}

func (s *Service) initialRuntimeRaidPreloadValidLocked(session *gameSession, sourceID uint16, preload initialRuntimeRaidPreload) bool {
	if preload.hasLeaderIdentity && !s.boundGameSessionCharacterCurrent(preload.leaderIdentity) {
		return false
	}
	if manager := s.runtimePartyManagerForService(); manager != nil && sourceID != 0 {
		liveSnap, liveManaged := manager.SnapshotByUser(sourceID, 0)
		if preload.hasManagedParty {
			if !liveManaged || liveSnap.ID != preload.managedPartyID || liveSnap.MembershipRevision != preload.managedPartyRev {
				return false
			}
		} else if liveManaged {
			return false
		}
	}
	liveCached := runtimePartyStateSnapshot(session)
	if liveCached.PartyID != preload.cachedPartyID {
		return false
	}
	liveCachedMembers := runtimePartyMembers(liveCached)
	if len(liveCachedMembers) != len(preload.cachedMemberIDs) {
		return false
	}
	for i, member := range liveCachedMembers {
		if member.UserID != preload.cachedMemberIDs[i] {
			return false
		}
	}
	for _, identity := range preload.memberIdentities {
		if !s.boundGameSessionCharacterCurrent(identity) {
			return false
		}
	}
	return true
}

func (s *Service) anyStartingRuntimeRaidMemberLocked(ids ...uint16) bool {
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if raid := s.runtimeRaidByMemberLocked(id); raid != nil && raid.Starting {
			return true
		}
	}
	return false
}

func (s *Service) anyStartingRuntimeRaidMember(ids ...uint16) bool {
	if s == nil || len(ids) == 0 {
		return false
	}
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	if s.anyStartingRuntimeRaidMemberLocked(ids...) {
		return true
	}
	if manager := s.runtimePartyManagerForService(); manager != nil {
		for _, id := range ids {
			if id == 0 {
				continue
			}
			if snap, found := manager.SnapshotByUser(id, 0); found {
				for _, m := range snap.Members {
					if raid := s.runtimeRaidByMemberLocked(m.UserID); raid != nil && raid.Starting {
						return true
					}
				}
			}
		}
	}
	return false
}

// runPartyMutationWithoutStartingRaid enforces the raid Starting freeze across
// ordinary-party manager mutations while preserving the raidMu -> manager.mu
// lock order. Mutations are pure in-memory operations with zero DB/wire I/O.
func (s *Service) runPartyMutationWithoutStartingRaid(ids []uint16, mutate func() party.RuntimePartyResult) (party.RuntimePartyResult, bool) {
	if s == nil {
		return mutate(), true
	}
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	if s.anyStartingRuntimeRaidMemberLocked(ids...) {
		return party.RuntimePartyResult{Reason: "raid_starting"}, false
	}
	if manager := s.runtimePartyManagerForService(); manager != nil {
		for _, id := range ids {
			if id == 0 {
				continue
			}
			if snap, found := manager.SnapshotByUser(id, 0); found {
				for _, m := range snap.Members {
					if raid := s.runtimeRaidByMemberLocked(m.UserID); raid != nil && raid.Starting {
						return party.RuntimePartyResult{Reason: "raid_starting"}, false
					}
				}
			}
		}
	}
	return mutate(), true
}

func (s *Service) initialRuntimeRaidMembersLocked(session *gameSession, sourceID uint16) []runtimeRaidMemberState {
	members, _ := s.preloadInitialRuntimeRaidMembers(session, sourceID)
	return members
}

func (s *Service) loadRuntimeRaidMemberProfile(charID uint16, group byte, slot byte) runtimeRaidMemberState {
	member := runtimeRaidMemberState{
		CharID:     charID,
		Name:       csharpSelectCharacterName(charID),
		GroupIndex: group,
		SlotOrder:  slot,
		UserState:  1,
		HPPercent:  100,
		MPPercent:  100,
	}
	if repos, ok := s.repositoryGroup(); ok && repos.Character != nil {
		ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
		defer cancel()
		if character, found, err := repos.Character.Load(ctx, strconv.Itoa(int(charID))); err == nil && found {
			member.Name = character.Name
			member.Job = byte(numericCharacterStat(character.Job))
			member.GrowType = characterGrowTypeByte(character)
			member.Level = uint32(rosterLevel(character))
		}
	}
	return member
}

func (s *Service) newRuntimeRaidMemberLocked(charID uint16, group byte, slot byte) runtimeRaidMemberState {
	return s.loadRuntimeRaidMemberProfile(charID, group, slot)
}

func (s *Service) sendRaidCommandFailure(session *gameSession, typ uint16) error {
	return s.sendGameUpperRawClassCodec(session, typ, []byte{0, runtimeRaidFailureCode}, dnfproto.DefaultChannelClassification, true)
}

func (s *Service) ensureRuntimeRaidMapsLocked() {
	if s.raids == nil {
		s.raids = make(map[uint32]*runtimeRaidState)
	}
	if s.raidKeyByMember == nil {
		s.raidKeyByMember = make(map[uint16]uint32)
		// A service can be initialized with an existing set of live owners.
		// Build once; subsequent hits and misses never scan other raids.
		for key, state := range s.raids {
			if state == nil || state.RaidKey != key || key == 0 {
				continue
			}
			for _, member := range state.Members {
				if member.CharID != 0 {
					s.raidKeyByMember[member.CharID] = key
				}
			}
		}
	}
}

// Callers have resolved any prior membership and reserved an unused raid key.
func (s *Service) registerRuntimeRaidLocked(state *runtimeRaidState) {
	s.ensureRuntimeRaidMapsLocked()
	s.raids[state.RaidKey] = state
	for _, member := range state.Members {
		s.raidKeyByMember[member.CharID] = state.RaidKey
	}
	state.rosterGeneration++
}

func (s *Service) appendRuntimeRaidMemberLocked(state *runtimeRaidState, member runtimeRaidMemberState) {
	s.ensureRuntimeRaidMapsLocked()
	state.Members = append(state.Members, member)
	s.raidKeyByMember[member.CharID] = state.RaidKey
	state.rosterGeneration++
}

func (s *Service) nextRuntimeRaidKeyLocked(session *gameSession, sourceID uint16) uint32 {
	channelID := uint32(0)
	if session != nil {
		channelID = uint32(uint16(session.channel.ID))
	}
	prefix := channelID << 16
	if s.options.currentClientVersion == "official-24.9" {
		// Current 02024200 checks bits16..23 against global56A1E80
		// (CHANNELINFO field8: selected channel), and bits24..31 against
		// global56A1E74 (field7: advertised server) before parsing 591.
		prefix = channelID<<16 | uint32(s.channelAdvertiseID())<<24
	}
	base := prefix | uint32(sourceID)
	if base != 0 {
		if _, exists := s.raids[base]; !exists {
			return base
		}
	}
	for {
		s.nextRaidSeq++
		key := prefix | uint32(uint16(s.nextRaidSeq))
		if key == 0 {
			continue
		}
		if _, exists := s.raids[key]; !exists {
			return key
		}
	}
}

func (s *Service) runtimeRaidByMemberLocked(charID uint16) *runtimeRaidState {
	if charID == 0 || len(s.raids) == 0 {
		return nil
	}
	if s.raidKeyByMember == nil {
		s.ensureRuntimeRaidMapsLocked()
	}
	if key, found := s.raidKeyByMember[charID]; found {
		state := s.raids[key]
		if state != nil && state.RaidKey == key && runtimeRaidMemberIndex(*state, charID) >= 0 {
			return state
		}
		delete(s.raidKeyByMember, charID)
	}
	// Self-heal if a caller or test fixture mutated s.raids or state.Members
	// outside the index helpers. Normal member lookups hit O(1) above.
	for key, state := range s.raids {
		if state != nil && state.RaidKey == key && runtimeRaidMemberIndex(*state, charID) >= 0 {
			s.raidKeyByMember[charID] = key
			return state
		}
	}
	return nil
}

func (s *Service) removeRuntimeRaidMemberLocked(charID uint16) (*runtimeRaidState, bool, bool) {
	state := s.runtimeRaidByMemberLocked(charID)
	if state == nil {
		return nil, false, false
	}
	next := state.Members[:0]
	removed := false
	for _, member := range state.Members {
		if member.CharID == charID {
			removed = true
			continue
		}
		next = append(next, member)
	}
	if !removed {
		return state, false, false
	}
	if b := state.Battle; b != nil && b.FiendWar != nil {
		f := b.FiendWar.Clone()
		delete(f.MemberAreas, charID)
		delete(f.RecoveryUntil, charID)
		delete(f.GroupAreas, b.MemberGroups[charID])
		b.FiendWar = f
		b.ProgressVersion++
	}
	state.Members = next
	delete(s.raidKeyByMember, charID)
	state.rosterGeneration++
	if len(state.Members) == 0 {
		delete(s.raids, state.RaidKey)
		return nil, true, true
	}
	// The roster mutation is a projection revision. Subscribers queued after
	// this commit can now remove the departed member's 584 row from their own
	// cached previous snapshot.
	if state.Battle != nil {
		state.Battle.ProgressVersion++
	}
	if state.LeaderID == charID || runtimeRaidMemberIndex(*state, state.LeaderID) < 0 {
		state.LeaderID = state.Members[0].CharID
	}
	return state, true, false
}

func runtimeRaidMemberRefresh(state runtimeRaidState) raid.MemberRefresh {
	members := append([]runtimeRaidMemberState(nil), state.Members...)
	runtimeRaidSortMembers(members)
	out := raid.MemberRefresh{RaidKey: state.RaidKey, Members: make([]raid.MemberRecord, 0, len(members))}
	for _, member := range members {
		out.Members = append(out.Members, raid.MemberRecord{
			CharKey:           member.CharID,
			Field4:            member.UserState,
			Name:              member.Name,
			Field40:           member.Job,
			Field44:           member.GrowType,
			GroupIndex:        member.GroupIndex,
			SlotOrder:         member.SlotOrder,
			Field48:           member.Level,
			Field52:           0,
			Field53:           0,
			Field56:           0,
			Field60:           0,
			Field64:           0,
			Field66BoolSource: boolUint32(member.CharID == state.LeaderID),
		})
	}
	return out
}

func runtimeRaidPartyGroups(state runtimeRaidState) [][]runtimeRaidMemberState {
	members := append([]runtimeRaidMemberState(nil), state.Members...)
	runtimeRaidSortMembers(members)
	groups := make([][]runtimeRaidMemberState, 0, runtimeRaidMaxGroups)
	byGroup := make(map[byte][]runtimeRaidMemberState)
	for _, member := range members {
		if runtimeRaidKeepsUneditedSolos(state) && member.OrdinaryPartySolo {
			continue
		}
		group := member.GroupIndex
		if group == 0 {
			group = runtimeRaidDefaultGroup
		}
		member.GroupIndex = group
		byGroup[group] = append(byGroup[group], member)
	}
	keys := make([]int, 0, len(byGroup))
	for group := range byGroup {
		keys = append(keys, int(group))
	}
	sort.Ints(keys)
	for _, key := range keys {
		groups = append(groups, byGroup[byte(key)])
	}
	return groups
}

func runtimeRaidKeepsUneditedSolos(state runtimeRaidState) bool {
	return state.CurrentLayout && state.RouteOrRaidType <= 1 && state.CurrentUIFlags[0] == 0
}

func runtimeRaidMemberReservesOrdinaryGroup(state runtimeRaidState, member runtimeRaidMemberState) bool {
	return !runtimeRaidKeepsUneditedSolos(state) || !member.OrdinaryPartySolo || member.RecruitingPlacementExplicit
}

// GroupIndex 0 is normalized only for admission's canonical seat identity.
// A concrete seat alone never requests an ordinary party: normal current-client
// starts independently retain the resolved solo/explicit-placement intent.
func normalizedRuntimeRaidGroup(group byte) byte {
	if group == 0 {
		return runtimeRaidDefaultGroup
	}
	return group
}

func runtimeRaidGroupAssignedCount(state runtimeRaidState, group byte, exclude uint16) int {
	count := 0
	for _, member := range state.Members {
		if member.CharID == exclude {
			continue
		}
		if !runtimeRaidMemberReservesOrdinaryGroup(state, member) {
			continue
		}
		if normalizedRuntimeRaidGroup(member.GroupIndex) == group {
			count++
		}
	}
	return count
}

func nextRuntimeRaidMemberPlacement(state runtimeRaidState, exclude uint16) (byte, byte, bool) {
	maxGroup, groupCapacity := runtimeRaidMemberPlacementLimits(state)
	for group := byte(1); group <= maxGroup; group++ {
		if runtimeRaidGroupAssignedCount(state, group, exclude) >= groupCapacity {
			continue
		}
		used := make(map[byte]bool)
		for _, member := range state.Members {
			if member.CharID == exclude || member.GroupIndex == 0 || normalizedRuntimeRaidGroup(member.GroupIndex) != group {
				continue
			}
			used[member.SlotOrder] = true
		}
		for slot := byte(0); int(slot) < groupCapacity; slot++ {
			if !used[slot] {
				return group, slot, true
			}
		}
	}
	return 0, 0, false
}

func (s *Service) appendRuntimeRaidMemberWithLegalGroupLocked(state *runtimeRaidState, member runtimeRaidMemberState) (runtimeRaidMemberState, bool) {
	if state == nil {
		return runtimeRaidMemberState{}, false
	}
	group, slot, ok := nextRuntimeRaidMemberPlacement(*state, member.CharID)
	if !ok {
		return runtimeRaidMemberState{}, false
	}
	member.GroupIndex, member.SlotOrder = group, slot
	s.appendRuntimeRaidMemberLocked(state, member)
	return member, true
}

func normalizeRuntimeRaidMemberGroups(state *runtimeRaidState) bool {
	if state == nil {
		return false
	}
	changed := false
	for i := range state.Members {
		if state.Members[i].OrdinaryPartySolo {
			state.Members[i].OrdinaryPartySolo = false
			changed = true
		}
		if state.Members[i].GroupIndex != 0 {
			continue
		}
		group, slot, ok := nextRuntimeRaidMemberPlacement(*state, state.Members[i].CharID)
		if !ok {
			continue
		}
		state.Members[i].GroupIndex, state.Members[i].SlotOrder = group, slot
		changed = true
	}
	return changed
}
func runtimeRaidMemberPlacementLimits(state runtimeRaidState) (byte, int) {
	// Route 2 uses eight single-member groups; Anton/Luke use four slots.
	if state.RouteOrRaidType == 2 {
		return 8, 1
	}
	return currentRaidGroupMaximum(state), runtimeRaidGroupSize
}

// planRuntimeRaidGroupSynchronization computes the complete live-member
// placement on a copy. It never changes Battle.MemberGroups, which is the
// reward-frozen admission set. Raw group 0 is a real pending placement: it is
// materialized in the anchor group, including when the normalized group already
// matches, and occupies capacity while being planned.
func planRuntimeRaidGroupSynchronization(raid runtimeRaidState, party alignedcmd.PartyState, newlyFormed ...bool) ([]runtimeRaidMemberState, bool) {
	if raid.Started && raid.CurrentLayout && raid.RouteOrRaidType <= 1 {
		return planStartedRaidOrdinaryPartyGroup(raid, party, newlyFormed...)
	}
	members := runtimePartyMembers(party)
	if party.UserID == 0 || len(members) < 2 {
		return nil, false
	}
	maximum, capacity := runtimeRaidMemberPlacementLimits(raid)
	if capacity < len(members) {
		return nil, false
	}
	anchorIndex := runtimeRaidMemberIndex(raid, party.UserID)
	if anchorIndex < 0 {
		return nil, false
	}
	anchorGroup := normalizedRuntimeRaidGroup(raid.Members[anchorIndex].GroupIndex)
	partyIDs := make(map[uint16]bool, len(members))
	for _, member := range members {
		partyIDs[member.UserID] = true
	}
	if runtimeRaidKeepsUneditedSolos(raid) && len(newlyFormed) > 0 && newlyFormed[0] && !raid.Members[anchorIndex].RecruitingPlacementExplicit {
		anchorGroup = 0
		for group := byte(1); group <= maximum; group++ {
			reserved := 0
			for _, member := range raid.Members {
				if !partyIDs[member.CharID] && runtimeRaidMemberReservesOrdinaryGroup(raid, member) && normalizedRuntimeRaidGroup(member.GroupIndex) == group {
					reserved++
				}
			}
			if reserved == 0 {
				anchorGroup = group
				break
			}
		}
	}
	if anchorGroup < 1 || anchorGroup > maximum {
		return nil, false
	}
	occupied := runtimeRaidGroupAssignedCount(raid, anchorGroup, 0)
	moversToAdd := 0
	for _, member := range members {
		index := runtimeRaidMemberIndex(raid, member.UserID)
		if index < 0 {
			return nil, false
		}
		if normalizedRuntimeRaidGroup(raid.Members[index].GroupIndex) != anchorGroup {
			moversToAdd++
		}
	}
	if occupied+moversToAdd > capacity {
		return nil, false
	}
	used := make(map[byte]bool)
	for _, member := range raid.Members {
		if partyIDs[member.CharID] || !runtimeRaidMemberReservesOrdinaryGroup(raid, member) || normalizedRuntimeRaidGroup(member.GroupIndex) != anchorGroup {
			continue
		}
		if int(member.SlotOrder) < capacity {
			used[member.SlotOrder] = true
		}
	}
	candidate := append([]runtimeRaidMemberState(nil), raid.Members...)
	changed := false
	nextSlot := func() (byte, bool) {
		for slot := byte(0); int(slot) < capacity; slot++ {
			if !used[slot] {
				used[slot] = true
				return slot, true
			}
		}
		return 0, false
	}
	for _, member := range members {
		index := runtimeRaidMemberIndex(raid, member.UserID)
		if index < 0 {
			return nil, false
		}
		rawGroup := candidate[index].GroupIndex
		rawSlot := candidate[index].SlotOrder
		if candidate[index].OrdinaryPartySolo {
			candidate[index].OrdinaryPartySolo = false
			changed = true
		}
		if rawGroup == anchorGroup && int(rawSlot) < capacity && !used[rawSlot] {
			used[rawSlot] = true
			continue
		}
		slot, ok := nextSlot()
		if !ok {
			return nil, false
		}
		candidate[index].GroupIndex, candidate[index].SlotOrder = anchorGroup, slot
		changed = true
	}
	if !changed {
		return nil, false
	}
	return candidate, true
}
func currentRaidMemberActiveForPartySync(raid *runtimeRaidState, charID uint16) bool {
	if raid == nil || raid.Battle == nil {
		return false
	}
	entry, occupied := raid.Battle.Participation[charID]
	if !occupied || entry.RunID == "" || entry.Phase != raid.Battle.Phase || raid.Battle.MemberAccounts[charID] == "" {
		return false
	}
	return raid.Battle.Anton == nil || entry.Attempt == raid.Battle.Anton.Epoch()
}

// synchronizeOrdinaryPartyRaidGroups materializes the accepted ordinary party
// as one legal raid attack group when every member belongs to the same raid.
// The anchor keeps its explicit group; the full placement is planned on a copy
// before any live member changes. Frozen Battle.MemberGroups and members with
// active dungeon participation are never changed here.
func (s *Service) synchronizeOrdinaryPartyRaidGroups(partyState alignedcmd.PartyState, source string, expected party.RuntimePartySnapshot) bool {
	if s == nil || s.options.currentClientVersion != "official-24.9" || partyState.PartyID <= 0 || partyState.UserID == 0 {
		return false
	}
	manager := s.runtimePartyManagerForService()
	if int(expected.ID) != partyState.PartyID || expected.Leader != partyState.UserID || manager.WithSnapshot(expected, func() error { return nil }) != nil {
		return false
	}
	members := runtimePartyMembers(partyState)
	if len(members) != len(expected.Members) || len(members) < 2 {
		return false
	}
	for i, member := range runtimePartyMembers(expected.StateFor(expected.Leader)) {
		if member.UserID != members[i].UserID || member.Slot != members[i].Slot {
			return false
		}
	}
	// Party membership owns the solo marker independently of whether this
	// party can be materialized as one raid attack group. Refresh before any
	// group-sync eligibility check so a valid join cannot leave a stale chip.
	soloSnapshots := s.updateCurrentRaidSoloForPartyMembers(
		runtimePartySoloMemberIDs(alignedcmd.PartyState{}, partyState),
		false,
	)
	groupBroadcasted := false
	var committedRaidKey uint32
	defer func() {
		if groupBroadcasted && committedRaidKey != 0 {
			filtered := soloSnapshots[:0]
			for _, snapshot := range soloSnapshots {
				if snapshot.RaidKey != committedRaidKey {
					filtered = append(filtered, snapshot)
				}
			}
			soloSnapshots = filtered
		}
		s.broadcastCurrentRaidSoloSnapshots(soloSnapshots, "ordinary_party_join:"+source)
	}()
	accounts := make(map[uint16]string, len(members))
	for _, member := range members {
		session, ok := s.onlineGameSession(member.UserID)
		if !ok || session == nil {
			return false
		}
		identity, current := s.boundGameSessionCharacterSnapshot(session)
		if !current || identity.character != member.UserID || s.sessionHasActiveDungeonRuntime(session) {
			return false
		}
		account := s.accountIDForSession(session)
		if account == "" {
			return false
		}
		accounts[member.UserID] = account
	}
	s.raidMu.Lock()
	raid := s.runtimeRaidByMemberLocked(partyState.UserID)
	if raid == nil || raid.Starting {
		s.raidMu.Unlock()
		return false
	}
	for _, member := range members {
		if s.runtimeRaidByMemberLocked(member.UserID) != raid || currentRaidMemberActiveForPartySync(raid, member.UserID) {
			s.raidMu.Unlock()
			return false
		}
		if raid.Battle != nil {
			if frozenAccount := raid.Battle.MemberAccounts[member.UserID]; frozenAccount != "" && frozenAccount != accounts[member.UserID] {
				s.raidMu.Unlock()
				return false
			}
		}
	}
	planning := s.currentRaidLivePartyProjection(cloneRuntimeRaidState(*raid))
	candidate, ok := planRuntimeRaidGroupSynchronization(planning, partyState, len(expected.Members) == 2)
	if !ok {
		s.raidMu.Unlock()
		return false
	}
	partyMemberIDs := make(map[uint16]bool, len(members))
	for _, member := range members {
		partyMemberIDs[member.UserID] = true
	}
	for i := range candidate {
		if !partyMemberIDs[candidate[i].CharID] {
			// Live solo flags are planning input only for unrelated members;
			// an ordinary-party join must not commit their presentation state.
			candidate[i] = raid.Members[i]
		}
	}
	// Keep the manager revision stable only for this short raid-state commit.
	// An older two-member join result cannot split a newer three-member party.
	if manager.WithSnapshot(expected, func() error {
		raid.Members = candidate
		return nil
	}) != nil {
		s.raidMu.Unlock()
		return false
	}
	committedRaidKey = raid.RaidKey
	snapshot := cloneRuntimeRaidState(*raid)
	s.raidMu.Unlock()
	var anchorSession *gameSession
	if anchor, found := s.onlineGameSession(partyState.UserID); found {
		anchorSession = anchor
		s.logGameEvent(anchor, "game-party-raid-groups-synchronized",
			"source", source,
			"party_id", partyState.PartyID,
			"raid_key", snapshot.RaidKey,
			"anchor_group", normalizedRuntimeRaidGroup(snapshot.Members[runtimeRaidMemberIndex(snapshot, partyState.UserID)].GroupIndex),
			"member_count", len(members))
	}
	err := s.broadcastRuntimeRaidRoster(snapshot)
	groupBroadcasted = true
	if err != nil && anchorSession != nil {
		s.logGameEvent(anchorSession, "game-party-raid-groups-sync-broadcast-failed",
			"source", source,
			"raid_key", snapshot.RaidKey,
			"error", err)
	}
	return true
}
func runtimeRaidHasOversizedGroup(state runtimeRaidState) bool {
	counts := make(map[byte]int)
	for _, member := range state.Members {
		if runtimeRaidKeepsUneditedSolos(state) && member.OrdinaryPartySolo {
			continue
		}
		group := member.GroupIndex
		if group == 0 {
			group = runtimeRaidDefaultGroup
		}
		counts[group]++
		if counts[group] > currentRaidGroupCapacity(state) {
			return true
		}
	}
	return false
}

func runtimeRaidGroupPartyState(state runtimeRaidState, members []runtimeRaidMemberState) alignedcmd.PartyState {
	leaderID := members[0].CharID
	partyState := alignedcmd.PartyState{
		PartyID:    int(state.RaidKey&0xffff) + int(members[0].GroupIndex)*1000,
		IsLeader:   true,
		UserID:     leaderID,
		UserState:  1,
		NameBytes:  append([]byte(nil), state.NameBytes...),
		MaxMembers: runtimeRaidGroupSize,
		Members:    make([]alignedcmd.PartyMemberState, 0, len(members)),
	}
	if len(partyState.NameBytes) == 0 {
		partyState.NameBytes = []byte("raid")
	}
	for _, member := range members {
		slot := byte(0)
		if runtimeRaidKeepsUneditedSolos(state) {
			slot = member.SlotOrder
		}
		partyState.Members = append(partyState.Members, alignedcmd.PartyMemberState{
			UserID:    member.CharID,
			Slot:      slot,
			UserState: firstByte(member.UserState, 1),
			HPPercent: firstByte(member.HPPercent, 100),
			MPPercent: firstByte(member.MPPercent, 100),
		})
	}
	return partyState
}

func runtimeRaidMemberIndex(state runtimeRaidState, charID uint16) int {
	for i, member := range state.Members {
		if member.CharID == charID {
			return i
		}
	}
	return -1
}

func nextRuntimeRaidSlot(state runtimeRaidState, group byte) byte {
	return nextRuntimeRaidSlotExcluding(state, group, 0)
}

func nextRuntimeRaidSlotExcluding(state runtimeRaidState, group byte, exclude uint16) byte {
	used := make(map[byte]bool)
	for _, member := range state.Members {
		if member.CharID == exclude || member.GroupIndex != group || !runtimeRaidMemberReservesOrdinaryGroup(state, member) {
			continue
		}
		used[member.SlotOrder] = true
	}
	for i := byte(0); i < runtimeRaidGroupSize; i++ {
		if !used[i] {
			return i
		}
	}
	return runtimeRaidGroupSize - 1
}

func runtimeRaidSortMembers(members []runtimeRaidMemberState) {
	sort.SliceStable(members, func(i, j int) bool {
		leftGroup := raidSortGroup(members[i].GroupIndex)
		rightGroup := raidSortGroup(members[j].GroupIndex)
		if leftGroup != rightGroup {
			return leftGroup < rightGroup
		}
		if members[i].SlotOrder != members[j].SlotOrder {
			return members[i].SlotOrder < members[j].SlotOrder
		}
		return members[i].CharID < members[j].CharID
	})
}

func raidSortGroup(group byte) int {
	if group == 0 {
		return 1000
	}
	return int(group)
}

func cloneRuntimeRaidState(state runtimeRaidState) runtimeRaidState {
	state.NameBytes = append([]byte(nil), state.NameBytes...)
	state.Members = append([]runtimeRaidMemberState(nil), state.Members...)
	state.Battle = cloneRuntimeRaidBattle(state.Battle)
	return state
}

func boolUint32(value bool) uint32 {
	if value {
		return 1
	}
	return 0
}

func firstByte(value byte, fallback byte) byte {
	if value != 0 {
		return value
	}
	return fallback
}
