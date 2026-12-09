package dnfbridge

import (
	"encoding/binary"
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
