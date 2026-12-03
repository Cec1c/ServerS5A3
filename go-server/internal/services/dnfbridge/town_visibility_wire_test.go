package dnfbridge

import (
	"context"
	"encoding/binary"
	"fmt"
	"strconv"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/town"
)

func townVisibilityFixture(t *testing.T, n int) (*Service, []onlinePlayerInfo) {
	t.Helper()
	repos, s, first, second, _, _ := newTownCoPresenceTestService(t)
	table, err := town.Load(context.Background(), townMoveTestSource{"town/town.lst": "38 `town.twn`", "town/town.twn": "[area]\n2 `town/ordinary.map` `[normal]`\n[/area]"}, town.Options{})
	if err != nil {
		t.Fatal(err)
	}
	s.townCatalog = table
	s.options.currentClientVersion = "official-24.9"
	t.Setenv(townDisplayOnlyEnv, "on")
	rows := make([]onlinePlayerInfo, n)
	for i := range rows {
		id := uint16(1001 + i)
		p := first
		if i == 1 {
			p = second
		}
		if i > 1 {
			account := fmt.Sprintf("dnf:%d", i+1)
			if err := repos.Account.Save(context.Background(), repo.AccountRecord{AccountID: account, State: "active"}); err != nil {
				t.Fatal(err)
			}
			if err := repos.Character.Save(context.Background(), repo.CharacterRecord{CharacterID: strconv.Itoa(int(id)), AccountID: account, Name: fmt.Sprintf("p%d", i), Job: "1", Level: 90}); err != nil {
				t.Fatal(err)
			}
			p = &gameSession{conn: &bufferConn{}, channel: first.channel, accountID: account, selectedCharacterID: id, townActorOwnerChannel: 42, connectionTownActorOwnerChannel: 42}
			s.bindGameSessionCharacter(p, id)
		}
		rows[i] = onlinePlayerInfo{Session: p, CharacterID: id, AccountID: p.accountID, TownID: 38, AreaID: 2, PositionX: uint16(i * 10)}
		s.onlinePlayers.EnterArea(&rows[i])
	}
	return s, rows
}

func TestTownVisibilityWireConvergence(t *testing.T) {
	for _, n := range []int{80, 100, 150} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			s, p := townVisibilityFixture(t, n)
			v := p[0]
			m := s.onlinePlayers
			reconcile := func(want int) {
				t.Helper()
				if err := s.reconcileTownViewer(v, nil); err != nil {
					t.Fatal(err)
				}
				if got := len(m.visualPeers(v.CharacterID, false, true)); got != want {
					t.Fatalf("installed %d want %d", got, want)
				}
			}
			reconcile(30)
			frames := townDisplayFrames(t, v.Session.conn.(*bufferConn).write.Bytes())
			counts := map[uint16]int{}
			for _, f := range frames {
				counts[f.msgID]++
				if f.msgID == 2 && f.body[0] != 0 {
					t.Fatal("full mode1 for ordinary actor")
				}
			}
			if counts[2] != 30 || counts[23] != 30 {
				t.Fatalf("initial frames %v", counts)
			}
			old := p[30]
			version, ok := m.installedVisualVersion(v.CharacterID, old.CharacterID)
			if !ok {
				t.Fatal("missing boundary edge")
			}
			t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_CAP", "25")
			reconcile(25)
			if m.visualCurrent(v.CharacterID, old.CharacterID, version, true) {
				t.Fatal("stale edge survived")
			}
			countLeave := 0
			for _, f := range townDisplayFrames(t, v.Session.conn.(*bufferConn).write.Bytes()) {
				if f.msgID == 6 {
					countLeave++
				}
			}
			if countLeave != 5 {
				t.Fatalf("prune notifications %d", countLeave)
			}
			hidden := p[n-1]
			if !m.PeerInSameArea(v.CharacterID, hidden.CharacterID) || len(m.PeersInSameArea(v.CharacterID)) != n-1 {
				t.Fatal("logical area clipped")
			}
			m.updateVisualPosition(hidden.CharacterID, hidden.Session, 1, 0, 0, 100)
			m.LeaveArea(p[1].CharacterID)
			reconcile(25)
			if _, ok := m.installedVisualVersion(v.CharacterID, hidden.CharacterID); !ok {
				t.Fatal("vacancy did not use moved actor")
			}
			t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_CAP", "0")
			reconcile(n - 2)
			t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_CAP", "25")
			t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_MODE", "shadow")
			reconcile(n - 2)
			if m.visual.visible[v.CharacterID].shadowCount != 25 {
				t.Fatal("missing shadow calculation")
			}
			t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_MODE", "off")
			reconcile(n - 2)
			m.LeaveArea(v.CharacterID)
			if len(m.visual.visible) != 0 || len(m.visual.watchers) != 0 {
				t.Fatal("dangling visual index")
			}
		})
	}
}

func TestTownVisibilityProtectedWire(t *testing.T) {
	s, p := townVisibilityFixture(t, 6)
	t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_CAP", "1")
	v := p[0]
	m := s.onlinePlayers
	s.gameplayTimers = newFakeCurrentDungeonDeathTimerQueue()
	party := alignedcmd.PartyState{PartyID: 7, UserID: v.CharacterID, Members: []alignedcmd.PartyMemberState{{UserID: v.CharacterID}, {UserID: p[2].CharacterID}}}
	storeRuntimePartyState(v.Session, party)
	storeRuntimePartyState(p[2].Session, party)
	s.pinTownSpeaker(p[5].Session)
	s.expertJobStores = map[uint16]*currentExpertJobStore{p[4].CharacterID: {OwnerCharacterID: p[4].CharacterID, OwnerSession: p[4].Session}}
	if err := s.reconcileTownViewer(v, nil); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{2, 4, 5} {
		if _, ok := m.installedVisualVersion(v.CharacterID, p[i].CharacterID); !ok {
			t.Fatalf("missing mandatory actor %d", i)
		}
	}
	q := s.gameplayTimers.(*fakeCurrentDungeonDeathTimerQueue)
	q.now = q.now.Add(30 * time.Second)
	if err := s.reconcileTownViewer(v, nil); err != nil {
		t.Fatal(err)
	}
	var removed []uint16
	for _, f := range townDisplayFrames(t, v.Session.conn.(*bufferConn).write.Bytes()) {
		if f.msgID == 6 {
			removed = append(removed, binary.LittleEndian.Uint16(f.body))
		}
	}
	if len(removed) != 1 || removed[0] != p[5].CharacterID {
		t.Fatalf("pruned %v", removed)
	}
}

func TestTownVisibilityMoveTail(t *testing.T) {
	s, p := townVisibilityFixture(t, 16)
	q := newFakeCurrentDungeonDeathTimerQueue()
	s.gameplayTimers = q
	v, a := p[0], p[1]
	startTownPeerTest(t, s, v.Session, nil)
	if s.townVisibilityConfig().interval != 0 {
		t.Fatal("throttle default")
	}
	t.Setenv("DNFBRIDGE_TOWN_MOVE_MIN_INTERVAL_MS", "120")
	send := func(x uint16, state byte, count int) {
		a.PositionX = x
		a.Direction = state
		s.broadcastTownPlayerMove(&a, []onlinePlayerInfo{v}, count)
		drainTownPeerTest(t, s, v.Session)
	}
	send(1, 1, 15)
	send(2, 1, 15)
	send(3, 1, 16)
	send(4, 1, 16)
	send(5, 1, 16)
	conn := v.Session.conn.(*bufferConn)
	frames := townDisplayFrames(t, conn.write.Bytes())
	if len(frames) != 3 {
		t.Fatalf("before timer frames=%d", len(frames))
	}
	q.fire(q.task(t, len(q.tasks)-1), false)
	drainTownPeerTest(t, s, v.Session)
	send(6, 0, 16)
	frames = townDisplayFrames(t, conn.write.Bytes())
	if len(frames) != 5 || binary.LittleEndian.Uint16(frames[3].body[2:]) != 5 || binary.LittleEndian.Uint16(frames[4].body[2:]) != 6 {
		t.Fatalf("tail/stop %v", frames)
	}
}

func TestTownVisibilityAllObservers(t *testing.T) {
	for _, size := range []int{80, 100, 150} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			s, peers := townVisibilityFixture(t, size)
			update := func(rows []onlinePlayerInfo) {
				t.Helper()
				for _, v := range rows {
					if err := s.reconcileTownViewer(v, nil); err != nil {
						t.Fatal(err)
					}
					if got := len(s.onlinePlayers.visualPeers(v.CharacterID, false, true)); got != 30 {
						t.Fatalf("viewer %d has %d", v.CharacterID, got)
					}
					v.Session.conn.(*bufferConn).write.Reset()
				}
			}
			update(peers)
			a := peers[size-1]
			s.onlinePlayers.updateVisualPosition(a.CharacterID, a.Session, 2, 0, 1, 100)
			update(peers)
			s.onlinePlayers.LeaveArea(peers[0].CharacterID)
			update(peers[1:])
			s.onlinePlayers.EnterArea(&peers[0])
			update(peers)
			for _, a := range peers {
				s.onlinePlayers.LeaveArea(a.CharacterID)
			}
			if len(s.onlinePlayers.visual.visible) != 0 || len(s.onlinePlayers.visual.watchers) != 0 {
				t.Fatal("edges retained after shutdown")
			}
		})
	}
}

func TestTownVisibilityRelationshipRanking(t *testing.T) {
	s, p := townVisibilityFixture(t, 8)
	v := p[0]
	now := s.gameplayNow()
	v.Session.visualFriends.Store(&townVisualFriends{character: v.CharacterID, ids: map[uint16]bool{p[1].CharacterID: true}})
	for _, id := range []int{0, 2} {
		g := &p[id].Session.guild
		g.sameChannelPrimeGuildID = 88
		g.sameChannelPrimeViewerChar = p[id].CharacterID
	}
	v.Session.visualFocus.Store(uint32(p[3].CharacterID))
	v.Session.visualFocusUntil.Store(now.Add(time.Second).UnixNano())
	s.itemTrades = map[uint16]*onlineItemTrade{v.CharacterID: {participants: [2]uint16{v.CharacterID, p[4].CharacterID}}}
	s.raids = map[uint32]*runtimeRaidState{9: {RaidKey: 9, Members: []runtimeRaidMemberState{{CharID: v.CharacterID}, {CharID: p[5].CharacterID}}}}
	s.expertJobStores = map[uint16]*currentExpertJobStore{v.CharacterID: {OwnerCharacterID: v.CharacterID, OwnerSession: v.Session}}
	s.expertJobVisitors = map[*gameSession]uint16{p[6].Session: v.CharacterID}
	priority := s.townVisualPriorities(v, p, now)
	for i, want := range []int{townVisibleMust, 1, 1, 2, townVisibleMust, townVisibleMust, townVisibleMust, 0} {
		if priority[p[i].CharacterID] != want {
			t.Fatalf("peer %d rank %d want %d", i, priority[p[i].CharacterID], want)
		}
	}
}
