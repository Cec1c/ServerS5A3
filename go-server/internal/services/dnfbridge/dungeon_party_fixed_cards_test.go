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
	if s.dungeonCardPartySlot(b, y) != 0 {
		t.Fatal("borrowed a replacement party slot")
	}
}
