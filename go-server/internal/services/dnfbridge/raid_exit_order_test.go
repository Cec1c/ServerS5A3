package dnfbridge

import (
	"bytes"
	"encoding/binary"
	"testing"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
)

func checkRaidExitWire(t *testing.T, s *Service, p *gameSession, forced bool, ids ...uint16) {
	t.Helper()
	raw := p.conn.(*bufferConn).write.Bytes()
	check := func(class byte, op uint16, body []byte) {
		t.Helper()
		packet, rest := splitGameServerUpperPacketWithHeader(t, raw, s.gameUpperHeaderSize())
		if packet.Header.Classification != class || packet.Header.MsgID != op || !bytes.Equal(packet.Body, body) {
			t.Fatalf("want %d/%d %x, got %d/%d %x", class, op, body, packet.Header.Classification, packet.Header.MsgID, packet.Body)
		}
		raw = rest
	}
	if len(ids) > 0 {
		if currentClientSelectedChannel(p) == 0 {
			t.Fatal("missing town owner")
		}
		for _, id := range ids {
			for _, owner := range []byte{currentClientSelectedChannel(p), 0} {
				body := s.buildCurrentPartyDepartureBody(id, owner)
				if len(body) != 15 || body[9] != 2 || !bytes.Equal(body[10:], make([]byte, 5)) {
					t.Fatalf("bad empty roster %x", body)
				}
				check(0, 9, body)
			}
		}
		check(0, 153, runtimePartyRealtimeInfoBody(alignedcmd.PartyState{}))
	}
	flag := byte(0)
	if forced {
		flag = 1
	}
	check(1, 665, []byte{1, flag})
	for len(raw) > 0 {
		packet, rest := splitGameServerUpperPacketWithHeader(t, raw, s.gameUpperHeaderSize())
		if packet.Header.MsgID == 665 || packet.Header.MsgID == 153 || (packet.Header.MsgID == 9 && len(packet.Body) > 9 && packet.Body[9] >= 2) {
			t.Fatalf("duplicate exit %v", packet.Header)
		}
		raw = rest
	}
}

func TestRaidExitOrder(t *testing.T) {
	for _, mode := range []string{"voluntary", "kick", "last", "no_party", "wrong_cache", "in_dungeon", "peer_in_dungeon", "write_failure"} {
		t.Run(mode, func(t *testing.T) {
			s, a, b, ac, bc, _ := prepareApprovedCurrentRaid(t)
			for _, p := range []*gameSession{a, b} {
				p.townSceneReadyCharacterID = p.selectedCharacterID
				p.connectionTownActorOwnerChannel = byte(p.channel.ID)
			}
			kick := mode == "kick" || mode == "write_failure"
			departing, survivor, sc := a, b, bc
			request := uint16(0)
			if kick {
				departing, survivor, sc = b, a, ac
				request = b.selectedCharacterID
			}
			m := s.runtimePartyManagerForService()
			var id uint16
			if mode != "no_party" {
				id = createReturnTestParty(t, s, a, b)
			}
			switch mode {
			case "wrong_cache":
				state := runtimePartyStateSnapshot(a)
				state.PartyID++
				storeRuntimePartyState(a, state)
			case "in_dungeon":
				a.dungeon.runtime = &runtimeDungeonState{}
			case "peer_in_dungeon":
				b.dungeon.runtime = &runtimeDungeonState{}
			case "write_failure":
				b.conn = &r160FailWritesConn{fail: true}
			}
			ac.write.Reset()
			bc.write.Reset()
			if err := s.handleGameCommand(a, 1, 665, binary.LittleEndian.AppendUint16(nil, request)); err != nil {
				t.Fatal(err)
			}
			if mode == "no_party" || mode == "wrong_cache" {
				checkRaidExitWire(t, s, a, false)
				if mode == "wrong_cache" {
					if snap, ok := m.SnapshotByID(id); !ok || len(snap.Members) != 2 {
						t.Fatal("replaced membership was changed")
					}
				}
				return
			}
			if mode == "in_dungeon" {
				ack, _ := splitGameServerUpperPacket(t, ac.write.Bytes())
				if ack.Header.MsgID != 665 {
					t.Fatal("reordered active dungeon")
				}
			} else if mode != "write_failure" {
				checkRaidExitWire(t, s, departing, kick, departing.selectedCharacterID, survivor.selectedCharacterID)
			}
			snap, ok := m.SnapshotByID(id)
			if !ok || snap.Leader != survivor.selectedCharacterID || len(snap.Members) != 1 {
				t.Fatalf("survivor lost %+v", snap)
			}
			for _, f := range splitUpperFrames(t, sc.write.Bytes()) {
				if f.msgID == 665 || (f.msgID == 153 && len(parseRealtimeInfoRows(t, f.body)) == 0) || (f.msgID == 9 && len(f.body) > 9 && f.body[9] >= 2 && binary.LittleEndian.Uint16(f.body[4:]) == currentSceneActorObjectKey(survivor.selectedCharacterID)) {
					t.Fatalf("survivor cleared %v %x", f.msgID, f.body)
				}
			}
			if mode == "last" {
				sc.write.Reset()
				if err := s.handleGameCommand(survivor, 1, 665, []byte{0, 0}); err != nil {
					t.Fatal(err)
				}
				checkRaidExitWire(t, s, survivor, false, survivor.selectedCharacterID)
				if _, ok := m.SnapshotByID(id); ok {
					t.Fatal("last party retained")
				}
			}
		})
	}
}

func TestRaidExitOrderWaiting(t *testing.T) {
	s, p, _ := antonWaitingAreaFixture(t)
	key := uint32(23<<16 | 29)
	s.raids = map[uint32]*runtimeRaidState{key: {RaidKey: key, LeaderID: 29, CurrentLayout: true, Members: []runtimeRaidMemberState{{CharID: 29}}}}
	if err := s.handleTownSetUserArea(p, buildTownMoveRequest(19, 2, 100, 200, 5)); err != nil {
		t.Fatal(err)
	}
	if !s.currentAntonWaitingAreaPresence(p) {
		t.Fatal("missing waiting area")
	}
	createReturnTestParty(t, s, p)
	p.conn.(*bufferConn).write.Reset()
	if err := s.handleOnlineLeaveRaid(p, 665, []byte{0, 0}); err != nil {
		t.Fatal(err)
	}
	checkRaidExitWire(t, s, p, false, 29)
	if info, ok := s.onlinePlayers.PlayerForCharacter(29); !ok || info.AreaID != 0 || info.Instance != 29 {
		t.Fatal("gate return lost")
	}
}

func TestRaidExitOrderReplacedBinding(t *testing.T) {
	s, a, b, ac, _, _ := prepareApprovedCurrentRaid(t)
	id := createReturnTestParty(t, s, a, b)
	old, ok := s.boundGameSessionCharacterSnapshot(a)
	if !ok {
		t.Fatal("no first session")
	}
	fresh := &gameSession{conn: &bufferConn{}, accountID: a.accountID, channel: a.channel, selectedCharacterID: old.character}
	s.bindGameSessionCharacter(fresh, old.character)
	s.promoteResidentGameSession(fresh, old.character)
	if s.boundGameSessionCharacterCurrent(old) {
		t.Fatal("old session still primary")
	}
	ac.write.Reset()
	exit, err := s.leaveRuntimePartyForRaidExit(a)
	if err != nil || exit.changed || ac.write.Len() != 0 {
		t.Fatalf("stale leave: changed=%t err=%v", exit.changed, err)
	}
	if snap, found := s.runtimePartyManagerForService().SnapshotByID(id); !found || len(snap.Members) != 2 {
		t.Fatal("replacement was evicted")
	}
}
