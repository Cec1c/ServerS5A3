package party

import (
	"maps"
	"reflect"
	"testing"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
)

func TestRuntimePartyStaleDepartureCannotChangeMembership(t *testing.T) {
	m := NewRuntimePartyManager()
	old := m.Create(testRuntimePartyMember(1, 10), alignedcmd.PartyState{})
	other := m.Create(testRuntimePartyMember(2, 20), alignedcmd.PartyState{})
	if !old.OK || !other.OK || !m.Join(old.Party.ID, testRuntimePartyMember(3, 30)).OK {
		t.Fatal("seed parties")
	}
	before, index := m.Snapshots(), maps.Clone(m.byUser)
	stale := testRuntimePartyMember(1, 11)
	for _, op := range []func() RuntimePartyResult{
		func() RuntimePartyResult { return m.Join(other.Party.ID, stale) },
		func() RuntimePartyResult { return m.Create(stale, alignedcmd.PartyState{}) },
	} {
		if got := op(); got.OK || got.Reason != "stale_session" || got.PriorLeave != nil {
			t.Fatalf("stale departure = %+v", got)
		}
		if !reflect.DeepEqual(before, m.Snapshots()) || !maps.Equal(index, m.byUser) {
			t.Fatalf("stale departure changed parties or index: %+v %v", m.Snapshots(), m.byUser)
		}
	}
}

func TestRuntimeInviteRetirementNeverUsesWildcard(t *testing.T) {
	m := NewRuntimePartyManager()
	if !m.Create(testRuntimePartyMember(5, 1), alignedcmd.PartyState{}).OK ||
		!m.RecordInvite(5, 2, 1, 1, 0, 0) || !m.RecordInvite(9, 1, 5, 2, 0, 0) {
		t.Fatal("seed old membership and replacement prompts")
	}
	m.ClearSessionInvites(5, 0)
	if !m.LeaveCurrent(5).OK {
		t.Fatal("expected old membership to retire")
	}
	if _, ok := m.ConsumePeerRequest(5, 2, 1, 1, 0); !ok {
		t.Fatal("replacement incoming prompt lost")
	}
	if _, ok := m.ConsumePeerRequest(9, 1, 5, 2, 0); !ok {
		t.Fatal("replacement outgoing prompt lost")
	}
}

func TestRuntimeTradeConflictUsesBothSessionGenerations(t *testing.T) {
	for _, test := range []struct {
		recipient, requester uint16
		mode                 byte
	}{{5, 9, 0}, {5, 9, 12}, {5, 9, 1}, {9, 5, 1}, {1, 9, 1}, {9, 1, 1}} {
		m := NewRuntimePartyManager()
		if _, ok := m.RecordOnlinePeerRequest(5, 1, 1, 1, 1); !ok {
			t.Fatal("seed trade")
		}
		if _, ok := m.RecordOnlinePeerRequest(test.recipient, 1, test.requester, 1, test.mode); ok {
			t.Fatalf("same generation conflict admitted %+v", test)
		}
		if _, ok := m.RecordOnlinePeerRequest(test.recipient, 2, test.requester, 2, test.mode); !ok {
			t.Fatalf("old trade blocked a new generation %+v", test)
		}
	}
}
