package dnfbridge

import (
	"context"
	"encoding/binary"
	"testing"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
)

func createReturnTestParty(t *testing.T, s *Service, team ...*gameSession) uint16 {
	t.Helper()
	m := s.runtimePartyManagerForService()
	var id uint16
	for _, p := range team {
		identity, ok := s.boundGameSessionCharacterSnapshot(p)
		if !ok {
			t.Fatal("missing binding")
		}
		member, ok := s.runtimePartyMemberForIdentity(identity)
		if !ok {
			t.Fatal("missing member")
		}
		if id == 0 {
			result := m.Create(member, alignedcmd.PartyState{MaxMembers: 4})
			if !result.OK {
				t.Fatal(result.Reason)
			}
			id = result.Party.ID
		} else if result := m.Join(id, member); !result.OK {
			t.Fatal(result.Reason)
		}
	}
	snapshot, _ := m.SnapshotByID(id)
	s.publishRuntimePartySnapshot(snapshot)
	return id
}

func TestDungeonReturnPeerRoster(t *testing.T) {
	t.Setenv(townCopresencePartyAuthoritativeEnv, "on")
	t.Setenv(townCopresenceSkipSamePartyFrameEnv, "off")
	repos, s, leader, peer, _, _ := newTownCoPresenceTestService(t)
	s.options.currentClientVersion = "official-24.9"
	startTownPeerTest(t, s, peer, nil)
	extra := func(uid uint16) *gameSession {
		p, info := newP05ExtraTownSession(t, s, repos, leader, uid)
		info.AreaID = 2
		startTownPeerTest(t, s, p, &info)
		return p
	}
	solo, other, switched := extra(18), extra(19), extra(20)
	createReturnTestParty(t, s, leader, peer, switched)
	createReturnTestParty(t, s, other)
	s.onlinePlayers.LeaveArea(leader.selectedCharacterID)
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.callGameSession(context.Background(), switched, "pause_before_rebind", func() error { close(entered); <-release; return nil })
	}()
	<-entered
	func() {
		defer close(release)
		if !s.rebindTownCopresenceAfterDungeonReturn(leader, 38, 2, "test_return") {
			t.Fatal("return failed")
		}
		// Only the switching player's delivery is still queued. A membership
		// mutation during the other recipient's write invalidates that write.
		drainTownPeerTest(t, s, peer)
		createReturnTestParty(t, s, switched)
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, p := range []*gameSession{peer, solo, other, switched} {
		frames := p05Frames(t, s, p)
		if len(frames) == 0 {
			t.Fatalf("%d lost town enter", p.selectedCharacterID)
		}
		n := len(frames)
		if p == peer {
			if n < 3 || frames[n-3].msgID != currentTownUserAreaNotificationMsgID || frames[n-2].msgID != 153 || frames[n-1].msgID != 9 {
				t.Fatalf("team refresh %v", frameIDs(frames))
			}
		} else {
			// The normal actor projection can include its own realtime table.
			// No extra local roster may follow the actor's op23.
			if frames[n-1].msgID != currentTownUserAreaNotificationMsgID {
				t.Fatalf("extra refresh for %d: %v", p.selectedCharacterID, frameIDs(frames))
			}
			for _, f := range frames {
				if f.msgID == 9 && len(f.body) >= 10 && binary.LittleEndian.Uint16(f.body[4:]) == currentSceneActorObjectKey(p.selectedCharacterID) {
					t.Fatalf("unrelated peer %d got %v", p.selectedCharacterID, frameIDs(frames))
				}
			}
		}
	}
}
