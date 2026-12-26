package dnfbridge

import (
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/party"
)

// A retained singleton is eligible only when another member left this
// particular run. Neither a one-member lobby nor old actor keys prove that.
type dungeonSoloAfterExit struct {
	runtime  *runtimeDungeonState
	expected party.RuntimePartySnapshot
}

func (instance *dungeonPartyInstance) recordSoloAfterExit(departing uint16, result party.RuntimePartyResult) {
	if result.Previous == nil || len(result.Previous.Members) != 2 || result.Party.ID != instance.key.PartyID ||
		len(result.Party.Members) != 1 || instance.entryPartyCount <= 1 {
		return
	}
	survivor := result.Party.Members[0]
	if survivor.UserID == departing || survivor.UserID != result.Party.Leader || survivor.SessionGeneration == 0 {
		return
	}
	instance.mu.Lock()
	defer instance.mu.Unlock()
	if r := instance.memberRuntimes[survivor.UserID]; r != nil {
		instance.soloAfterExit = &dungeonSoloAfterExit{runtime: r, expected: result.Party}
	}
}

// Caller still owns dungeon.mu. releasePartyDungeonInstance will remove both
// the runtime association and the last member before the manager commit.
func (s *Service) completedSoloReturnLocked(session *gameSession, runtime *runtimeDungeonState) *dungeonSoloAfterExit {
	instance := runtime.partyInstance
	if s.options.currentClientVersion != "official-24.9" || instance == nil || instance.entryPartyCount <= 1 ||
		(runtime.townReturnRequestMsgID != uint16(dnfenum.CmdPacketEplpCommand) && runtime.townReturnRequestMsgID != uint16(dnfenum.CmdPacketBack2Village)) ||
		!currentOrdinaryCompletedTownExitOwner(session, runtime) || runtime.guildPractice != nil ||
		runtime.raidDeadlineReturn != nil || runtime.raidClosedMapReturn != nil || runtime.raidTablePartyReturn != nil || runtime.fiendWarRetreatKeepsParty ||
		instance.key.RaidKey != 0 || instance.key.RaidInstanceID != "" || instance.key.RaidRunID != "" ||
		isCurrentFiendWarChannel(session) || currentSingleAntonUsesRaidRewards(runtime) {
		return nil
	}
	if _, raidChannel := currentRaidRouteForChannel(int(session.channel.Type)); raidChannel {
		return nil
	}
	uid := session.selectedCharacterID
	instance.mu.Lock()
	defer instance.mu.Unlock()
	solo := instance.soloAfterExit
	if solo == nil || solo.runtime != runtime || solo.expected.Leader != uid || len(instance.members) != 1 ||
		instance.sessions[uid] != session || instance.memberRuntimes[uid] != runtime {
		return nil
	}
	return solo
}

func (s *Service) retireCompletedDungeonSolo(session *gameSession, instance *dungeonPartyInstance, solo *dungeonSoloAfterExit) bool {
	if solo == nil || instance == nil || solo.expected.ID != instance.key.PartyID || s.currentAntonWaitingAreaPresence(session) {
		return false
	}
	expected := solo.expected
	member := expected.Members[0]
	identity, ok := s.boundGameSessionCharacterSnapshot(session)
	if !ok || identity.character != member.UserID || identity.generation != member.SessionGeneration {
		return false
	}
	if _, inRaid := s.runtimeRaidForMember(identity.character); inRaid {
		return false
	}
	manager := s.runtimePartyManagerForService()
	cycle := s.currentPartyDungeonLoadingCycle(expected.ID)
	if !s.withCurrentDungeonPartyRetirement(identity, instance, func() bool {
		proof := session.dungeon.partyRetirement
		return session.dungeon.runtime == nil && proof.instance == instance && proof.token == session.dungeon.runToken &&
			manager.RetireSnapshot(expected)
	}) {
		return false
	}
	s.retireDisbandedPartyLoadingCycle(expected.ID, cycle)
	s.clearRuntimePartyProjection(identity.character, identity.generation)
	s.closeRuntimePartyUDPRelay(int(expected.ID))
	s.forgetRetiredDungeonPartyRunKey(identity, expected.ID)
	// The manager has committed. A failed socket must not replay the retirement
	// or prevent the ordinary return from rebuilding town presence.
	if err := s.sendRuntimePartyDeparture(session, expected.StateFor(identity.character)); err != nil {
		s.logGameEvent(session, "game-dungeon-solo-return-departure-failed", "char_id", identity.character, "party_id", expected.ID, "error", err)
	}
	return true
}
