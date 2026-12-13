package party

import (
	"testing"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
)

func TestOrdinaryPeerDeclineEnvelope(t *testing.T) {
	body := []byte{5, 0, 0, 0, 0, 0, 0, 133, 0}
	if r, err := DecodeResponsePeerRequest(body); err != nil || r.TargetID != 5 || r.Mode != 0 || r.Value != 0 || r.RejectReason != 133 {
		t.Fatalf("decline = %+v %v", r, err)
	}
	for _, mode := range []byte{0, 1, 4, 12, 13} {
		frame := append([]byte(nil), body[:7]...)
		frame[2] = mode
		if r, err := DecodeResponsePeerRequest(frame); err != nil || r.Mode != mode || r.RejectReason != 0 {
			t.Fatalf("7-byte response changed: %+v %v", r, err)
		}
	}
	for mode := 0; mode <= 255; mode++ {
		frame := append([]byte(nil), body...)
		frame[2] = byte(mode)
		if _, err := DecodeResponsePeerRequest(frame); (err == nil) != (mode == 0 || mode == 1) {
			t.Fatalf("nine-byte mode %d: %v", mode, err)
		}
	}
	for _, i := range []int{3, 4, 5, 6, 7, 8} {
		frame := append([]byte(nil), body...)
		frame[i] ^= 1
		if _, err := DecodeResponsePeerRequest(frame); err == nil {
			t.Fatalf("accepted %x", frame)
		}
	}
	if _, err := DecodeResponsePeerRequest([]byte{5, 0, 1, 3, 0, 0, 0, 133, 0}); err != nil {
		t.Fatal("trade value rejected")
	}
}

func TestOrdinaryPeerCommitChecksTargetUnderJoinLock(t *testing.T) {
	m := NewRuntimePartyManager()
	leader, other, joiner := testRuntimePartyMember(1, 1), testRuntimePartyMember(2, 2), testRuntimePartyMember(3, 3)
	initial := m.Create(leader, alignedcmd.PartyState{})
	req, ok := m.RecordOnlinePeerRequest(3, 3, 1, 1, 0)
	if !initial.OK || !ok {
		t.Fatal("seed prompt")
	}
	if _, ok := m.ConsumePeerRequest(3, 3, 1, 1, 0); !ok {
		t.Fatal("consume prompt")
	}
	if !m.Join(initial.Party.ID, other).OK || !m.TransferLeader(1, 1, 2, 2).OK {
		t.Fatal("change leader")
	}
	if got := m.JoinPeerRequest(req, joiner, leader, alignedcmd.PartyState{}); got.OK || got.Reason != "peer_target_changed" {
		t.Fatalf("joined a changed party: %+v", got)
	}
	if _, ok := m.SnapshotByUser(3, 0); ok {
		t.Fatal("joiner moved")
	}
}

func TestOrdinaryPeerFailedFirstJoinLeavesNoNewLobby(t *testing.T) {
	m := NewRuntimePartyManager()
	leader, joiner := testRuntimePartyMember(1, 1), testRuntimePartyMember(2, 2)
	req := RuntimePeerRequest{AnchorID: 1, JoinerID: 2}
	if got := m.JoinPeerRequest(req, joiner, leader, alignedcmd.PartyState{MaxMembers: 1}); got.Reason != "party_full" || len(m.Snapshots()) != 0 {
		t.Fatalf("partial create: %+v", got)
	}
	if !m.Create(testRuntimePartyMember(2, 1), alignedcmd.PartyState{}).OK {
		t.Fatal("seed old membership")
	}
	if got := m.JoinPeerRequest(req, joiner, leader, alignedcmd.PartyState{}); got.Reason != "stale_session" || len(m.Snapshots()) != 1 {
		t.Fatalf("partial stale join: %+v", got)
	}
}
