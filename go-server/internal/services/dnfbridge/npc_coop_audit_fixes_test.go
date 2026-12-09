package dnfbridge

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/dungeoncmd"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

func multiContributorDeathBody(target uint32, owner uint16, entries ...struct {
	kind uint16
	key  uint16
	val  uint64
}) []byte {
	body := make([]byte, dungeoncmd.Official249DieMonsterBaseSize+len(entries)*dungeoncmd.Official249DieMonsterEntrySize)
	binary.LittleEndian.PutUint32(body, target)
	binary.LittleEndian.PutUint16(body[4:], owner)
	body[30] = byte(len(entries))
	for i, e := range entries {
		row := body[31+i*dungeoncmd.Official249DieMonsterEntrySize:]
		binary.LittleEndian.PutUint16(row[0:2], e.kind)
		binary.LittleEndian.PutUint16(row[2:4], e.key)
		binary.LittleEndian.PutUint64(row[4:12], e.val)
	}
	return body
}

func TestAuditPuppetMultiContributorKillsOrdinaryAndSpecialMonster(t *testing.T) {
	// 1. Player (0x101) + Puppet (0x111) multi-contributor kill on ordinary hostile.
	s, p, rt := puppetLeaseFixture(t)
	armPuppetLease(p, time.Now().Add(time.Minute))
	conn := p.conn.(*bufferConn)
	target := rt.Room.Snapshot().Monsters[0].ObjectKey
	body := multiContributorDeathBody(target, ^uint16(0),
		struct {
			kind uint16
			key  uint16
			val  uint64
		}{0x101, uint16(p.selectedCharacterID), 500},
		struct {
			kind uint16
			key  uint16
			val  uint64
		}{currentDungeonPuppetContributionKindAICharacter, 2, 700},
	)
	if err := s.handleDungeonMonsterDeath(p, body); err != nil {
		t.Fatal(err)
	}
	ack := abyssOp38Bodies(t, conn.write.Bytes())
	if len(ack) != 1 || uint32(binary.LittleEndian.Uint16(ack[0])) != target {
		t.Fatalf("multi-contributor puppet kill op38=%x, want single op38 for %d", ack, target)
	}
	if _, defeated := rt.Room.DefeatedDeathTarget(target); !defeated {
		t.Fatal("multi-contributor puppet kill did not defeat target")
	}

	// 2. Puppet killing an announced SpecialMonster child (e.g. Hell Party wave / coffin zombie)
	// must retire via RetireSpecialMonsterActor with exactly one op38 in both strict and room_proven modes.
	for _, mode := range []dungeonDeathRoomProofMode{dungeonDeathRoomProofStrict, dungeonDeathRoomProofRoomProven} {
		t.Run(mode.String(), func(t *testing.T) {
			source := bridgeDungeonPVF(false)
			source["map/dungeon/test/start.map"] += "[special passive object]\n777 30 20 0 1 `[monster]` 3001 20 0 0 0\n"
			rt2 := prepareSyntheticDungeonRuntimeForEntryTest(t, source, nil)
			if _, err := rt2.Room.AnnounceAllActors(rt2.Session); err != nil {
				t.Fatal(err)
			}
			s2 := &Service{options: options{
				currentClientVersion:  "official-24.9",
				dungeonDeathRoomProof: mode,
				gameUpperBodyCodec:    gameUpperBodyCodecPlain,
			}}
			conn2 := &bufferConn{}
			p2 := &gameSession{conn: conn2, selectedCharacterID: 99, dungeon: dungeonSessionState{runtime: rt2}}
			armPuppetLease(p2, time.Now().Add(time.Minute))
			var specialKey uint32
			for _, a := range rt2.Room.Snapshot().ExtendedActors {
				if a.Kind == runtimeDungeonActorSpecialMonster {
					specialKey = a.ObjectKey
					break
				}
			}
			if specialKey == 0 {
				t.Fatal("missing special monster actor")
			}
			if err := s2.handleDungeonMonsterDeath(p2, puppetAllyDeathBody(specialKey, 2)); err != nil {
				t.Fatal(err)
			}
			acks := abyssOp38Bodies(t, conn2.write.Bytes())
			if len(acks) != 1 || uint32(binary.LittleEndian.Uint16(acks[0])) != specialKey {
				t.Fatalf("mode=%s puppet special-monster kill produced %d op38 packets, want 1", mode, len(acks))
			}
			// Verify server actually retired the special monster actor (not just notification echo).
			var state runtimeDungeonMonsterState
			for _, a := range rt2.Room.Snapshot().ExtendedActors {
				if a.ObjectKey == specialKey {
					state = a.State
					break
				}
			}
			if state != runtimeDungeonMonsterDefeated {
				t.Fatalf("mode=%s special monster state=%s, want defeated", mode, state)
			}
		})
	}

	// 3. Party dungeon: peer B reports kill from peer A's puppet lease on shared party instance.
	s3, p3, rt3 := puppetLeaseFixture(t)
	rt3.partyInstance = &dungeonPartyInstance{
		puppetLease: &currentDungeonPuppetLease{
			CharacterID: 77, ItemID: 2600264, APC: 25301, ExpiresAt: time.Now().Add(time.Minute),
		},
	}
	conn3 := p3.conn.(*bufferConn)
	target3 := rt3.Room.Snapshot().Monsters[0].ObjectKey
	if err := s3.handleDungeonMonsterDeath(p3, puppetAllyDeathBody(target3, 2)); err != nil {
		t.Fatal(err)
	}
	if _, defeated := rt3.Room.DefeatedDeathTarget(target3); !defeated || len(abyssOp38Bodies(t, conn3.write.Bytes())) != 1 {
		t.Fatal("party peer did not inherit active party puppet lease")
	}
}

func TestAuditRoomFactionDeathMultiContributor(t *testing.T) {
	s, p, rt := puppetLeaseFixture(t)
	monsters := rt.Room.Snapshot().Monsters
	conn := p.conn.(*bufferConn)
	body := multiContributorDeathBody(monsters[1].ObjectKey, ^uint16(0),
		struct {
			kind uint16
			key  uint16
			val  uint64
		}{0x101, uint16(p.selectedCharacterID), 120},
		struct {
			kind uint16
			key  uint16
			val  uint64
		}{currentDungeonPuppetContributionKindMonster, uint16(monsters[0].ObjectKey), 880},
	)
	if err := s.handleDungeonMonsterDeath(p, body); err != nil {
		t.Fatal(err)
	}
	ack := abyssOp38Bodies(t, conn.write.Bytes())
	if len(ack) != 1 || uint32(binary.LittleEndian.Uint16(ack[0])) != monsters[1].ObjectKey {
		t.Fatalf("multi-contributor faction kill op38=%x", ack)
	}
	if _, defeated := rt.Room.DefeatedDeathTarget(monsters[1].ObjectKey); !defeated {
		t.Fatal("multi-contributor faction kill did not defeat target")
	}
}

func TestAuditFriendlyMonsterConfirmedDefeatedLingeringKill(t *testing.T) {
	s, session, conn, target, ally := prepareFriendlyMonsterDeathTest(t)
	rt := session.dungeon.runtime
	// Simulate server-recorded defeat of the friendly team=0 monster before its lingering attack lands.
	rt.Room.mu.Lock()
	idx := rt.Room.byObjectKey[ally]
	rt.Room.monsters[idx].State = runtimeDungeonMonsterDefeated
	rt.Room.mu.Unlock()
	deathBody, err := buildCurrentDungeonDeathNotificationBody(ally, currentDungeonDeathResponseMonster)
	if err != nil {
		t.Fatal(err)
	}
	rt.Room.RecordDeathResponseBody(ally, deathBody)

	if err := s.handleDungeonMonsterDeath(session, friendlyMonsterDeathBody(t, target, ally)); err != nil {
		t.Fatal(err)
	}
	if _, defeated := rt.Room.DefeatedDeathTarget(target); !defeated {
		t.Fatal("confirmed-defeated friendly team=0 monster lingering kill was rejected")
	}
	if !seekerQST012HasOp38(splitAllGameServerUpperPackets(t, conn.write.Bytes()), target) {
		t.Fatal("missing op38 for lingering friendly monster kill")
	}
}

func TestAuditTutorialExplicitFollowFriendlyAPCKillsInNextRoom(t *testing.T) {
	s, session, conn, target, apc := prepareFriendlyAPCDeathTestWithTutorial(t)
	rt := session.dungeon.runtime
	scene, _ := rt.Session.Scene()
	actor := rt.Room.extendedActors[0]
	rt.Room.extendedActors = nil
	rt.Room.extendedByObjectKey = map[uint32]int{}
	old := dungeonDeathOwnerTestRoom(nil, []runtimeDungeonExtendedActor{actor})
	oldScene := scene
	oldScene.Map.Map.SourceSections = append(oldScene.Map.Map.SourceSections, worldmap.RawSection{
		Name:   "apc follow type",
		Tokens: []dnfpvf.Token{{Kind: dnfpvf.TokenString, Value: "follow"}},
	})
	rt.Rooms[runtimeDungeonRoomKey{X: 1, Y: 0, MapID: 101}] = &runtimeDungeonRoomVisit{Room: old, Scene: oldScene}

	if err := s.handleDungeonMonsterDeath(session, friendlyAPCDeathBody(t, target, apc, false)); err != nil {
		t.Fatal(err)
	}
	if _, defeated := rt.Room.DefeatedDeathTarget(target); !defeated {
		t.Fatal("tutorial explicit-follow APC kill in next room was rejected")
	}
	if !seekerQST012HasOp38(splitAllGameServerUpperPackets(t, conn.write.Bytes()), target) {
		t.Fatal("missing op38 for tutorial explicit-follow APC kill")
	}
}

func TestAuditClientLocalMonsterMultiContributorKill(t *testing.T) {
	s, p, conn, _, _ := prepareFriendlyAPCDeathTest(t)
	p.dungeon.runtime.Room.extendedActors[0].AICharacter.Code = 6516
	const localKey = uint32(61009)
	body := multiContributorDeathBody(localKey, ^uint16(0),
		struct {
			kind uint16
			key  uint16
			val  uint64
		}{0x101, uint16(p.selectedCharacterID), 200},
		struct {
			kind uint16
			key  uint16
			val  uint64
		}{currentDungeonPuppetContributionKindMonster, 61002, 500},
	)
	if err := s.handleDungeonMonsterDeath(p, body); err != nil {
		t.Fatal(err)
	}
	if !seekerQST012HasOp38(splitAllGameServerUpperPackets(t, conn.write.Bytes()), localKey) {
		t.Fatal("multi-contributor kill of client-local monster produced no op38")
	}
}

func TestAuditBossDieCheckAllowsPuppetAndFriendlyAllySentinel(t *testing.T) {
	for _, tc := range []struct {
		name           string
		armPuppet      bool
		addFriendlyAPC bool
		relatedActor   uint16
	}{
		{name: "puppet_local_key", armPuppet: true, relatedActor: 2},
		{name: "puppet_sentinel", armPuppet: true, relatedActor: ^uint16(0)},
		{name: "friendly_ally_sentinel", addFriendlyAPC: true, relatedActor: ^uint16(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, runtime := prepareTutorialScopeRuntime(t, tutorialScopeFixtureOptions{singleMonster: true})
			if _, err := runtime.Room.AnnounceAllActors(runtime.Session); err != nil {
				t.Fatal(err)
			}
			room := runtime.Room.Snapshot()
			targetKey := room.Monsters[0].ObjectKey
			if _, _, err := runtime.Room.CommitActorDeathReport(targetKey, runtime.Session); err != nil {
				t.Fatal(err)
			}
			if tc.addFriendlyAPC {
				// Attach a friendly AI declaration on an earlier visited room so
				// currentDungeonRuntimeDeclaresFriendlyAlly is true.
				runtime.Rooms[runtimeDungeonRoomKey{X: 9, Y: 9, MapID: 999}] = &runtimeDungeonRoomVisit{
					Room: dungeonDeathOwnerTestRoom(nil, nil),
					Scene: worldmap.DungeonRoomScene{
						AICharacters: []worldmap.AICharacter{{Code: 6516, Faction: "character"}},
					},
				}
			}
			conn := &bufferConn{}
			session := &gameSession{
				conn:                conn,
				connID:              "audit-boss-die-" + tc.name,
				selectedCharacterID: 99,
				dungeon:             dungeonSessionState{runtime: runtime},
			}
			if tc.armPuppet {
				armPuppetLease(session, time.Now().Add(time.Minute))
			}
			if err := service.handleDungeonBossDieCheck(session, bossDieCheckRequestBody(tc.relatedActor, uint16(targetKey))); err != nil {
				t.Fatal(err)
			}
			if !runtime.bossDieCheckAccepted || conn.write.Len() == 0 {
				t.Fatalf("%s: boss die check was blocked (accepted=%t writeLen=%d)", tc.name, runtime.bossDieCheckAccepted, conn.write.Len())
			}
		})
	}
}

type puppetLeaseWriteProbeConn struct {
	bufferConn
	lease         *currentDungeonPuppetLease
	inst          *dungeonPartyInstance
	leaseHeldOnIO atomic.Bool
	instHeldOnIO  atomic.Bool
}

func (c *puppetLeaseWriteProbeConn) Write(p []byte) (int, error) {
	if c.lease != nil {
		if !c.lease.mu.TryLock() {
			c.leaseHeldOnIO.Store(true)
		} else {
			c.lease.mu.Unlock()
		}
	}
	if c.inst != nil {
		if !c.inst.mu.TryLock() {
			c.instHeldOnIO.Store(true)
		} else {
			c.inst.mu.Unlock()
		}
	}
	return c.bufferConn.Write(p)
}

// TestAuditSharedPartyPuppetLeaseConcurrentAccess verifies that two party members
// sharing one dungeonPartyInstance and one *currentDungeonPuppetLease—while each
// event loop holds only its own session.dungeon.mu—can concurrently register keys,
// enforce per-room key/echo budgets, reset across rooms, and send wire notifications
// without data races, panics, or holding lease/instance locks during I/O.
func TestAuditSharedPartyPuppetLeaseConcurrentAccess(t *testing.T) {
	t.Run("same_room_key_budget_and_accepted_count", func(t *testing.T) {
		sA, pA, rtA := puppetLeaseFixture(t)
		_, pB, rtB := puppetLeaseFixture(t)
		pB.selectedCharacterID = 100

		sharedLease := &currentDungeonPuppetLease{
			CharacterID: pA.selectedCharacterID,
			ItemID:      2600264,
			APC:         25301,
			ExpiresAt:   time.Now().Add(time.Minute),
		}
		sharedInst := &dungeonPartyInstance{puppetLease: sharedLease}
		// Member A armed the lease locally and published it to the shared party instance;
		// Member B inherits it via sharedInst.puppetLease.
		pA.puppetLease = sharedLease
		rtA.partyInstance = sharedInst
		rtB.partyInstance = sharedInst

		start := make(chan struct{})
		var admittedTotal atomic.Int64
		var wg sync.WaitGroup
		runMember := func(s *Service, sess *gameSession, rt *runtimeDungeonState, keyBase uint32) {
			defer wg.Done()
			<-start
			now := time.Now()
			for i := uint32(0); i < 60; i++ {
				sess.dungeon.mu.Lock()
				lease, errReason := s.activeCurrentDungeonPuppetLease(sess, rt, now)
				if lease == nil {
					sess.dungeon.mu.Unlock()
					t.Errorf("activeCurrentDungeonPuppetLease returned nil (%s)", errReason)
					return
				}
				if _, ok := lease.admitAndAccept("1:1", keyBase+i); ok {
					admittedTotal.Add(1)
				}
				// Also contend on a shared repeat key already in the room.
				if _, ok := lease.admitAndAccept("1:1", 2); ok {
					admittedTotal.Add(1)
				}
				sess.dungeon.mu.Unlock()
			}
		}
		wg.Add(2)
		go runMember(sA, pA, rtA, 100)
		go runMember(sA, pB, rtB, 200)
		close(start)
		wg.Wait()

		room, keyCount, accepted, _ := sharedLease.snapshotStats()
		if room != "1:1" {
			t.Fatalf("room=%q want %q", room, "1:1")
		}
		if keyCount != currentDungeonPuppetLeaseKeysPerRoom {
			t.Fatalf("keyCount=%d want cap %d", keyCount, currentDungeonPuppetLeaseKeysPerRoom)
		}
		if int64(accepted) != admittedTotal.Load() {
			t.Fatalf("accepted=%d != admittedTotal=%d", accepted, admittedTotal.Load())
		}
	})

	t.Run("same_room_echo_budget_and_no_lock_during_io", func(t *testing.T) {
		sA, pA, rtA := puppetLeaseFixture(t)
		_, pB, rtB := puppetLeaseFixture(t)
		pB.selectedCharacterID = 100

		sharedLease := &currentDungeonPuppetLease{
			CharacterID: pA.selectedCharacterID,
			ItemID:      2600264,
			APC:         25301,
			ExpiresAt:   time.Now().Add(time.Minute),
		}
		sharedInst := &dungeonPartyInstance{puppetLease: sharedLease}
		pA.puppetLease = sharedLease
		rtA.partyInstance = sharedInst
		rtB.partyInstance = sharedInst

		probeA := &puppetLeaseWriteProbeConn{lease: sharedLease, inst: sharedInst}
		pA.conn = probeA
		// First verify deterministically (single goroutine) that neither lease.mu nor inst.mu
		// is held when wire I/O runs inside echoCurrentDungeonPuppetClientSpawnedDeath.
		pA.dungeon.mu.Lock()
		sA.echoCurrentDungeonPuppetClientSpawnedDeath(pA, rtA, 59999, "1:1")
		pA.dungeon.mu.Unlock()
		if probeA.leaseHeldOnIO.Load() {
			t.Fatal("lease.mu was held during wire I/O")
		}
		if probeA.instHeldOnIO.Load() {
			t.Fatal("inst.mu was held during wire I/O")
		}

		// Now switch to plain buffers and verify exact shared budget under dual-member concurrency.
		bufA := &bufferConn{}
		bufB := &bufferConn{}
		pA.conn = bufA
		pB.conn = bufB

		start := make(chan struct{})
		var wg sync.WaitGroup
		runEcho := func(sess *gameSession, rt *runtimeDungeonState, objBase uint32) {
			defer wg.Done()
			<-start
			for i := uint32(0); i < 80; i++ {
				sess.dungeon.mu.Lock()
				sA.echoCurrentDungeonPuppetClientSpawnedDeath(sess, rt, objBase+i, "1:1")
				sess.dungeon.mu.Unlock()
			}
		}
		wg.Add(2)
		go runEcho(pA, rtA, 60000)
		go runEcho(pB, rtB, 61000)
		close(start)
		wg.Wait()

		_, _, _, echoed := sharedLease.snapshotStats()
		if echoed != currentDungeonPuppetNotificationOnlyLimit {
			t.Fatalf("echoed=%d want limit %d", echoed, currentDungeonPuppetNotificationOnlyLimit)
		}
		// 1 packet sent on probeA + remaining packets across bufA and bufB must total exactly the per-room limit.
		totalSent := len(abyssOp38Bodies(t, probeA.write.Bytes())) +
			len(abyssOp38Bodies(t, bufA.write.Bytes())) +
			len(abyssOp38Bodies(t, bufB.write.Bytes()))
		if totalSent != currentDungeonPuppetNotificationOnlyLimit {
			t.Fatalf("total op38 notifications=%d want %d", totalSent, currentDungeonPuppetNotificationOnlyLimit)
		}
	})

	t.Run("cross_room_reset_under_concurrency", func(t *testing.T) {
		sA, pA, rtA := puppetLeaseFixture(t)
		_, pB, rtB := puppetLeaseFixture(t)
		pB.selectedCharacterID = 100

		sharedLease := &currentDungeonPuppetLease{
			CharacterID: pA.selectedCharacterID,
			ItemID:      2600264,
			APC:         25301,
			ExpiresAt:   time.Now().Add(time.Minute),
		}
		sharedInst := &dungeonPartyInstance{puppetLease: sharedLease}
		pA.puppetLease = sharedLease
		rtA.partyInstance = sharedInst
		rtB.partyInstance = sharedInst

		rooms := []string{"0:1", "1:1", "1:2", "2:2"}
		start := make(chan struct{})
		var wg sync.WaitGroup
		runSwitch := func(sess *gameSession, rt *runtimeDungeonState, keyBase uint32) {
			defer wg.Done()
			<-start
			now := time.Now()
			for i := 0; i < 120; i++ {
				rm := rooms[i%len(rooms)]
				sess.dungeon.mu.Lock()
				lease, _ := sA.activeCurrentDungeonPuppetLease(sess, rt, now)
				if lease != nil {
					currentDungeonPuppetLeaseAdmits(lease, rm, keyBase+uint32(i%16))
					_, _ = lease.admitAndAccept(rm, keyBase+uint32(i%8)+1)
					_, _ = lease.reserveNotificationEcho(rm)
				}
				sess.dungeon.mu.Unlock()
			}
		}
		wg.Add(2)
		go runSwitch(pA, rtA, 300)
		go runSwitch(pB, rtB, 400)
		close(start)
		wg.Wait()

		// After concurrent churn, moving into a brand new room must cleanly reset per-room keys & echo quota.
		if _, ok := sharedLease.admitAndAccept("9:9", 77); !ok {
			t.Fatal("fresh room admission failed after concurrent room resets")
		}
		if echoed, ok := sharedLease.reserveNotificationEcho("9:9"); !ok || echoed != 1 {
			t.Fatalf("fresh room echo reserve = (%d, %t), want (1, true)", echoed, ok)
		}
		room, keyCount, _, echoed := sharedLease.snapshotStats()
		if room != "9:9" || keyCount != 1 || echoed != 1 {
			t.Fatalf("unexpected post-reset state: room=%q keys=%d echoed=%d", room, keyCount, echoed)
		}
	})
}
