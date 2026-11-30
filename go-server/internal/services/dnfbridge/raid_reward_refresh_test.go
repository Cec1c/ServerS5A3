package dnfbridge

import (
	"reflect"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
)

func raidRewardRefreshContainerTypes(t *testing.T, stream []byte) []byte {
	t.Helper()
	var listTypes []byte
	for len(stream) > 0 {
		packet, rest := splitCurrentGameServerUpperPacketAuto(t, stream)
		stream = rest
		if packet.Header.MsgID == 13 {
			if len(packet.Body) == 0 {
				t.Fatal("empty current container packet")
			}
			listTypes = append(listTypes, packet.Body[0])
		}
	}
	return listTypes
}

func raidRewardRefreshFixture(t *testing.T) (*raidStartGuardFixture, *gameSession, *currentAntonRewardFlow) {
	t.Helper()
	flow := &currentAntonRewardFlow{
		InstanceID:   "personal-reward-refresh-instance",
		RaidKey:      23<<16 | 19,
		Phase:        0,
		Mode:         3,
		CompletedAt:  time.Now(),
		AutoSelectAt: time.Now().Add(time.Hour),
		Recipients: []currentAntonRewardRecipient{
			{CharacterID: 19, AccountID: "account-1"},
			{CharacterID: 20, AccountID: "account-20"},
		},
		Party: map[uint16]*currentAntonRewardCard{
			19: {
				Card:             1,
				Committed:        true,
				Plan:             currentAntonRewardPlan{Fingerprint: [32]byte{1}},
				RefreshRecorded:  true,
				RefreshListTypes: []byte{0},
			},
			20: {
				Card:             2,
				Committed:        true,
				Plan:             currentAntonRewardPlan{Fingerprint: [32]byte{2}},
				RefreshRecorded:  true,
				RefreshListTypes: []byte{0},
			},
		},
		Squad: map[uint16]*currentAntonRewardCard{},
	}
	f, session, _ := r195RewardWireFixture(t, false, flow)
	f.state.Battle.InstanceID = flow.InstanceID
	f.state.Battle.Phase = flow.Phase
	f.state.Battle.Mode = flow.Mode
	f.state.Battle.Single = flow.Single
	f.service.options.currentClientVersion = "official-24.9"
	session.raidProjection.resultSent = true
	session.raidProjection.resultIdentity = currentRaidProjectionIdentity{
		InstanceID: flow.InstanceID,
		Phase:      flow.Phase,
		CharID:     session.selectedCharacterID,
		Generation: session.characterGeneration,
	}
	f.state.Battle.MemberAccounts[19] = "account-1"
	f.state.Battle.MemberAccounts[20] = "account-20"
	return f, session, flow
}

func TestRaidPersonalRewardRefreshUsesOnlyOwnCommittedContainersAndDeduplicates(t *testing.T) {
	f, session, flow := raidRewardRefreshFixture(t)
	f.state.Members = append(f.state.Members, runtimeRaidMemberState{CharID: 20})
	flow.Mode, f.state.Battle.Mode = 1, 1
	r195RewardParty(t, f.service, 19, 20)
	flow.AutoSelectAt = time.Now().Add(-time.Second)
	if err := f.service.sendCurrentAntonRewardFlowProjection(session, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	if got := raidRewardRefreshContainerTypes(t, f.conn.write.Bytes()); !reflect.DeepEqual(got, []byte{0}) {
		t.Fatalf("first committed reward refreshed containers %v, want only list 0", got)
	}

	f.conn.write.Reset()
	if err := f.service.sendCurrentAntonRewardFlowProjection(session, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	if f.conn.write.Len() != 0 {
		t.Fatal("unchanged personal committed reward reloaded containers again")
	}

	// Another member's card/container change is not this viewer's refresh receipt.
	flow.Party[20].Card = 3
	flow.Party[20].Plan.Fingerprint = [32]byte{4}
	flow.Party[20].RefreshListTypes = []byte{7}
	if err := f.service.sendCurrentAntonRewardFlowProjection(session, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	seenDisplay := false
	for stream := f.conn.write.Bytes(); len(stream) > 0; {
		packet, rest := splitCurrentGameServerUpperPacketAuto(t, stream)
		if packet.Header.MsgID == 13 {
			t.Fatal("peer reveal reloaded this viewer's containers")
		}
		seenDisplay = seenDisplay || packet.Header.MsgID == 600
		stream = rest
	}
	if !seenDisplay {
		t.Fatal("peer reveal did not update the visible card list")
	}
	f.conn.write.Reset()

	flow.Party[19].Card = 2
	flow.Party[19].Plan.Fingerprint = [32]byte{2}
	flow.Party[19].RefreshListTypes = []byte{7}
	if err := f.service.sendCurrentAntonRewardFlowProjection(session, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	if got := raidRewardRefreshContainerTypes(t, f.conn.write.Bytes()); !reflect.DeepEqual(got, []byte{7}) {
		t.Fatalf("new personal commit refreshed containers %v, want only list 7", got)
	}
}

func TestRaidPersonalRewardSquadCommitRefreshesOnlyNewSquadContainers(t *testing.T) {
	f, session, flow := raidRewardRefreshFixture(t)
	if err := f.service.sendCurrentAntonRewardFlowProjection(session, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	if got := raidRewardRefreshContainerTypes(t, f.conn.write.Bytes()); !reflect.DeepEqual(got, []byte{0}) {
		t.Fatalf("party commit refreshed containers %v, want only list 0", got)
	}
	partyReceipt := session.raidProjection.rewardRefreshReceipts[0]

	f.conn.write.Reset()
	flow.Squad[19] = &currentAntonRewardCard{
		Card:             1,
		Committed:        true,
		Plan:             currentAntonRewardPlan{Fingerprint: [32]byte{3}},
		RefreshRecorded:  true,
		RefreshListTypes: []byte{7},
	}
	if err := f.service.sendCurrentAntonRewardFlowProjection(session, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	if got := raidRewardRefreshContainerTypes(t, f.conn.write.Bytes()); !reflect.DeepEqual(got, []byte{7}) {
		t.Fatalf("later squad commit refreshed containers %v, want only list 7", got)
	}
	if session.raidProjection.rewardRefreshReceipts[0] != partyReceipt {
		t.Fatal("later squad commit replaced the recorded party refresh receipt")
	}
}

func TestRaidManualRewardRefreshReceiptSuppressesFollowingFlowReload(t *testing.T) {
	f, session, _ := raidRewardRefreshFixture(t)
	flow := f.state.Battle.RewardFlow[0]
	card := *flow.Party[19]
	f.state.Battle.RewardFlow[0] = nil
	f.state.Battle.RewardCards[0] = nil
	if err := f.service.refreshCurrentAntonManualRewardEffects(session, cloneRuntimeRaidState(*f.state), card, "raid_party_card_after_commit"); err != nil {
		t.Fatal(err)
	}
	if got := raidRewardRefreshContainerTypes(t, f.conn.write.Bytes()); !reflect.DeepEqual(got, []byte{0}) {
		t.Fatalf("manual committed reward refreshed containers %v, want only list 0", got)
	}
	f.conn.write.Reset()
	if err := f.service.refreshCurrentAntonManualRewardEffects(session, cloneRuntimeRaidState(*f.state), card, "raid_party_card_after_commit"); err != nil {
		t.Fatal(err)
	}
	if f.conn.write.Len() != 0 {
		t.Fatal("duplicate manual reward refresh emitted packets")
	}
	f.state.Battle.RewardFlow[0] = flow
	f.conn.write.Reset()
	if err := f.service.sendCurrentAntonRewardFlowProjection(session, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	if f.conn.write.Len() != 0 {
		t.Fatal("flow projection reloaded containers already refreshed by manual commit")
	}
}

func TestRaidManualRewardRefreshDoesNotOverwriteNewerPhaseReceipt(t *testing.T) {
	f, session, flow := raidRewardRefreshFixture(t)
	captured := cloneRuntimeRaidState(*f.state)
	card := *flow.Party[19]
	newer := currentRaidPersonalRewardRefreshReceipt{
		Identity: currentRaidProjectionIdentity{
			InstanceID: flow.InstanceID,
			Phase:      1,
			CharID:     19,
			Generation: session.characterGeneration,
		},

		Fingerprint: [32]byte{9},
	}
	session.raidProjection.rewardRefreshReceipts[0] = newer
	f.state.Battle.Phase = 1
	if err := f.service.refreshCurrentAntonManualRewardEffects(session, captured, card, "raid_party_card_after_commit"); err != nil {
		t.Fatal(err)
	}
	if session.raidProjection.rewardRefreshReceipts[0] != newer || f.conn.write.Len() != 0 {
		t.Fatal("stale manual phase refreshed effects or replaced the newer receipt")
	}
}

func TestRaidRewardGrantRefreshScopeRecordsContainerAndMailOnlyReceipts(t *testing.T) {
	card := &currentAntonRewardCard{Committed: true}
	result := currentAntonRewardGrantResult{
		AccountChanged: true,
		MailboxChanged: true,
		GrantSlots: []alignedcmd.ItemSlotRefresh{
			{ListType: 7, SlotIndex: 189},
			{ListType: 0, SlotIndex: 9},
		},
	}
	recordCurrentAntonRewardCardRefresh(card, result)
	if !card.RefreshRecorded {
		t.Fatal("grant refresh receipt was not recorded")
	}
	if !reflect.DeepEqual(card.RefreshListTypes, []byte{0, 7}) {
		t.Fatalf("grant refresh list types=%v, want [0 7]", card.RefreshListTypes)
	}

	lists := currentRaidRewardRefreshLists(card)
	if !reflect.DeepEqual(lists, []byte{0, 7}) {
		t.Fatalf("personal reward scope lists=%v, want [0 7]", lists)
	}

	mailOnly := &currentAntonRewardCard{Committed: true}
	recordCurrentAntonRewardCardRefresh(mailOnly, currentAntonRewardGrantResult{MailboxChanged: true})
	if !mailOnly.RefreshRecorded || len(mailOnly.RefreshListTypes) != 0 {
		t.Fatalf("mail-only grant recorded=%t lists=%v", mailOnly.RefreshRecorded, mailOnly.RefreshListTypes)
	}
}

func TestRaidRewardUnknownDestinationRefreshesAllSelectedContainers(t *testing.T) {
	card := &currentAntonRewardCard{
		Committed: true,
		Plan: currentAntonRewardPlan{Rewards: []currentBoosterReward{{
			Definition: dungeonDropItemDefinition{ItemID: 700001, Kind: dungeonDropItemStackable},
			Count:      1,
		}}},
	}
	lists := currentRaidRewardRefreshLists(card)
	if !reflect.DeepEqual(lists, currentSelectedItemListTypes) {
		t.Fatalf("unknown grant destination lists=%v, want all selected containers", lists)
	}
}

func TestRaidRewardPhaseBreakDisplayChangeDoesNotReloadContainers(t *testing.T) {
	f, session, flow := raidRewardRefreshFixture(t)
	flow.Mode = 1
	flow.Single = false
	f.state.Battle.Mode = 1
	flow.Configuration.PhaseBreakSeconds = 600
	if err := f.service.sendCurrentAntonRewardFlowProjection(session, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	if got := raidRewardRefreshContainerTypes(t, f.conn.write.Bytes()); !reflect.DeepEqual(got, []byte{0}) {
		t.Fatalf("initial personal commit refreshed containers %v, want only list 0", got)
	}

	f.conn.write.Reset()
	flow.FinishedAt = time.Now()
	flow.BreakUntil = flow.FinishedAt.Add(10 * time.Minute)
	if err := f.service.sendCurrentAntonRewardFlowProjection(session, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	stream := f.conn.write.Bytes()
	sawBreak, sawTimer := false, false
	for len(stream) > 0 {
		packet, rest := splitCurrentGameServerUpperPacketAuto(t, stream)
		stream = rest
		if packet.Header.MsgID == 13 {
			t.Fatal("phase-break display change reloaded a container")
		}
		if packet.Header.MsgID == 596 {
			sawTimer = true
		}
		if packet.Header.MsgID == 597 {
			sawBreak = true
		}
	}
	if !sawBreak || !sawTimer {
		t.Fatalf("phase-break display missing timer/countdown break=%t timer=%t", sawBreak, sawTimer)
	}
}
