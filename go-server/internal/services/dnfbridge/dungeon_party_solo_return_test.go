package dnfbridge

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
)

func soloReturnFixture(t *testing.T, leaderLeaves, disconnect bool) (completionReturnFixture, *gameSession, *gameSession) {
	t.Helper()
	f := newCompletionReturnPartyFixture(t)
	f.service.options.currentClientVersion = "official-24.9"
	// The shared test fixture prepares its individual runtimes before forming
	// the party. Model the production entry count for a two-player selection.
	f.instance.entryPartyCount = 2
	f.leaderRuntime.entryPartyCount, f.memberRuntime.entryPartyCount = 2, 2
	a, b := f.member, f.leader
	if leaderLeaves {
		a, b = b, a
	}
	if disconnect {
		f.service.detachRuntimePartySession(a, "test_disconnect")
	} else {
		if err := f.service.handleDungeonGiveupGame(a, nil); err != nil {
			t.Fatal(err)
		}
		if err := f.service.commitPendingDungeonReturnForSceneRequest(a, "test_confirm_exit"); err != nil {
			t.Fatal(err)
		}
	}
	m := f.service.runtimePartyManagerForService()
	snap, ok := m.SnapshotByUser(b.selectedCharacterID, 0)
	if !ok || len(snap.Members) != 1 || snap.ID != f.instance.key.PartyID || f.instance.memberCount() != 1 || f.instance.soloAfterExit == nil {
		t.Fatalf("mid-run evidence lost %v %+v instance members=%d marker=%v", ok, snap, f.instance.memberCount(), f.instance.soloAfterExit != nil)
	}
	if slot := f.service.dungeonCardPartySlot(b, b.dungeon.runtime); slot != snap.Members[0].Slot {
		t.Fatalf("singleton slot %d", slot)
	}
	b.conn.(*bufferConn).write.Reset()
	return f, a, b
}

func TestDungeonSoloReturnConfirmed(t *testing.T) {
	for _, leaderLeaves := range []bool{true, false} {
		for _, pending := range []bool{true, false} {
			t.Run(fmt.Sprintf("leader_exit_%t/pending_%t", leaderLeaves, pending), func(t *testing.T) {
				f, a, b := soloReturnFixture(t, leaderLeaves, false)
				s := f.service
				r := b.dungeon.runtime
				m := s.runtimePartyManagerForService()
				if pending {
					if err := r.Session.CompleteCurrentRoom(); err != nil {
						t.Fatal(err)
					}
					transition, err := s.prepareCurrentDungeonTownTransitionForSession(context.Background(), b, b.selectedCharacterID)
					if err != nil {
						t.Fatal(err)
					}
					b.dungeon.mu.Lock()
					err = s.sendCurrentDungeonReturnToTownLocked(b, r, transition, 132, "test_pending_solo")
					b.dungeon.mu.Unlock()
					if err != nil {
						t.Fatal(err)
					}
					if _, ok := m.SnapshotByUser(b.selectedCharacterID, 0); !ok {
						t.Fatal("retired before scene confirmation")
					}
					if err := s.commitPendingDungeonReturnForSceneRequest(b, "test_solo_confirm"); err != nil {
						t.Fatal(err)
					}
				} else {
					f.completeRunAndReturnToTown(t, b, r)
				}
				if _, ok := m.SnapshotByID(f.instance.key.PartyID); ok || runtimePartyStateSnapshot(b).PartyID != 0 || b.dungeon.runtime != nil {
					t.Fatal("retained old party after completion")
				}
				removed, cleared := false, false
				raw := b.conn.(*bufferConn).write.Bytes()
				for len(raw) > 0 {
					packet, rest := splitGameServerUpperPacketWithHeader(t, raw, s.gameUpperHeaderSize())
					if packet.Header.MsgID == 9 && len(packet.Body) == 15 && packet.Body[9] == 2 {
						removed = true
					}
					if packet.Header.MsgID == 153 {
						if !removed || cleared || !bytes.Equal(packet.Body, []byte{0}) {
							t.Fatalf("unexpected party realtime %x", packet.Body)
						}
						cleared = true
					}
					raw = rest
				}
				if !cleared {
					t.Fatal("missing local retirement")
				}
				if !pending {
					inviteThenAccept(t, s, a, b)
					joined, found := m.SnapshotByUser(a.selectedCharacterID, 0)
					if !found || joined.Leader != a.selectedCharacterID || len(joined.Members) != 2 || joined.ID == f.instance.key.PartyID {
						t.Fatalf("reinvite failed: %+v", joined)
					}
				}
			})
		}
	}
}

func TestDungeonSoloReturnGuards(t *testing.T) {
	for _, mode := range []string{"original_solo", "no_exit", "raid", "waiting", "fiendwar", "deadline", "leave", "giveup", "other_map", "retry", "new_member", "slot", "generation", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			f, a, b := soloReturnFixture(t, false, mode == "disconnect")
			s, r := f.service, b.dungeon.runtime
			if err := r.Session.CompleteCurrentRoom(); err != nil {
				t.Fatal(err)
			}
			r.townReturnRequestMsgID = 72
			switch mode {
			case "original_solo":
				f.instance.entryPartyCount = 1
			case "no_exit":
				f.instance.soloAfterExit = nil
			case "raid":
				f.instance.key.RaidKey = 3
			case "waiting":
				b.channel.Type = dnfenum.RaidChannelType
			case "fiendwar":
				r.fiendWarRetreatKeepsParty = true
			case "deadline":
				r.raidDeadlineReturn = &currentRaidDeadlineReturn{}
			case "giveup":
				r.townReturnRequestMsgID = 42
			case "leave":
				r.townReturnRequestMsgID = 13
			case "other_map":
				r.townReturnRequestMsgID = 0
			}
			b.dungeon.mu.Lock()
			candidate := s.completedSoloReturnLocked(b, r)
			captureCurrentDungeonPartyRetirementLocked(b, r)
			setSessionDungeonRuntimeLocked(b, nil)
			s.releasePartyDungeonInstance(r, b.selectedCharacterID, "completed_town_route")
			b.dungeon.mu.Unlock()
			m := s.runtimePartyManagerForService()
			switch mode {
			case "retry":
				b.dungeon.runtime = &runtimeDungeonState{partyInstance: &dungeonPartyInstance{key: f.instance.key}}
			case "new_member":
				id, _ := s.boundGameSessionCharacterSnapshot(a)
				member, _ := s.runtimePartyMemberForIdentity(id)
				if result := m.Join(f.instance.key.PartyID, member); !result.OK {
					t.Fatal(result.Reason)
				}
			case "slot":
				candidate.expected.Members[0].Slot++
			case "generation":
				candidate.expected.Members[0].SessionGeneration++
			case "disconnect":
			default:
				if candidate != nil {
					t.Fatal("unexpected eligible route")
				}
			}
			if got := s.retireCompletedDungeonSolo(b, f.instance, candidate); got != (mode == "disconnect") {
				t.Fatalf("retired=%t", got)
			}
			if mode != "disconnect" {
				snap, ok := m.SnapshotByID(f.instance.key.PartyID)
				if !ok || (mode == "new_member" && len(snap.Members) != 2) || b.conn.(*bufferConn).write.Len() != 0 {
					t.Fatal("stale retirement touched current party")
				}
			}
		})
	}
}

func TestDungeonSoloReturnReadsManagedCardSlot(t *testing.T) {
	t.Setenv(dungeonPartyCardFlipRowModelEnv, "vendor")
	f, _, b := soloReturnFixture(t, true, false)
	storeRuntimePartyState(b, alignedcmd.PartyState{})
	if slot := f.service.dungeonCardPartySlot(b, b.dungeon.runtime); slot != 1 {
		t.Fatalf("stale cache compressed managed slot to %d", slot)
	}
	if err := f.service.freezePartyBlackDiamondCards(b, b.dungeon.runtime, func(uid uint16) (dungeonCardRewardBundle, error) { return dungeonCardRewardBundle{Gold: 11}, nil }); err != nil {
		t.Fatal(err)
	}
	if f.instance.blackDiamondCardOwners[1] != b.selectedCharacterID {
		t.Fatalf("bonus owners %v", f.instance.blackDiamondCardOwners)
	}
}
