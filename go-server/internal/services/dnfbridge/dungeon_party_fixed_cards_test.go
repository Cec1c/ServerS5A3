package dnfbridge

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
)

func TestDungeonFixedCardRowsAndReplay(t *testing.T) {
	t.Setenv(dungeonPartyCardFlipRowModelEnv, "vendor")
	t.Setenv(dungeonPartyCardFlipProjectionEnv, "vendor")
	for _, slots := range [][]byte{{0}, {1}, {2}, {3}, {0, 2}, {1, 3}} {
		t.Run(fmt.Sprint(slots), func(t *testing.T) {
			s, r, p, c, _ := prepareCompletedSettlementRuntime(t)
			s.options.currentClientVersion = "official-24.9"
			s.gameplayTimers = newFakeCurrentDungeonDeathTimerQueue()
			instance := &dungeonPartyInstance{key: dungeonPartyRunKey{PartyID: 41}, members: map[uint16]time.Time{}, sessions: map[uint16]*gameSession{}}
			r.partyInstance = instance
			own := slots[len(slots)-1]
			roster := alignedcmd.PartyState{PartyID: 41, UserID: 99, MaxMembers: 4}
			var peer *bufferConn
			var owners [4]uint16
			for _, slot := range slots {
				uid := uint16(99)
				if slot != own {
					uid = 100
					peer = &bufferConn{}
					instance.sessions[uid] = &gameSession{conn: peer, selectedCharacterID: uid}
				}
				instance.members[uid] = time.Time{}
				roster.Members = append(roster.Members, alignedcmd.PartyMemberState{UserID: uid, Slot: slot})
				owners[slot] = uid
			}
			storeRuntimePartyState(p, roster)
			if got := s.dungeonCardPartySlot(p, r); got != own {
				t.Fatalf("owner=%d want %d", got, own)
			}
			if got := s.currentDungeonAutomaticCardIndex(p, r); got != own {
				t.Fatalf("auto=%d want %d", got, own)
			}
			if err := s.freezePartyBlackDiamondCards(p, r, func(id uint16) (dungeonCardRewardBundle, error) { return dungeonCardRewardBundle{Gold: int64(id)}, nil }); err != nil {
				t.Fatal(err)
			}
			if instance.blackDiamondCardOwners != owners {
				t.Fatalf("owners %v want %v", instance.blackDiamondCardOwners, owners)
			}
			var bonus [currentDungeonClearRewardGroupCount][]currentDungeonClearRewardPair
			projectPartyBlackDiamondCards(r, &bonus)
			plan, err := newDungeonCardRewardPlan(dungeonCardPlanIdentity{CharacterID: "99", DungeonID: r.Dungeon.ID, MazeIndex: r.MazeIndex, RunSeed: r.Seed}, "fixed_slots", dungeonCardRewardBundle{Gold: 11}, dungeonCardRewardBundle{Gold: 22})
			if err != nil {
				t.Fatal(err)
			}
			state, err := newDungeonCardState(plan)
			if err != nil {
				t.Fatal(err)
			}
			r.settlementCardRewardState = state
			main := currentDungeonClearRewardCardSlotsFromRuntime(r, s.dungeonCardPartySlot(p, r))
			for slot, id := range owners {
				if (id != 0) != (len(bonus[slot]) == 1) || (byte(slot) == own) != (len(main[slot]) == 1) || (byte(slot) == own) != (len(main[slot+4]) == 1) {
					t.Fatalf("op35 slot=%d main=%v bonus=%v", slot, main, bonus)
				}
			}
			r.settlementClearRewardSent = true
			r.advanceSettlementPhase(currentDungeonSettlementPhaseResultShown)
			if err := s.sendCurrentDungeonCardScrollStateLocked(p, r, "fixed_scroll"); err != nil {
				t.Fatal(err)
			}
			c.write.Reset()
			if err := s.sendCurrentDungeonCardLayoutLocked(p, r, "fixed_layout"); err != nil {
				t.Fatal(err)
			}
			layout, _ := splitGameServerUpperPacket(t, c.write.Bytes())
			want70 := buildCurrentDungeonOp70EightValueSuccessBody([8]uint16{1, 0xffff, 0xffff, 0xffff, 1, 0xffff, 0xffff, 0xffff})
			if layout.Header.MsgID != 70 || !bytes.Equal(layout.Body, want70) {
				t.Fatalf("op70 %x", layout.Body)
			}
			card := (own + 1) % 4
			for _, row := range []byte{1, 0, 0, 1} {
				c.write.Reset()
				if peer != nil {
					peer.write.Reset()
				}
				if err := s.handleDungeonSelectCard(p, []byte{row, card}); err != nil {
					t.Fatal(err)
				}
				packet, _ := splitGameServerUpperPacket(t, c.write.Bytes())
				wire := decodeCurrentDungeonOp71SlotsForTest(t, packet.Body)
				if packet.Header.MsgID != 71 || wire[card].StateB != own || (r.settlementCardSideSelectionKnown[0] && wire[card].StateA != own) ||
					wire[own].StateA != 0xff || wire[own].StateB != 0xff {
					t.Fatalf("op71 row=%d card=%d owner=%d wire=%+v", row, card, own, wire)
				}
				if peer != nil {
					remote, _ := splitGameServerUpperPacket(t, peer.write.Bytes())
					if remote.Header.MsgID != 71 || !bytes.Equal(remote.Body, packet.Body) {
						t.Fatalf("peer snapshot %x local %x", remote.Body, packet.Body)
					}
				}
			}
			repos, _ := s.repositoryGroup()
			character, found, err := repos.Character.Load(context.Background(), "99")
			if err != nil || !found || character.Stats["gold"] != 33 {
				t.Fatalf("gold after replay=%d found=%t err=%v", character.Stats["gold"], found, err)
			}
		})
	}
}

func TestDungeonFixedCardAutomaticCollision(t *testing.T) {
	t.Setenv(dungeonPartyCardFlipProjectionEnv, "vendor")
	t.Setenv(dungeonPartyCardFlipRowModelEnv, "vendor")
	s, a, b, x, y, scene := partyDungeonInstanceFixture(t, 41, 464)
	s.options.currentClientVersion = "official-24.9"
	a.dungeon.runtime, b.dungeon.runtime = x, y
	a.connID, b.connID = "auto-a", "auto-b"
	instance := s.adoptPartyDungeonInstance(a, x, scene)
	if instance == nil || s.adoptPartyDungeonInstance(b, y, scene) != instance {
		t.Fatal("missing instance")
	}
	q := newFakeCurrentDungeonDeathTimerQueue()
	s.gameplayTimers = q
	for i, p := range []*gameSession{a, b} {
		r := p.dungeon.runtime
		storeRuntimePartyState(p, alignedcmd.PartyState{PartyID: 41, UserID: 1001, MaxMembers: 4, Members: []alignedcmd.PartyMemberState{{UserID: 1001, Slot: 1}, {UserID: 1002, Slot: 3}}})
		state, err := newDungeonCardState(dungeonCardRewardPlan{ID: fmt.Sprint("auto", i), CharacterID: fmt.Sprint(p.selectedCharacterID), Source: "fixed_auto", Sides: [dungeonCardSideCount]dungeonCardRewardBundle{{Gold: 117}}})
		if err != nil {
			t.Fatal(err)
		}
		r.settlementCardRewardState = state
		r.settlementCardLayoutSent, r.settlementClearRewardSent = true, true
		r.advanceSettlementPhase(currentDungeonSettlementPhaseCardsRevealed)
	}
	if err := s.handleDungeonSelectCard(a, []byte{0, 3}); err != nil {
		t.Fatal(err)
	}
	s.armCurrentDungeonCardAutoFlipLocked(b, y)
	q.fire(q.task(t, 0), false)
	rows := currentDungeonPartyCardFlipSlots(instance)
	if rows[3].StateA != 1 || rows[0].StateA != 3 || y.settlementCardSideMember[0] != 0 {
		t.Fatalf("collision lost owner %+v", rows)
	}
	t.Setenv(dungeonPartyCardFlipRowModelEnv, "legacy")
	if s.dungeonCardPartySlot(b, y) != 0 {
		t.Fatal("legacy changed")
	}
	t.Setenv(dungeonPartyCardFlipRowModelEnv, "vendor")
	s.options.currentClientVersion = "90cn"
	if s.dungeonCardPartySlot(b, y) != 1 {
		t.Fatal("old profile changed")
	}
	s.options.currentClientVersion = "official-24.9"
	storeRuntimePartyState(b, alignedcmd.PartyState{PartyID: 55, UserID: 1002, Members: []alignedcmd.PartyMemberState{{UserID: 1002, Slot: 2}}})
	if s.dungeonCardPartySlot(b, y) != 3 {
		t.Fatal("replacement party changed the frozen slot")
	}
	unfrozen := &runtimeDungeonState{partyInstance: &dungeonPartyInstance{key: instance.key, members: instance.members}}
	if s.dungeonCardPartySlot(b, unfrozen) != 0 {
		t.Fatal("borrowed a replacement party slot before settlement")
	}
}

func moveFixedCardMemberToSlotThree(t *testing.T, f completionReturnFixture, limit byte, leave bool) {
	t.Helper()
	if err := f.service.handleGameCommand(f.leader, 1, 335, []byte{1, 3}); err != nil {
		t.Fatal(err)
	}
	if leave {
		if err := f.service.handleDungeonGiveupGame(f.leader, nil); err != nil {
			t.Fatal(err)
		}
		if err := f.service.commitPendingDungeonReturnForSceneRequest(f.leader, "confirm"); err != nil {
			t.Fatal(err)
		}
	}
	snap, ok := f.service.runtimePartyManagerForService().SnapshotByUser(f.member.selectedCharacterID, 0)
	member, found := runtimePartySnapshotMemberBySlot(snap, 3)
	wantCount := 2
	if leave {
		wantCount = 1
	}
	if !ok || snap.Settings.MaxMembers != limit || len(snap.Members) != wantCount || !found || member.UserID != f.member.selectedCharacterID {
		t.Fatalf("op335 did not move member to slot 3: %+v", snap)
	}
}

func checkFixedCardFlip(t *testing.T, f completionReturnFixture, side, want byte, withPeer bool) {
	t.Helper()
	f.memberConn.write.Reset()
	f.leaderConn.write.Reset()
	if err := f.service.handleGameCommand(f.member, 1, 71, []byte{side, 2}); err != nil {
		t.Fatal(err)
	}
	packet, _ := splitGameServerUpperPacket(t, f.memberConn.write.Bytes())
	row := decodeCurrentDungeonOp71SlotsForTest(t, packet.Body)[2]
	shared := currentDungeonPartyCardFlipSlots(f.instance)[2]
	if packet.Header.MsgID != 71 || row.StateA != want || shared.StateA != want || row.StateB != 0xff {
		t.Fatalf("side=%d want owner %d: local=%+v shared=%+v", side, want, row, shared)
	}
	if withPeer && side == 0 {
		peer, _ := splitGameServerUpperPacket(t, f.leaderConn.write.Bytes())
		if peer.Header.MsgID != 71 || decodeCurrentDungeonOp71SlotsForTest(t, peer.Body)[2].StateA != want {
			t.Fatalf("peer op71 lost owner %d: %x", want, peer.Body)
		}
	}
}

func TestDungeonFixedCardReposition(t *testing.T) {
	t.Setenv(dungeonPartyCardFlipRowModelEnv, "vendor")
	t.Setenv(dungeonPartyCardFlipProjectionEnv, "vendor")
	for _, limit := range []byte{2, 4} {
		for _, tc := range []struct {
			moveAt string
			leave  bool
			want   byte
		}{
			{"beforeSettlement", false, 3},
			{"beforeSettlement", true, 3},
			{"beforeFlip", false, 1},
			{"beforeReplay", false, 1},
		} {
			t.Run(fmt.Sprintf("limit%d/%s/solo%t", limit, tc.moveAt, tc.leave), func(t *testing.T) {
				f := newCompletionReturnPartyFixture(t)
				s, p, r := f.service, f.member, f.memberRuntime
				s.options.currentClientVersion = "official-24.9"
				f.instance.entryPartyCount, f.leaderRuntime.entryPartyCount, r.entryPartyCount = 2, 2, 2
				req := make([]byte, 14)
				req[1], req[2] = 1, limit
				if err := s.handleGameCommand(f.leader, 1, 12, req); err != nil {
					t.Fatal(err)
				}
				if tc.moveAt == "beforeSettlement" {
					moveFixedCardMemberToSlotThree(t, f, limit, tc.leave)
				}
				if !tc.leave {
					if err := f.leaderRuntime.Session.CompleteCurrentRoom(); err != nil {
						t.Fatal(err)
					}
				}
				if err := r.Session.CompleteCurrentRoom(); err != nil {
					t.Fatal(err)
				}
				if err := s.freezePartyBlackDiamondCards(p, r, func(id uint16) (dungeonCardRewardBundle, error) {
					return dungeonCardRewardBundle{Gold: int64(id)}, nil
				}); err != nil {
					t.Fatal(err)
				}
				plan, err := newDungeonCardRewardPlan(dungeonCardPlanIdentity{
					CharacterID: "100", DungeonID: r.Dungeon.ID, MazeIndex: r.MazeIndex, RunSeed: r.Seed,
				}, "fixed_reposition", dungeonCardRewardBundle{Gold: 11}, dungeonCardRewardBundle{Gold: 22, Cost: 1000})
				if err != nil {
					t.Fatal(err)
				}
				r.settlementCardRewardState, err = newDungeonCardState(plan)
				if err != nil {
					t.Fatal(err)
				}
				r.settlementCardLayoutSent, r.settlementClearRewardSent = true, true
				r.advanceSettlementPhase(currentDungeonSettlementPhaseCardsRevealed)
				if tc.moveAt == "beforeFlip" {
					moveFixedCardMemberToSlotThree(t, f, limit, tc.leave)
				}
				owner := s.dungeonCardPartySlot(p, r)
				main := currentDungeonClearRewardCardSlotsFromRuntime(r, owner)
				auto := s.currentDungeonAutomaticCardIndex(p, r)
				if owner != tc.want || auto != tc.want || len(main[tc.want]) != 1 || len(main[tc.want+4]) != 1 ||
					f.instance.blackDiamondCardOwners[tc.want] != p.selectedCharacterID {
					t.Fatalf("want slot %d, op35=%d main=%v bonus=%v auto=%d", tc.want, owner, main, f.instance.blackDiamondCardOwners, auto)
				}

				checkFixedCardFlip(t, f, 0, tc.want, !tc.leave)
				if tc.moveAt == "beforeReplay" {
					moveFixedCardMemberToSlotThree(t, f, limit, tc.leave)
				}
				checkFixedCardFlip(t, f, 0, tc.want, !tc.leave)
				checkFixedCardFlip(t, f, 1, tc.want, !tc.leave) // insufficient gold: restore the same free row
				if r.settlementCardSideSelectionKnown[dungeonCardSidePaid] || r.settlementPaidCardGrant != nil {
					t.Fatal("insufficient gold retained the paid selection")
				}
			})
		}
	}
}

func TestDungeonFixedCardConcurrentFreeze(t *testing.T) {
	s, a, b, _, _, _ := partyDungeonInstanceFixture(t, 41, 464)
	instance := &dungeonPartyInstance{
		key:     dungeonPartyRunKey{PartyID: 41},
		members: map[uint16]time.Time{1001: {}, 1002: {}},
	}
	// The two local snapshots disagree about a move. Whichever wins must
	// publish one complete roster and exclude the non-instance member.
	storeRuntimePartyState(b, alignedcmd.PartyState{PartyID: 41, Members: []alignedcmd.PartyMemberState{
		{UserID: 1001}, {UserID: 1002, Slot: 3}, {UserID: 1003, Slot: 2},
	}})
	start := make(chan struct{})
	results := make(chan [4]uint16, 2)
	for _, p := range []*gameSession{a, b} {
		go func() {
			<-start
			results <- s.fixedDungeonCardOwners(p, instance)
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != second || (first != [4]uint16{1001, 1002} && first != [4]uint16{1001, 0, 0, 1002}) {
		t.Fatalf("conflicting settlements: %v and %v", first, second)
	}
}
