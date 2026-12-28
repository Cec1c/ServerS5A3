package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"sync"
	"testing"
	"time"

	dnfguild "longheng.io/server/internal/modules/dnf/guild"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func TestGuildOnlineRosterWireAndManagement(t *testing.T) {
	for _, tc := range []struct{ size, online int }{{3226, 127}, {450, 350}} {
		t.Run(fmt.Sprintf("%d_of_%d", tc.online, tc.size), func(t *testing.T) {
			s, peers, _ := guildRosterSizedFixture(t, tc.size, tc.online)
			viewer := peers[0]
			conn := viewer.conn.(*bufferConn)
			for _, op := range []uint16{67, 140, 67} {
				conn.write.Reset()
				guildDispatch(t, s, viewer, op, nil)
				total := tc.online
				if op == 140 {
					total = tc.size
				}
				seen := map[uint32]bool{}
				packets := 0
				for wire := conn.write.Bytes(); len(wire) > 0; {
					p, rest := splitCurrentGameServerUpperPacketAuto(t, wire)
					wire = rest
					switch p.Header.MsgID {
					case 67, 140, 141:
					default:
						continue
					}
					first := packets == 0
					if (first && p.Header.MsgID != op) || (!first && p.Header.MsgID != 141) {
						t.Fatalf("op%d packet %d opcode=%d", op, packets, p.Header.MsgID)
					}
					gid, n, ids := decodeMemberListChunkRows(t, p.Body, first, !first || op == 140)
					if gid != 1 || (first && int(n) != total) || len(ids) != min(300, total-len(seen)) {
						t.Fatalf("op%d packet %d guild=%d total=%d rows=%d", op, packets, gid, n, len(ids))
					}
					for _, id := range ids {
						if seen[id] || id == 0 || int(id) > total {
							t.Fatalf("op%d unexpected or duplicate character %d", op, id)
						}
						seen[id] = true
					}
					if first && op == 67 {
						for _, id := range ids {
							if ch, secs := guildPresenceWireRow(t, p.Body, id); ch == currentGuildMemberOfflineChannel || secs != 0 {
								t.Fatalf("offline member %d on op67: %d/%d", id, ch, secs)
							}
						}
					}
					packets++
				}
				if len(seen) != total || packets != (total+299)/300 {
					t.Fatalf("op%d rows=%d packets=%d", op, len(seen), packets)
				}
				body := guildReply(t, viewer, 70)
				_, at, ok := readCurrentRawDstr(body, 0)
				if !ok || int(binary.LittleEndian.Uint16(body[at+2:])) != tc.size {
					t.Fatal("NOTI70 lost full member count")
				}
				_, at, ok = readCurrentRawDstr(body, at+5)
				if !ok {
					t.Fatal("notice")
				}
				at += 8
				for range 2 {
					_, at, ok = readCurrentRawDstr(body, at)
					if !ok {
						t.Fatal("master name")
					}
				}
				if int(binary.LittleEndian.Uint16(body[at:])) != tc.online {
					t.Fatal("NOTI70 online count")
				}
			}
			conn.write.Reset()
			guildDispatch(t, s, viewer, 1452, nil)
			if countGuildOpcodePackets(t, conn.write.Bytes(), 1452) != 1 || countGuildOpcodePackets(t, conn.write.Bytes(), 1453) != (tc.size-1)/500 {
				t.Fatalf("grade packet count for %d members", tc.size)
			}
		})
	}
}

func TestGuildOnlineRosterEmptyAndSorted(t *testing.T) {
	g := &dnfguild.Guild{ID: 1, Name: "guild", Members: map[string]dnfguild.Member{
		"1": {CharacterID: "1", Grade: 4}, "2": {CharacterID: "2", Grade: 1}, "3": {CharacterID: "3", Grade: 0},
	}}
	for _, online := range []map[string]byte{nil, {"2": 11, "1": 11, "4": 11}} {
		chunks := buildCurrentGuildMemberListChunks(g, 67, true, false, online, time.Now(), 1)
		if len(chunks) != 1 || chunks[0].opcode != 67 {
			t.Fatal("missing terminal frame")
		}
		_, total, ids := decodeMemberListChunkRows(t, append([]byte{1}, chunks[0].body...), true, false)
		if len(online) == 0 {
			if total != 0 || len(ids) != 0 {
				t.Fatal("nonempty offline response")
			}
		} else if total != 2 || len(ids) != 2 || ids[0] != 2 || ids[1] != 1 {
			t.Fatalf("online order %v total %d", ids, total)
		}
	}
}

func TestGuildSubscribedRosterRefreshFollowsLatestOpen(t *testing.T) {
	s, peers, repos := guildRosterLargeFixture(t, 2)
	reg, err := dnfguild.Load(context.Background(), repos.Settings)
	if err != nil {
		t.Fatal(err)
	}
	s.options.guildPresenceRosterPush = true
	p := peers[0]
	conn := p.conn.(*bufferConn)
	for _, op := range []uint16{67, 140, 67} {
		guildDispatch(t, s, p, op, nil)
		guildDispatch(t, s, p, 141, nil) // a continuation doesn't change the selected mode
		conn.write.Reset()
		s.broadcastCurrentGuildMembers(reg.Guilds[1], 2)
		check := func() {
			t.Helper()
			_, total, ids := decodeMemberListChunkRows(t, guildReply(t, p, op), true, op == 140)
			want, other := 2, uint16(140)
			if op == 140 {
				want, other = 190, 67
			}
			if len(ids) != want || int(total) != want || countGuildOpcodePackets(t, conn.write.Bytes(), other) != 0 {
				t.Fatalf("op%d refresh total=%d rows=%d", op, total, len(ids))
			}
		}
		check()
		conn.write.Reset()
		bound, _ := s.boundGameSessionCharacterSnapshot(p)
		s.requestCurrentGuildPresenceRefresh(bound, 1, &guildPresenceReadCache{memberCount: 190})
		check()
	}
}

func TestGuildLargeManagementDedupAndStructuralBypass(t *testing.T) {
	s, peers, repos := guildRosterSizedFixture(t, 501, 2)
	s.options.guildPresenceCoalesceWindow = 2 * time.Second
	reg, err := dnfguild.Load(context.Background(), repos.Settings)
	if err != nil {
		t.Fatal(err)
	}
	g := reg.Guilds[1]
	large := &guildPresenceReadCache{memberCount: 501}
	small := &guildPresenceReadCache{memberCount: 500}
	if s.guildPresenceWindow(large) != 5*time.Second || s.guildPresenceWindow(small) != 2*time.Second || s.guildMembershipWindow(large) != 0 {
		t.Fatal("unexpected presence or membership delay")
	}
	p := peers[0]
	conn := p.conn.(*bufferConn)
	pure := func(viewer *gameSession, n int) {
		t.Helper()
		if err := s.sendCurrentGuildManagementModelOnlyWithOnline(viewer, g, n, s.gameplayNow(), true); err != nil {
			t.Fatal(err)
		}
	}
	pure(p, 2)
	pure(p, 2)
	pure(peers[1], 2)
	if countGuildOpcodePackets(t, conn.write.Bytes(), 70) != 1 || countGuildOpcodePackets(t, peers[1].conn.(*bufferConn).write.Bytes(), 70) != 1 {
		t.Fatal("dedup crossed sessions or missed repeat")
	}
	pure(p, 1)
	g.Notice = "changed"
	if err := s.sendCurrentGuildManagementState(p, g); err != nil {
		t.Fatal(err)
	}
	pure(p, 2)
	if countGuildOpcodePackets(t, conn.write.Bytes(), 70) != 3 || !bytes.Contains(guildReply(t, p, 70), rosterNameBytes("changed")) {
		t.Fatal("lost count change or structural update")
	}
	g.Notice = "same-count"
	if err := s.sendCurrentGuildManagementState(p, g); err != nil {
		t.Fatal(err)
	}
	if countGuildOpcodePackets(t, conn.write.Bytes(), 70) != 4 || !bytes.Contains(guildReply(t, p, 70), rosterNameBytes("same-count")) {
		t.Fatal("same-count notice suppressed")
	}
	resetCurrentGuildPresenceRefresh(p, false)
	pure(p, 2)
	delete(g.Members, "501")
	pure(p, 2)
	pure(p, 2)
	if countGuildOpcodePackets(t, conn.write.Bytes(), 70) != 7 {
		t.Fatal("session reset or small guild dedup regression")
	}
}

func TestGuildCachedProfilesAndGradesAcrossPresenceWrites(t *testing.T) {
	s, peers, repos := guildRosterSizedFixture(t, 3226, 1)
	p := peers[0]
	counter := &schemeACountingGuildUOW{GuildUnitOfWork: repos.Guild, reader: repos.Guild.(dnfrepo.GuildReadUnitOfWork)}
	repos.Guild = counter
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }
	now := s.gameplayNow()
	cacheNow := now
	s.clientGuildRosterCache.nowFn = func() time.Time { return cacheNow }
	open := func() []byte {
		t.Helper()
		p.conn.(*bufferConn).write.Reset()
		guildDispatch(t, s, p, 140, nil)
		return guildReply(t, p, 140)
	}
	grades := func() []currentGuildPacketChunk {
		t.Helper()
		chunks, err := s.currentGuildGradeChunks(p, 1452)
		if err != nil {
			t.Fatal(err)
		}
		return chunks
	}
	// Grade ties sort by character ID as text. "10" is on the first page.
	_, before := guildPresenceWireRow(t, open(), 10)
	initial := grades()
	if before != 86400 || len(initial) != 7 || counter.multiRowLoads.Load() != 1 {
		t.Fatalf("cold seconds=%d grade packets=%d loads=%d", before, len(initial), counter.multiRowLoads.Load())
	}
	for i := 1; i <= 2; i++ {
		cacheNow = now.Add(time.Duration(i) * time.Second)
		s.persistCurrentGuildPresence(currentGuildPresenceObservation{
			owner: dnfrepo.GuildOwner{CharacterID: "10", AccountID: "a10"},
			at:    now.Add(-time.Duration(10-i) * time.Second),
		})
		ch, secs := guildPresenceWireRow(t, open(), 10)
		if ch != 255 || secs != uint32(10-i) || counter.multiRowLoads.Load() != 1 {
			t.Fatalf("after observation %d channel=%d seconds=%d full reads=%d", i, ch, secs, counter.multiRowLoads.Load())
		}
		if same := grades(); &same[0] != &initial[0] {
			t.Fatal("presence evicted grade packets")
		}
	}
	cacheNow = now.Add(3100 * time.Millisecond)
	open()
	expired := grades()
	if counter.multiRowLoads.Load() != 2 || &expired[0] == &initial[0] {
		t.Fatal("presence extended original TTL")
	}
	ctx := context.Background()
	reg, err := dnfguild.Load(ctx, repos.Settings)
	if err != nil {
		t.Fatal(err)
	}
	g := reg.Guilds[1]
	save := func() {
		t.Helper()
		if err := dnfguild.Save(ctx, repos.Settings, reg, now); err != nil {
			t.Fatal(err)
		}
	}
	m := g.Members["2"]
	m.Grade = 2
	g.Members["2"] = m
	save()
	open()
	updated := grades()
	if counter.multiRowLoads.Load() != 3 || &updated[0] == &expired[0] || bytes.Equal(updated[0].body, expired[0].body) {
		t.Fatal("grade mutation not reflected")
	}
	delete(g.Members, "2")
	save()
	open()
	if _, n, _ := decodeGradeChunkRows(t, append([]byte{1}, grades()[0].body...), true); n != 3225 || counter.multiRowLoads.Load() != 4 {
		t.Fatalf("removed member still cached: total=%d", n)
	}
	g.Members["2"] = m
	save()
	open()
	if _, n, _ := decodeGradeChunkRows(t, append([]byte{1}, grades()[0].body...), true); n != 3226 || counter.multiRowLoads.Load() != 5 {
		t.Fatalf("rejoined member missing: total=%d", n)
	}
	p.accountID = "different"
	if bad, err := s.currentGuildGradeChunks(p, 1452); err == nil || len(bad) != 0 {
		t.Fatal("warm grade cache bypassed owner check")
	}
}

func TestGuildGradesConcurrentOpensSharePackets(t *testing.T) {
	s, peers, _ := guildRosterLargeFixture(t, 8)
	var wg sync.WaitGroup
	results := make([][]currentGuildPacketChunk, len(peers))
	for i, peer := range peers {
		wg.Go(func() {
			var err error
			results[i], err = s.currentGuildGradeChunks(peer, 1452)
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for _, chunks := range results {
		if len(chunks) != 1 || &chunks[0] != &results[0][0] {
			t.Fatal("concurrent grade cache miss")
		}
	}
	s.noteGuildStateMutated(1)
	again, err := s.currentGuildGradeChunks(peers[0], 1452)
	if err != nil || &again[0] == &results[0][0] {
		t.Fatal("explicit invalidation left cached grades")
	}
}
