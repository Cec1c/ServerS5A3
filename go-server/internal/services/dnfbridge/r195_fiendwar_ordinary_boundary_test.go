package dnfbridge

import (
	"context"
	"reflect"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/raid/fiendwar"
	repo "longheng.io/server/internal/modules/dnf/repository"
	dnftown "longheng.io/server/internal/modules/dnf/town"
)

func TestR195FiendWarPortPreservesOrdinaryCapacityAndTown48(t *testing.T) {
	for route, groups := range map[byte]int{0: 10, 1: 5} {
		s := runtimeRaidState{RouteOrRaidType: route}
		if currentRaidMemberMaximum(s) != 20 || int(currentRaidGroupMaximum(s)) != groups || currentRaidGroupCapacity(s) != runtimeRaidGroupSize {
			t.Fatal("ordinary raid inherited FiendWar seat rules", route)
		}
	}
	for _, townID := range []int64{10, 19, 32, 98} {
		if !currentRegisteredChannelTown(townID) {
			t.Fatalf("registered channel town %d missing from current contract", townID)
		}
	}
	for _, townID := range []int64{0, 11, 47, 48, 49} {
		if currentRegisteredChannelTown(townID) {
			t.Fatalf("unregistered town %d accepted by channel contract", townID)
		}
	}
	for _, townID := range []int64{19, 32, 98} {
		if !currentRegisteredRaidTown(townID) {
			t.Fatalf("registered raid town %d missing", townID)
		}
	}
	for _, townID := range []int64{10, 48} {
		if currentRegisteredRaidTown(townID) {
			t.Fatalf("town %d incorrectly absorbed into the raid landing set", townID)
		}
	}
	for _, tc := range []struct {
		name    string
		profile string
		path    string
		want    bool
	}{
		{"official empire map", "official-24.9", "Town/CollosseumofEmpire/CollosseumofEmpire.map", true},
		{"official Windows path", "official-24.9", "Town\\CollosseumofEmpire\\CollosseumofEmpire.map", true},
		{"official ordinary map", "official-24.9", "Town/Ordinary.map", false},
		{"legacy profile empire map", "90cn", "Town/CollosseumofEmpire/CollosseumofEmpire.map", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			table, err := dnftown.Load(context.Background(), townMoveTestSource{
				"town/town.lst":     "48 `boundary.twn`",
				"town/boundary.twn": "[area]\n0 `" + tc.path + "` `[gate]` 543 255\n[/area]\n",
			}, dnftown.Options{})
			if err != nil {
				t.Fatal(err)
			}
			s := &Service{options: options{currentClientVersion: tc.profile}, townCatalog: table}
			if got := s.currentDedicatedChannelTown(48); got != tc.want {
				t.Fatalf("town48 dedicated classification=%t, want %t", got, tc.want)
			}
			if currentRegisteredChannelTown(48) || currentRegisteredRaidTown(48) {
				t.Fatal("town48 must stay outside fixed ordinary and raid town registries")
			}
		})
	}
}

func TestRealPVFCurrentFiendWarPortPreservesOrdinaryDailyProjection(t *testing.T) {
	f, peers := actualCurrentFiendWar(t, 1)
	p := peers[0]
	for _, channel := range []byte{23, 32} {
		p.channel.Type = channel
		p.conn.(*bufferConn).write.Reset()
		if err := f.service.sendCurrentRaidDailyAvailability(p, "ordinary boundary control"); err != nil {
			t.Fatal(err)
		}
		packet, rest := splitGameServerUpperPacket(t, p.conn.(*bufferConn).write.Bytes())
		if len(rest) != 0 || packet.Header.MsgID != 1303 || len(packet.Body) != 12 || packet.Body[0] != 1 || packet.Body[4] != 2 || packet.Body[8] != 3 {
			t.Fatal("ordinary channel daily snapshot missing or misaligned", channel, packet)
		}
	}
	// All three modes project their independent persisted ledgers. Projection
	// itself does not debit entry counts; start commits the matching ledger.
	p.channel.Type = 42
	p.conn.(*bufferConn).write.Reset()
	if err := f.service.sendCurrentRaidDailyAvailability(p, "FiendWar boundary control"); err != nil {
		t.Fatal(err)
	}
	packet, rest := splitGameServerUpperPacket(t, p.conn.(*bufferConn).write.Bytes())
	if len(rest) != 0 || packet.Header.MsgID != 1303 || len(packet.Body) != 12 || packet.Body[0] != 1 || packet.Body[4] != 2 || packet.Body[8] != 3 {
		t.Fatal("FiendWar daily snapshot missing or misaligned", packet)
	}
}

func TestRealPVFCurrentFiendWarFullScopeLukeStartKeepsWaitingPolicyAndDailyDebit(t *testing.T) {
	f, peers := actualCurrentFiendWar(t, 1)
	s, p := f.service, peers[0]
	p.channel.ID, p.channel.Type = 32, 32
	f.state.RouteOrRaidType, f.state.CurrentUIFlags, f.state.TailFlag = 1, [3]byte{}, 0
	f.state.Started, f.state.Battle = false, nil
	ctx := context.Background()
	rule, err := s.currentRaidAdmissionRule(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.repos.Quest.Save(ctx, repo.QuestRecord{CharacterID: "19", States: map[int64]repo.QuestState{
		2903: {Status: "completed"}, 12830: {Status: "completed"},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := f.repos.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: "19", Slots: map[string]repo.ItemStack{
		"0:50": {ItemID: int64(rule.ItemID), Count: 2 * rule.Count}, "0:51": {ItemID: 10159142, Count: 40},
	}}); err != nil {
		t.Fatal(err)
	}
	daily, err := s.currentRaidDailyRule(2)
	if err != nil || daily == nil {
		t.Fatal("real Luke daily configuration unavailable", err)
	}
	before, _, err := f.repos.Settings.Load(ctx, daily.Scope)
	if err != nil {
		t.Fatal(err)
	}
	// The actual cumulative service applies owned waiting-area admission to all modes.
	// A rejected attempt must not debit the daily ledger; then enter the real fixture area.
	if _, started, err := s.startRuntimeRaidWithEntryCost(p); started || err == nil {
		t.Fatal("Luke started without owned waiting-area presence", started, err)
	}
	rejected, _, err := f.repos.Settings.Load(ctx, daily.Scope)
	if err != nil || !reflect.DeepEqual(before, rejected) {
		t.Fatal("rejected waiting-area admission changed daily ledger", err)
	}
	enterRaidStartWaitingFixture(t, f, "")
	state, ok, err := s.startRuntimeRaidWithEntryCost(p)
	if err != nil || !ok || state.Battle == nil || state.Battle.Mode != 2 {
		t.Fatal("ordinary Luke start changed", ok, err)
	}
	after, afterFound, err := f.repos.Settings.Load(ctx, daily.Scope)
	if err != nil {
		t.Fatal(err)
	}
	usedBefore, beforeErr := fiendwar.FiendWarDailyUsed(before, p.accountID, daily.Now)
	usedAfter, afterErr := fiendwar.FiendWarDailyUsed(after, p.accountID, daily.Now)
	if !afterFound || beforeErr != nil || afterErr != nil || usedAfter != usedBefore+1 {
		t.Fatal("ordinary Luke start did not debit exactly one daily entry", usedBefore, usedAfter, beforeErr, afterErr)
	}
	bag, _, err := f.repos.Inventory.Load(ctx, "19")
	if err != nil {
		t.Fatal(err)
	}
	if bag.Slots["0:50"].Count != rule.Count || bag.Slots["0:51"].Count != 40 {
		t.Fatal("ordinary ticket/holding transaction changed", bag)
	}
}

func TestRealPVFCurrentFiendWarPortPreservesAntonNextPhaseWithoutNewWaitingGate(t *testing.T) {
	f, p, _ := firstAntonFlowFixture(t)
	flow := f.state.Battle.RewardFlow[0]
	if _, errs := f.service.advanceCurrentAntonRewardFlows(flow.AutoSelectAt, zeroAntonRoll); len(errs) != 0 {
		t.Fatal(errs)
	}
	if _, errs := f.service.advanceCurrentAntonRewardFlows(flow.AutoSelectAt.Add(20*time.Second), zeroAntonRoll); len(errs) != 0 {
		t.Fatal(errs)
	}
	before, _, err := f.repos.Inventory.Load(context.Background(), "19")
	if err != nil {
		t.Fatal(err)
	}
	state, ok, err := f.service.startRuntimeRaidWithEntryCost(p)
	if err != nil || !ok || state.Battle == nil || state.Battle.Phase != 1 {
		t.Fatal("ordinary next phase gained FiendWar waiting gate", ok, err)
	}
	after, _, err := f.repos.Inventory.Load(context.Background(), "19")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("ordinary next phase changed inventory")
	}
}
