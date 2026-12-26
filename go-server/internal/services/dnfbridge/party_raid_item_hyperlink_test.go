package dnfbridge

import (
	"bytes"
	"encoding/binary"
	"testing"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
)

func TestPartyItemHyperlinkRoutesOnlyToCurrentMembersAsNoti371(t *testing.T) {
	s, peers, _ := guildHallFixture(t)
	partyChatGroup(t, s, peers, 29, 31)
	item := bytes.Repeat([]byte{0x5A}, currentItemHyperlinkItemSize)
	body := buildCurrentHyperlinkBodyForTest(currentPartyChatType, 0xFFFF, 0, []byte("look party"), [][]byte{item})
	handled, err := s.handleOnlineSocialCommand(peers[29], uint16(dnfenum.CmdPacketItemHyperlinkMessage), body)
	if err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	ack, rest := splitCurrentGameServerUpperPacketAuto(t, peers[29].conn.(*bufferConn).write.Bytes())
	if ack.Header.Classification != dnfproto.DefaultChannelClassification ||
		ack.Header.MsgID != uint16(dnfenum.CmdPacketItemHyperlinkMessage) ||
		!bytes.Equal(ack.Body, []byte{1}) {
		t.Fatalf("party hyperlink ack=%+v body=%x", ack.Header, ack.Body)
	}
	echo, rest := splitCurrentGameServerUpperPacketAuto(t, rest)
	want := buildCurrentPartyItemHyperlinkBody(0, rosterNameBytes("角色29"), []byte("look party"), [][]byte{item})
	if echo.Header.Classification != 0 || echo.Header.MsgID != currentGuildItemHyperlinkNotifyOpcode ||
		!bytes.Equal(echo.Body, want) || len(rest) != 0 {
		t.Fatalf("party hyperlink echo=%+v body=%x want=%x rest=%d", echo.Header, echo.Body, want, len(rest))
	}
	notice, rest := splitCurrentGameServerUpperPacketAuto(t, peers[31].conn.(*bufferConn).write.Bytes())
	if notice.Header.Classification != 0 || notice.Header.MsgID != currentGuildItemHyperlinkNotifyOpcode ||
		!bytes.Equal(notice.Body, want) || len(rest) != 0 {
		t.Fatalf("party hyperlink peer=%+v body=%x want=%x rest=%d", notice.Header, notice.Body, want, len(rest))
	}
	for _, id := range []uint16{30, 32, 33} {
		requireGuildChatNotice(t, peers[id], 0)
	}
}

func TestPartyItemHyperlinkRejectsSoloPlayer(t *testing.T) {
	s, peers, _ := guildHallFixture(t)
	item := bytes.Repeat([]byte{0x11}, currentItemHyperlinkItemSize)
	body := buildCurrentHyperlinkBodyForTest(currentPartyChatType, 0xFFFF, 0, []byte("solo"), [][]byte{item})
	handled, err := s.handleOnlineSocialCommand(peers[29], uint16(dnfenum.CmdPacketItemHyperlinkMessage), body)
	if err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	ack, rest := splitCurrentGameServerUpperPacketAuto(t, peers[29].conn.(*bufferConn).write.Bytes())
	if !bytes.Equal(ack.Body, []byte{0, 1}) || len(rest) != 0 {
		t.Fatalf("solo party hyperlink should reject: body=%x rest=%d", ack.Body, len(rest))
	}
}

func TestRaidItemHyperlinkMemberAndLeaderBroadcastNoti372(t *testing.T) {
	item := bytes.Repeat([]byte{0x3C}, currentItemHyperlinkItemSize)
	for _, tc := range []struct {
		name string
		typ  byte
		hint uint16
	}{
		{name: "member_hint_ffff", typ: currentRaidChatType, hint: 0xFFFF},
		{name: "leader_hint_source", typ: currentRaidLeaderChatType, hint: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, leader, member, lc, mc, state := prepareApprovedCurrentRaid(t)
			source, sourceConn, peerConn := member, mc, lc
			if tc.typ == currentRaidLeaderChatType {
				source, sourceConn, peerConn = leader, lc, mc
			}
			hint := tc.hint
			if hint == 0 {
				hint = source.selectedCharacterID
			}
			// Members in separate scenes must receive NOTI 372 without town actor lookup.
			s.onlinePlayers.LeaveArea(member.selectedCharacterID)
			body := buildCurrentHyperlinkBodyForTest(tc.typ, hint, 0, []byte("raid gear"), [][]byte{item})
			handled, err := s.handleOnlineSocialCommand(source, uint16(dnfenum.CmdPacketItemHyperlinkMessage), body)
			if err != nil || !handled {
				t.Fatalf("handled=%v err=%v", handled, err)
			}
			ack, rest := splitGameServerUpperPacket(t, sourceConn.write.Bytes())
			echo, rest := splitGameServerUpperPacket(t, rest)
			peer, trailing := splitGameServerUpperPacket(t, peerConn.write.Bytes())
			name := state.Members[runtimeRaidMemberIndex(state, source.selectedCharacterID)].Name
			want := buildCurrentRaidItemHyperlinkNoticeBody(tc.typ, byte(state.RaidKey>>24), byte(state.RaidKey>>16),
				source.selectedCharacterID, rosterNameBytes(name), []byte("raid gear"), [][]byte{item})
			if ack.Header.MsgID != uint16(dnfenum.CmdPacketItemHyperlinkMessage) || ack.Header.Classification != 1 || !bytes.Equal(ack.Body, []byte{1}) ||
				echo.Header.MsgID != currentRaidItemHyperlinkNotifyOpcode || echo.Header.Classification != 0 || !bytes.Equal(echo.Body, want) ||
				peer.Header.MsgID != currentRaidItemHyperlinkNotifyOpcode || peer.Header.Classification != 0 || !bytes.Equal(peer.Body, want) ||
				len(rest) != 0 || len(trailing) != 0 {
				t.Fatalf("raid hyperlink mismatch: ack=%+v echo=%+v peer=%+v rest=%d trailing=%d", ack.Header, echo.Header, peer.Header, len(rest), len(trailing))
			}
		})
	}
}

func TestRaidItemHyperlinkRejectsNonleaderNonmemberAndCrossChannel(t *testing.T) {
	item := bytes.Repeat([]byte{0x4D}, currentItemHyperlinkItemSize)
	for _, mode := range []string{"nonleader", "nonmember", "channel"} {
		t.Run(mode, func(t *testing.T) {
			s, _, member, lc, mc, _ := prepareApprovedCurrentRaid(t)
			typ := currentRaidChatType
			switch mode {
			case "nonleader":
				typ = currentRaidLeaderChatType
			case "nonmember":
				s.removeRuntimeRaidMember(member.selectedCharacterID)
			case "channel":
				member.channel.ID = 24
			}
			body := buildCurrentHyperlinkBodyForTest(typ, 0xFFFF, 0, []byte("denied"), [][]byte{item})
			if _, err := s.handleOnlineSocialCommand(member, uint16(dnfenum.CmdPacketItemHyperlinkMessage), body); err != nil {
				t.Fatal(err)
			}
			ack, trailing := splitGameServerUpperPacket(t, mc.write.Bytes())
			if !bytes.Equal(ack.Body, []byte{0, 1}) || len(trailing) != 0 || lc.write.Len() != 0 {
				t.Fatalf("mode %s should reject: ack=%x trailing=%d peer=%d", mode, ack.Body, len(trailing), lc.write.Len())
			}
		})
	}
	// Verify wire offset sanity for NOTI 372 item count and payload.
	want := buildCurrentRaidItemHyperlinkNoticeBody(currentRaidChatType, 1, 23, 77, []byte("A"), []byte("B"), [][]byte{item})
	if want[0] != 55 || want[1] != 1 || want[2] != 0 || want[3] != 23 || binary.LittleEndian.Uint16(want[4:6]) != 77 {
		t.Fatalf("unexpected NOTI 372 header: %x", want[:6])
	}
}
