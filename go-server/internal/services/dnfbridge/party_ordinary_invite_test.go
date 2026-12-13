package dnfbridge

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"testing"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/party"
)

func ordinaryPeerSessions(t *testing.T) (*Service, *gameSession, *gameSession, *bufferConn, *bufferConn) {
	t.Helper()
	s, a, b := newInviteAcceptSessions(t)
	s.options.currentClientVersion = "official-24.9"
	return s, a, b, a.conn.(*bufferConn), b.conn.(*bufferConn)
}

func ordinaryPeerCommand(t *testing.T, s *Service, p *gameSession, op uint16, body []byte) {
	t.Helper()
	if handled, err := s.handleOnlinePartyCommand(p, op, body); err != nil || !handled {
		t.Fatalf("op%d handled=%t err=%v", op, handled, err)
	}
}

func expectOnlyPeerFrame(t *testing.T, c *bufferConn, class byte, op uint16, body []byte) {
	t.Helper()
	packet, rest := splitGameServerUpperPacket(t, c.write.Bytes())
	if packet.Header.Classification != class || packet.Header.MsgID != op || !bytes.Equal(packet.Body, body) || len(rest) != 0 {
		t.Fatalf("want %d/%d %x, got %+v %x trailing=%x", class, op, body, packet.Header, packet.Body, rest)
	}
	c.write.Reset()
}

func sendOrdinaryInvite(t *testing.T, s *Service, a, b *gameSession, mode byte) {
	t.Helper()
	body := requestPeerPartyInviteBody(b.selectedCharacterID)
	body[2] = mode
	ordinaryPeerCommand(t, s, a, 10, body)
	expectOnlyPeerFrame(t, a.conn.(*bufferConn), 1, 10, []byte{1})
	req, err := party.DecodeRequestPeerRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	expectOnlyPeerFrame(t, b.conn.(*bufferConn), 0, 7, party.BuildRequestPeerNotice(a.selectedCharacterID, req))
}

func TestOrdinaryInviteDeclineConsumesOnceAndAllowsImmediateRetry(t *testing.T) {
	s, a, b, src, dst := ordinaryPeerSessions(t)
	sendOrdinaryInvite(t, s, a, b, 0)
	decline := append(buildResponsePeerBody(1001, 0, 0), 133, 0)
	wrong := &gameSession{conn: &bufferConn{}, channel: a.channel}
	s.bindGameSessionCharacter(wrong, 1003)
	ordinaryPeerCommand(t, s, wrong, 11, decline)
	for _, bad := range [][]byte{decline[:8], append(append([]byte{}, decline...), 0),
		append(buildResponsePeerBody(1003, 0, 0), 133, 0),
		append(buildResponsePeerBody(1001, 0, 1), 133, 0),
		append(buildResponsePeerBody(1001, 12, 0), 133, 0),
		append(buildResponsePeerBody(1001, 0, 0), 132, 0),
		buildResponsePeerBody(1001, 12, 0)} {
		ordinaryPeerCommand(t, s, b, 11, bad)
	}
	if src.write.Len()+dst.write.Len()+wrong.conn.(*bufferConn).write.Len() != 0 {
		t.Fatal("bad response wrote a frame")
	}
	ordinaryPeerCommand(t, s, b, 11, decline)
	expectOnlyPeerFrame(t, src, 1, 10, []byte{0, 19, 0})
	expectOnlyPeerFrame(t, dst, 1, 11, []byte{0, 133, 0})
	ordinaryPeerCommand(t, s, b, 11, decline)
	ordinaryPeerCommand(t, s, b, 11, decline[:7])
	if src.write.Len()+dst.write.Len() != 0 || len(s.runtimePartyManagerForService().Snapshots()) != 0 {
		t.Fatal("replay wrote frames or created a party")
	}
	sendOrdinaryInvite(t, s, a, b, 0)
	ordinaryPeerCommand(t, s, b, 11, decline[:7])
	if snap, ok := s.runtimePartyManagerForService().SnapshotByUser(1002, b.characterGeneration); !ok || snap.Leader != 1001 || len(snap.Members) != 2 {
		t.Fatalf("reinvite: %+v", snap)
	}
}

func TestOrdinaryDeclineCannotConsumeNewModeOrGeneration(t *testing.T) {
	s, a, b, src, dst := ordinaryPeerSessions(t)
	decline := append(buildResponsePeerBody(1001, 0, 0), 133, 0)
	sendOrdinaryInvite(t, s, a, b, 12)
	ordinaryPeerCommand(t, s, b, 11, decline)
	m := s.runtimePartyManagerForService()
	if _, ok := m.ConsumePeerRequest(1002, b.characterGeneration, 1001, a.characterGeneration, 12); !ok {
		t.Fatal("mode 0 consumed mode 12")
	}
	for _, gens := range [][2]uint64{{b.characterGeneration + 1, a.characterGeneration}, {b.characterGeneration, a.characterGeneration + 1}} {
		if !m.RecordInvite(1002, gens[0], 1001, gens[1], 0, 0) {
			t.Fatal("seed")
		}
		ordinaryPeerCommand(t, s, b, 11, decline)
		if _, ok := m.ConsumePeerRequest(1002, gens[0], 1001, gens[1], 0); !ok {
			t.Fatal("different generation lost")
		}
	}
	replacement := &gameSession{conn: &bufferConn{}, channel: b.channel}
	s.bindGameSessionCharacter(replacement, 1002)
	s.promoteResidentGameSession(replacement, 1002)
	if !m.RecordInvite(1002, replacement.characterGeneration, 1001, a.characterGeneration, 0, 0) {
		t.Fatal("replacement prompt")
	}
	ordinaryPeerCommand(t, s, b, 11, decline)
	if _, ok := m.ConsumePeerRequest(1002, replacement.characterGeneration, 1001, a.characterGeneration, 0); !ok {
		t.Fatal("old socket consumed replacement prompt")
	}
	if src.write.Len()+dst.write.Len()+replacement.conn.(*bufferConn).write.Len() != 0 {
		t.Fatal("stale reply wrote frames")
	}
}

func TestOrdinaryPeerSingleAdmissionFailure(t *testing.T) {
	for _, mode := range []byte{0, 12} {
		for _, reason := range []string{"channel", "pvp", "trade", "leader_unavailable", "offline"} {
			t.Run(fmt.Sprintf("%d/%s", mode, reason), func(t *testing.T) {
				s, a, b, src, dst := ordinaryPeerSessions(t)
				m := s.runtimePartyManagerForService()
				target, code := uint16(1002), byte(3)
				switch reason {
				case "channel":
					b.channel.ID++
				case "pvp":
					a.channel.Group = "pvp"
					code = 19
				case "trade":
					if _, ok := m.RecordOnlinePeerRequest(1002, b.characterGeneration, 1003, 3, 1); !ok {
						t.Fatal("trade")
					}
				case "leader_unavailable":
					created := m.Create(party.RuntimePartyMember{UserID: 1003, SessionGeneration: 3}, alignedcmd.PartyState{})
					if !created.OK || !m.Join(created.Party.ID, party.RuntimePartyMember{UserID: 1002, SessionGeneration: b.characterGeneration}).OK {
						t.Fatal("target party")
					}
				case "offline":
					target = 1111
				}
				body := requestPeerPartyInviteBody(target)
				body[2] = mode
				ordinaryPeerCommand(t, s, a, 10, body)
				expectOnlyPeerFrame(t, src, 1, 10, []byte{0, code, mode})
				if dst.write.Len() != 0 {
					t.Fatal("rejected request forwarded")
				}
				if _, ok := m.ConsumePeerRequest(1002, b.characterGeneration, 1001, a.characterGeneration, mode); ok {
					t.Fatal("rejected prompt registered")
				}
				if reason == "trade" {
					if _, ok := m.ConsumePeerRequest(1002, b.characterGeneration, 1003, 3, 1); !ok {
						t.Fatal("trade disturbed")
					}
				}
				if reason == "pvp" || reason == "channel" {
					ordinaryPeerCommand(t, s, a, 11, buildResponsePeerBody(1002, mode, 0))
					expectOnlyPeerFrame(t, src, 1, 11, []byte{0, code, mode})
					if dst.write.Len() != 0 {
						t.Fatal("rejected response forwarded")
					}
				}
			})
		}
	}
}

func TestOrdinaryPeerFullAndChangedTargetNeverSendSuccess(t *testing.T) {
	for _, change := range []string{"full", "transfer", "replacement", "new_party"} {
		t.Run(change, func(t *testing.T) {
			s, a, b, src, dst := ordinaryPeerSessions(t)
			m := s.runtimePartyManagerForService()
			leader := party.RuntimePartyMember{UserID: 1001, SessionGeneration: a.characterGeneration}
			settings := alignedcmd.PartyState{MaxMembers: 2}
			var id uint16
			if change != "new_party" {
				id = m.Create(leader, settings).Party.ID
				if id == 0 {
					t.Fatal("leader party")
				}
			}
			sendOrdinaryInvite(t, s, a, b, 12)
			switch change {
			case "full", "transfer":
				if !m.Join(id, party.RuntimePartyMember{UserID: 1003, SessionGeneration: 3}).OK {
					t.Fatal("fill party")
				}
				if change == "transfer" && !m.TransferLeader(1001, a.characterGeneration, 1003, 3).OK {
					t.Fatal("transfer")
				}
			case "replacement", "new_party":
				if !m.Create(leader, settings).OK {
					t.Fatal("create new target")
				}
			}
			body := buildResponsePeerBody(1001, 12, 0)
			ordinaryPeerCommand(t, s, b, 11, body)
			if change == "full" {
				expectOnlyPeerFrame(t, src, 1, 10, []byte{0, 3, 12})
				expectOnlyPeerFrame(t, dst, 1, 11, []byte{0, 3, 12})
			}
			ordinaryPeerCommand(t, s, b, 11, body)
			if _, ok := m.SnapshotByUser(1002, 0); ok || src.write.Len()+dst.write.Len() != 0 {
				t.Fatal("changed party or replay accepted")
			}
		})
	}
}

type ordinaryInviteWire struct {
	bufferConn
	observe func(byte, uint16) error
}

func (c *ordinaryInviteWire) Write(data []byte) (int, error) {
	if err := c.observe(data[0], binary.LittleEndian.Uint16(data[1:3])); err != nil {
		return 0, err
	}
	return c.bufferConn.Write(data)
}

func TestOrdinaryInviteCommittedBeforeFirstWriteAndProjectionSurvivesFailure(t *testing.T) {
	for _, fail := range []string{"none", "ack", "notice", "prior"} {
		t.Run(fail, func(t *testing.T) {
			s, a, b, _, _ := ordinaryPeerSessions(t)
			m := s.runtimePartyManagerForService()
			sendOrdinaryInvite(t, s, a, b, 0)
			priorWrites := 0
			if fail == "prior" {
				// The joiner's previous lobby has a survivor whose wire fails.
				peer := &gameSession{channel: a.channel, conn: &ordinaryInviteWire{observe: func(byte, uint16) error { priorWrites++; return net.ErrClosed }}}
				s.bindGameSessionCharacter(peer, 1003)
				created := m.Create(party.RuntimePartyMember{UserID: 1003, SessionGeneration: peer.characterGeneration}, alignedcmd.PartyState{})
				if !created.OK || !m.Join(created.Party.ID, party.RuntimePartyMember{UserID: 1002, SessionGeneration: b.characterGeneration}).OK {
					t.Fatal("seed prior party")
				}
			}
			var writes []string
			var revision uint64
			observe := func(label string) *ordinaryInviteWire {
				return &ordinaryInviteWire{observe: func(class byte, op uint16) error {
					if len(writes) == 0 {
						got, ok := m.SnapshotByUser(1002, b.characterGeneration)
						if !ok || got.Leader != 1001 || len(got.Members) != 2 {
							t.Errorf("membership before first write: %+v", got)
						}
						revision = got.MembershipRevision
					}
					writes = append(writes, fmt.Sprintf("%s/%d/%d", label, class, op))
					if (fail == "ack" && class == 1 && op == 11) || (fail == "notice" && class == 0 && op == 8) {
						return net.ErrClosed
					}
					return nil
				}}
			}
			src, dst := observe("a"), observe("b")
			a.conn, b.conn = src, dst
			body := buildResponsePeerBody(1001, 0, 0)
			err := s.handleOnlineResponsePeer(b, 11, body)
			if (fail == "ack" && !errors.Is(err, net.ErrClosed)) || (fail != "ack" && err != nil) {
				t.Fatalf("write error: %v", err)
			}
			if fail == "prior" && priorWrites == 0 {
				t.Fatal("prior projection was not exercised")
			}
			if len(writes) < 3 || writes[0] != "b/1/11" || writes[1] != "a/0/8" {
				t.Fatalf("write order: %v", writes)
			}
			after, ok := m.SnapshotByUser(1002, b.characterGeneration)
			if !ok || revision != after.MembershipRevision || after.ID == 0 || len(after.Members) != 2 {
				t.Fatalf("commit lost: %+v", after)
			}
			for _, p := range []*gameSession{a, b} {
				if got := runtimePartyStateSnapshot(p); got.PartyID != int(after.ID) || len(got.Members) != 2 {
					t.Fatalf("missing projection: %+v", got)
				}
			}
			for _, conn := range []*ordinaryInviteWire{src, dst} {
				for wire := conn.write.Bytes(); len(wire) > 0; {
					packet, rest := splitGameServerUpperPacket(t, wire)
					if packet.Header.Classification == 1 && (packet.Header.MsgID == 10 || packet.Header.MsgID == 11) && packet.Body[0] == 0 {
						t.Fatalf("failure after committed join: %+v", packet)
					}
					wire = rest
				}
			}
			n := len(writes)
			ordinaryPeerCommand(t, s, b, 11, body)
			if len(writes) != n {
				t.Fatalf("replay: %v", writes[n:])
			}
		})
	}
}
