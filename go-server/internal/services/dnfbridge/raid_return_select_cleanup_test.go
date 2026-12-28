package dnfbridge

import (
	"bytes"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/raid"
)

func TestReturnSelectInTerminalRaidReleasesSeatImmediatelyAndAllowsNewRaidOnOtherChannel(t *testing.T) {
	s, leader, member, _, _, state := prepareApprovedCurrentRaid(t)
	q := newFakeCurrentDungeonDeathTimerQueue()
	s.gameplayTimers = q
	completedAt := q.Now()

	// Simulate a completed final-phase Anton raid (Phase 1 cleared) on channel 23.
	s.raidMu.Lock()
	live := s.raids[state.RaidKey]
	live.Started = true
	live.Battle = &runtimeRaidBattle{
		InstanceID:       "anton-terminal-return-select-test",
		Mode:             1,
		Phase:            1,
		PhaseCompleted:   true,
		PhaseCompletedAt: completedAt,
		ChannelID:        leader.channel.ID,
		ChannelType:      leader.channel.Type,
		Configuration:    raid.BattleConfiguration{DisconnectWaitSeconds: 300},
		MemberAccounts: map[uint16]string{
			leader.selectedCharacterID: leader.accountID,
			member.selectedCharacterID: member.accountID,
		},
		Participation: map[uint16]currentRaidParticipation{
			member.selectedCharacterID: {
				Session:    member,
				Generation: member.characterGeneration,
				Phase:      1,
				Attempt:    1,
				RunID:      "run-terminal-1",
				DungeonID:  218,
			},
		},
	}
	s.raidMu.Unlock()

	memberCharID := member.selectedCharacterID
	memberAccount := member.accountID

	// Member returns to character select without explicitly clicking leave raid (op665).
	if err := s.handleUpperReturnSelectCharacter(member, nil); err != nil {
		t.Fatalf("handle return select: %v", err)
	}
	if _, stillMember := s.runtimeRaidForMember(memberCharID); stillMember {
		t.Fatal("terminal raid member remained stuck in raid directory after return-select")
	}
	if _, reserved := s.currentRaidDisconnects[memberCharID]; reserved {
		t.Fatal("terminal raid return-select should not retain a 300s disconnect seat")
	}
	s.raidMu.Lock()
	_, stillParticipating := live.Battle.Participation[memberCharID]
	s.raidMu.Unlock()
	if stillParticipating {
		t.Fatal("return-select did not release raid participation entry")
	}

	// Switch the same character to Luke raid channel (channel 28, HiddenRaidType)
	// and verify both creating a Luke raid and applying to another Luke raid succeed.
	lukeSession := &gameSession{
		conn:                &bufferConn{},
		accountID:           memberAccount,
		selectedCharacterID: memberCharID,
		channel:             channelcatalog.Channel{ID: 28, Type: dnfenum.HiddenRaidType},
		loginPacketSeen:     true,
		accountFromToken:    true,
	}
	s.bindGameSessionCharacter(lukeSession, memberCharID)

	if err := s.handleCurrentCreateRaid(lukeSession, 664, currentRaidRequestFixture(1, "luke-after-anton", 0, 0, 0)); err != nil {
		t.Fatalf("create Luke raid after Anton return-select: %v", err)
	}
	lukeState, ok := s.runtimeRaidForMember(memberCharID)
	if !ok || lukeState.RouteOrRaidType != 1 || byte(lukeState.RaidKey>>16) != 28 {
		t.Fatalf("expected Luke raid ownership on channel 28, got ok=%t state=%+v", ok, lukeState)
	}

	// Also verify the last member leaving a terminal raid via op7 preserves the
	// frozen Battle journal (LeaderID=0, empty Members) for settlement completion.
	leaderCharID := leader.selectedCharacterID
	if err := s.handleUpperReturnSelectCharacter(leader, nil); err != nil {
		t.Fatalf("leader return select: %v", err)
	}
	if _, stillMember := s.runtimeRaidForMember(leaderCharID); stillMember {
		t.Fatal("leader remained stuck in terminal raid after return-select")
	}
	s.raidMu.Lock()
	preserved := s.raids[state.RaidKey]
	s.raidMu.Unlock()
	if preserved == nil || len(preserved.Members) != 0 || preserved.LeaderID != 0 || preserved.Battle == nil {
		t.Fatalf("terminal raid battle journal lost after last member return-select: %+v", preserved)
	}
}

func TestReturnSelectInActiveRaidReservesSeatAndRestoresOnSameConnectionReselect(t *testing.T) {
	s, leader, member, _, _, state := prepareApprovedCurrentRaid(t)
	q := newFakeCurrentDungeonDeathTimerQueue()
	s.gameplayTimers = q

	// Simulate an active (non-terminal) Phase 0 Anton raid.
	s.raidMu.Lock()
	live := s.raids[state.RaidKey]
	live.Started = true
	live.Battle = &runtimeRaidBattle{
		InstanceID:    "anton-active-return-select-test",
		Mode:          1,
		Phase:         0,
		ChannelID:     leader.channel.ID,
		ChannelType:   leader.channel.Type,
		Configuration: raid.BattleConfiguration{DisconnectWaitSeconds: 300},
		MemberAccounts: map[uint16]string{
			leader.selectedCharacterID: leader.accountID,
			member.selectedCharacterID: member.accountID,
		},
		Participation: map[uint16]currentRaidParticipation{
			member.selectedCharacterID: {
				Session:    member,
				Generation: member.characterGeneration,
				Phase:      0,
				Attempt:    1,
				RunID:      "run-active-1",
				DungeonID:  210,
			},
		},
	}
	s.raidMu.Unlock()

	memberCharID := member.selectedCharacterID

	// 1. Return to character select mid-raid: must release participation, mark offline,
	// and reserve a 300s disconnect seat (even though selectedCharacterID is zeroed).
	if err := s.handleUpperReturnSelectCharacter(member, nil); err != nil {
		t.Fatalf("first return select: %v", err)
	}
	seat, reserved := s.currentRaidDisconnects[memberCharID]
	if !reserved || !seat.ExpiresAt.Equal(q.Now().Add(300*time.Second)) {
		t.Fatalf("expected 300s disconnect seat after active raid return-select, got reserved=%t seat=%+v", reserved, seat)
	}
	afterOffline, ok := s.runtimeRaidForMember(memberCharID)
	if !ok || afterOffline.Members[runtimeRaidMemberIndex(afterOffline, memberCharID)].UserState != 0 {
		t.Fatalf("expected retained offline member after op7, got ok=%t members=%+v", ok, afterOffline.Members)
	}
	s.raidMu.Lock()
	_, stillParticipating := live.Battle.Participation[memberCharID]
	s.raidMu.Unlock()
	if stillParticipating {
		t.Fatal("op7 did not clear active raid participation")
	}

	// 2. Re-selecting the same character on the SAME TCP connection within grace
	// must restore UserState=1 and prevent expiry from evicting the active player.
	q.now = q.now.Add(60 * time.Second)
	s.bindGameSessionCharacter(member, memberCharID)
	if _, stillReserved := s.currentRaidDisconnects[memberCharID]; stillReserved {
		t.Fatal("same-connection re-select did not cancel disconnect reservation")
	}
	afterRestore, ok := s.runtimeRaidForMember(memberCharID)
	if !ok || afterRestore.Members[runtimeRaidMemberIndex(afterRestore, memberCharID)].UserState != 1 {
		t.Fatalf("same-connection re-select did not restore online presence: ok=%t", ok)
	}
	s.expireCurrentRaidDisconnectSeats(seat.ExpiresAt)
	if _, ok := s.runtimeRaidForMember(memberCharID); !ok {
		t.Fatal("cancelled reservation evicted re-selected member")
	}

	// 3. Second return-select on the SAME TCP connection (higher characterGeneration)
	// without re-selecting must reserve a fresh seat and evict cleanly after 300s,
	// allowing the character to apply to a Luke raid on channel 28 afterward.
	if err := s.handleUpperReturnSelectCharacter(member, nil); err != nil {
		t.Fatalf("second return select: %v", err)
	}
	secondSeat, reserved := s.currentRaidDisconnects[memberCharID]
	if !reserved || secondSeat.Generation <= seat.Generation {
		t.Fatalf("second return-select did not record newer generation seat: old=%+v new=%+v", seat, secondSeat)
	}
	s.expireCurrentRaidDisconnectSeats(secondSeat.ExpiresAt)
	if _, stillMember := s.runtimeRaidForMember(memberCharID); stillMember {
		t.Fatal("expired return-select seat did not evict member from raid")
	}

	// Verify the evicted character can now apply to a Luke raid on channel 28.
	leaderCharID := leader.selectedCharacterID
	leaderAccount := leader.accountID
	s.shutdownGameSessionEvents(leader, false)
	s.raidMu.Lock()
	delete(s.currentRaidDisconnects, leaderCharID)
	s.removeRuntimeRaidMemberLocked(leaderCharID)
	s.raidMu.Unlock()

	lukeLeader := &gameSession{
		conn:                &bufferConn{},
		accountID:           leaderAccount,
		selectedCharacterID: leaderCharID,
		channel:             channelcatalog.Channel{ID: 28, Type: dnfenum.HiddenRaidType},
		loginPacketSeen:     true,
		accountFromToken:    true,
	}
	s.bindGameSessionCharacter(lukeLeader, leaderCharID)
	if err := s.handleCurrentCreateRaid(lukeLeader, 664, currentRaidRequestFixture(1, "luke-target", 0, 0, 0)); err != nil {
		t.Fatalf("create Luke target raid: %v", err)
	}
	if targetState, ok := s.runtimeRaidForMember(leaderCharID); !ok || targetState.RouteOrRaidType != 1 || byte(targetState.RaidKey>>16) != 28 {
		t.Fatalf("Luke target raid not created on channel 28: ok=%t state=%+v", ok, targetState)
	}

	lukeApplicantConn := &bufferConn{}
	lukeApplicant := &gameSession{
		conn:                lukeApplicantConn,
		accountID:           member.accountID,
		selectedCharacterID: memberCharID,
		channel:             channelcatalog.Channel{ID: 28, Type: dnfenum.HiddenRaidType},
		loginPacketSeen:     true,
		accountFromToken:    true,
	}
	s.bindGameSessionCharacter(lukeApplicant, memberCharID)
	req := currentRaidApplyFixture(lukeLeader.selectedCharacterID)
	req[0] = 28
	req[9] = byte(s.channelAdvertiseID())
	if err := s.handleGameCommand(lukeApplicant, 1, 820, req); err != nil {
		t.Fatalf("apply to Luke raid: %v", err)
	}
	ack, rest := splitGameServerUpperPacket(t, lukeApplicantConn.write.Bytes())
	if ack.Header.MsgID != 820 || ack.Header.Classification != 1 || len(rest) != 0 || !bytes.Equal(ack.Body, []byte{1}) {
		t.Fatalf("expected op820 success after return-select eviction, got msg=%d class=%d body=%x", ack.Header.MsgID, ack.Header.Classification, ack.Body)
	}
}

func TestRetireCurrentRaidSettlementsReclaimsEmptyTerminalRaidAfterRetention(t *testing.T) {
	s, _, _, _, _, state := prepareApprovedCurrentRaid(t)
	completedAt := time.Date(2026, 12, 26, 15, 23, 24, 0, time.UTC)
	instanceID := "anton-empty-tombstone-retire"

	s.raidMu.Lock()
	live := s.raids[state.RaidKey]
	live.Started = true
	live.LeaderID = 0
	live.Members = nil
	s.raidKeyByMember = map[uint16]uint32{}
	live.Battle = &runtimeRaidBattle{
		InstanceID:       instanceID,
		Mode:             1,
		Phase:            1,
		PhaseCompleted:   true,
		PhaseCompletedAt: completedAt,
		ChannelID:        23,
		ChannelType:      dnfenum.RaidChannelType,
	}
	s.antonRewardFlows = map[string]*currentAntonRewardFlow{
		instanceID + ":1": {
			InstanceID: instanceID,
			Phase:      1,
			FinishedAt: completedAt.Add(10 * time.Second),
		},
	}
	s.raidWeeklyIntents = map[string]*currentRaidWeeklyIntent{
		instanceID: {
			Committed:   true,
			CommittedAt: completedAt.Add(10 * time.Second),
		},
	}

	// Within retention window: tombstone and settlement receipts must stay.
	s.retireCurrentRaidSettlementsLocked(completedAt.Add(raidSettlementRetention))
	if s.raids[state.RaidKey] == nil || len(s.antonRewardFlows) != 1 || len(s.raidWeeklyIntents) != 1 {
		s.raidMu.Unlock()
		t.Fatal("retired empty terminal raid or settlement before retention elapsed")
	}

	// Past retention window with all work finished: all three maps must reclaim cleanly.
	s.retireCurrentRaidSettlementsLocked(completedAt.Add(raidSettlementRetention + time.Minute))
	remainingRaids := len(s.raids)
	remainingFlows := len(s.antonRewardFlows)
	remainingIntents := len(s.raidWeeklyIntents)
	s.raidMu.Unlock()

	if remainingRaids != 0 || remainingFlows != 0 || remainingIntents != 0 {
		t.Fatalf("empty terminal raid leak after retention: raids=%d flows=%d intents=%d", remainingRaids, remainingFlows, remainingIntents)
	}
}
