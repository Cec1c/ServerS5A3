package dnfbridge

import (
	"context"
	"encoding/binary"
	"os"
	"testing"

	"longheng.io/server/internal/modules/dnf/dungeoncmd"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfquest "longheng.io/server/internal/modules/dnf/quest"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
	"longheng.io/server/internal/modules/dnf/worldmap"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func buildSentinelZeroContributionDeathBody(target uint32) []byte {
	body := make([]byte, dungeoncmd.Official249DieMonsterBaseSize)
	binary.LittleEndian.PutUint32(body[0:4], target)
	binary.LittleEndian.PutUint16(body[4:6], ^uint16(0))
	body[30] = 0
	return body
}

// TestCrossRoomFriendlyNPCSpecialChildAndLocalSpawnDeaths verifies that a
// friendly NPC announced in an earlier room (such as Paris 6516 in MagmaCave
// room 1 -> rooms 2..7) properly retires [special passive object] child
// monsters and client-local spawns without leaving white/unkillable monsters.
func TestCrossRoomFriendlyNPCSpecialChildAndLocalSpawnDeaths(t *testing.T) {
	source := bridgeDungeonPVF(false)
	source["map/dungeon/test/start.map"] += "[ai character]\n4002 30 20 0 `[character]` `[normal]` 0 0\n"
	source[defaultDungeonAICharacterList] = "4002 `Test/GenericFriend.aic`\n"
	source["AICharacter/Test/GenericFriend.aic"] = "[minimum info]\n`Generic Friend NPC` 1 2 3 4 35\n"
	catalog, err := newPVFDungeonAICharacterCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	rt := prepareSyntheticDungeonRuntimeForEntryTest(t, source, catalog)
	if _, err := rt.Room.AnnounceAllActors(rt.Session); err != nil {
		t.Fatal(err)
	}
	startRoom := rt.Room
	startScene, ok := rt.Session.Scene()
	if !ok {
		t.Fatal("missing start scene")
	}
	npcKey := startRoom.Snapshot().ExtendedActors[0].ObjectKey

	// Simulate moving to a later room (like MagmaCave 3246_91454) that has no
	// [ai character] of its own, only ordinary monsters + [special passive object]
	// child monsters (e.g. Coffin ghouls 403/404) + local summoned monsters.
	laterSource := bridgeDungeonPVF(false)
	laterSource["map/dungeon/test/start.map"] += "[special passive object]\n777 30 20 0 1 `[monster]` 3001 45 1 4 -1\n"
	laterSource["map/dungeon/test/start.map"] += "[special passive object]\n777 40 20 0 1 `[monster]` 3001 45 1 4 -1\n"
	laterSource["map/dungeon/test/start.map"] += "[special passive object]\n777 50 20 0 1 `[monster]` 3001 46 1 2 -1\n"
	laterRT := prepareSyntheticDungeonRuntimeForEntryTest(t, laterSource, catalog)
	if _, err := laterRT.Room.AnnounceAllActors(laterRT.Session); err != nil {
		t.Fatal(err)
	}
	// Put startRoom (with the friendly NPC) at an earlier visited coordinate
	// while keeping laterRT.Room aligned with laterRT.Session's active scene.
	startRoom.coordinate = worldmap.RoomCoordinate{X: 9, Y: 9}
	startRoom.mapID = 91451
	startScene.Coordinate = startRoom.coordinate
	startScene.Map.Map.ID = startRoom.mapID
	startRoomKey := runtimeDungeonRoomKey{X: startScene.Coordinate.X, Y: startScene.Coordinate.Y, MapID: startScene.Map.Map.ID}
	laterRT.Rooms = map[runtimeDungeonRoomKey]*runtimeDungeonRoomVisit{
		startRoomKey: {Room: startRoom, Scene: startScene},
	}

	// Keep strict mode (default) to prove cross-room NPC logic works even without room_proven.
	s := &Service{options: options{currentClientVersion: "official-24.9", gameUpperBodyCodec: gameUpperBodyCodecPlain}}
	conn := &bufferConn{}
	session := &gameSession{conn: conn, selectedCharacterID: 99, dungeon: dungeonSessionState{runtime: laterRT}}

	laterSnap := laterRT.Room.Snapshot()
	ordinaryTarget := laterSnap.Monsters[0].ObjectKey
	var children []uint32
	for _, a := range laterSnap.ExtendedActors {
		if a.Kind == runtimeDungeonActorSpecialMonster {
			children = append(children, a.ObjectKey)
		}
	}
	if len(children) != 3 {
		t.Fatalf("expected 3 special children, got %d", len(children))
	}

	// 1. Cross-room Paris (6516) kills ordinary monster via local attack key + 0x111 contribution.
	startRoom.extendedActors[0].AICharacter.Code = 6516
	conn.write.Reset()
	if err := s.handleDungeonMonsterDeath(session, coopNPCContributionBody(t, ordinaryTarget, 61001, npcKey, 0x111)); err != nil {
		t.Fatal(err)
	}
	if _, dead := laterRT.Room.DefeatedDeathTarget(ordinaryTarget); !dead {
		t.Fatal("cross-room Paris local attack did not defeat ordinary hostile")
	}
	if !seekerQST012HasOp38(splitAllGameServerUpperPackets(t, conn.write.Bytes()), ordinaryTarget) {
		t.Fatal("missing op38 for ordinary hostile killed by cross-room NPC")
	}
	// Restore generic code 4002 to prove ALL friendly [character] NPCs retire
	// cross-room special children and client-local spawns regardless of code.
	startRoom.extendedActors[0].AICharacter.Code = 4002

	// 2. Cross-room NPC kills special child #1 with owner=0xFFFF + 0x111 contribution.
	conn.write.Reset()
	if err := s.handleDungeonMonsterDeath(session, coopNPCContributionBody(t, children[0], uint32(^uint16(0)), npcKey, 0x111)); err != nil {
		t.Fatal(err)
	}
	if !seekerQST012HasOp38(splitAllGameServerUpperPackets(t, conn.write.Bytes()), children[0]) {
		t.Fatal("missing op38 for special child #1 (owner=0xFFFF + cross-room NPC contribution)")
	}

	// 3. Cross-room NPC kills special child #2 with local attack owner + 0x111 contribution.
	conn.write.Reset()
	if err := s.handleDungeonMonsterDeath(session, coopNPCContributionBody(t, children[1], 61002, npcKey, 0x111)); err != nil {
		t.Fatal(err)
	}
	if !seekerQST012HasOp38(splitAllGameServerUpperPackets(t, conn.write.Bytes()), children[1]) {
		t.Fatal("missing op38 for special child #2 (local attack owner + cross-room NPC contribution)")
	}

	// 4. Cross-room NPC poison/bleeding DOT kills special child #3 with owner=0xFFFF + 0 entries.
	conn.write.Reset()
	if err := s.handleDungeonMonsterDeath(session, buildSentinelZeroContributionDeathBody(children[2])); err != nil {
		t.Fatal(err)
	}
	if !seekerQST012HasOp38(splitAllGameServerUpperPackets(t, conn.write.Bytes()), children[2]) {
		t.Fatal("missing op38 for special child #3 (owner=0xFFFF + zero-entry DOT kill)")
	}

	// 5. Cross-room NPC kills client-local summoned monster in later room.
	conn.write.Reset()
	const localSummon = uint32(61099)
	if err := s.handleDungeonMonsterDeath(session, coopNPCContributionBody(t, localSummon, uint32(^uint16(0)), npcKey, 0x111)); err != nil {
		t.Fatal(err)
	}
	if !seekerQST012HasOp38(splitAllGameServerUpperPackets(t, conn.write.Bytes()), localSummon) {
		t.Fatal("missing op38 for client-local summoned monster killed by cross-room NPC")
	}
}

// TestRoomProvenPreservesHostileExtendedActorAndSpecialMonsterOnSentinel ensures
// that under DNFBRIDGE_DUNGEON_DEATH_ROOM_PROOF=room_proven, owner=0xFFFF kills
// of announced hostile AI characters or [special passive object] child monsters
// are never clobbered back into RetireNonHostileAIActor.
func TestRoomProvenPreservesHostileExtendedActorAndSpecialMonsterOnSentinel(t *testing.T) {
	source := bridgeDungeonPVF(false)
	source["map/dungeon/test/start.map"] += "[ai character]\n4009 40 20 0 `[monster]` `[normal]` 0 0\n"
	source["map/dungeon/test/start.map"] += "[special passive object]\n777 50 20 0 1 `[monster]` 3001 45 1 4 -1\n"
	source[defaultDungeonAICharacterList] = "4009 `Test/HostileAPC.aic`\n"
	source["AICharacter/Test/HostileAPC.aic"] = "[minimum info]\n`Hostile APC` 1 2 3 4 35\n"
	catalog, err := newPVFDungeonAICharacterCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	rt := prepareSyntheticDungeonRuntimeForEntryTest(t, source, catalog)
	if _, err := rt.Room.AnnounceAllActors(rt.Session); err != nil {
		t.Fatal(err)
	}
	repos := dnfrepomemory.NewMemoryGroup()
	_ = repos.Character.Save(context.Background(), dnfrepo.CharacterRecord{CharacterID: "99", AccountID: "acc", Name: "Tester", Job: "0", Level: 40})
	_ = repos.Inventory.Save(context.Background(), dnfrepo.InventoryRecord{CharacterID: "99", Slots: map[string]dnfrepo.ItemStack{}})
	_ = repos.Quest.Save(context.Background(), dnfrepo.QuestRecord{CharacterID: "99", States: map[int64]dnfrepo.QuestState{}})
	s := &Service{
		options: options{
			accountID:             "acc",
			currentClientVersion:  "official-24.9",
			dungeonDeathRoomProof: dungeonDeathRoomProofRoomProven,
			gameUpperBodyCodec:    gameUpperBodyCodecPlain,
		},
		repositoryProvider: func() (dnfrepo.Group, bool) { return repos, true },
	}
	conn := &bufferConn{}
	session := &gameSession{conn: conn, selectedCharacterID: 99, dungeon: dungeonSessionState{runtime: rt}}

	var hostileAIKey, specialChildKey uint32
	for _, a := range rt.Room.Snapshot().ExtendedActors {
		if a.Kind == runtimeDungeonActorAICharacter && a.HostileReference != nil {
			hostileAIKey = a.ObjectKey
		}
		if a.Kind == runtimeDungeonActorSpecialMonster && a.HostileReference == nil {
			specialChildKey = a.ObjectKey
		}
	}
	if hostileAIKey == 0 || specialChildKey == 0 {
		t.Fatalf("missing expected actors: hostileAI=%d specialChild=%d", hostileAIKey, specialChildKey)
	}

	// Hostile AI character killed with owner=0xFFFF + 1 unknown local contribution.
	conn.write.Reset()
	if err := s.handleDungeonMonsterDeath(session, coopNPCContributionBody(t, hostileAIKey, uint32(^uint16(0)), 61234, 0x211)); err != nil {
		t.Fatal(err)
	}
	if _, dead := rt.Room.DefeatedDeathTarget(hostileAIKey); !dead {
		t.Fatal("room_proven failed to defeat announced hostile AI character on sentinel death")
	}
	if !seekerQST012HasOp38(splitAllGameServerUpperPackets(t, conn.write.Bytes()), hostileAIKey) {
		t.Fatal("missing op38 for hostile AI character")
	}

	// Special child monster killed with owner=0xFFFF + 1 unknown local contribution.
	conn.write.Reset()
	if err := s.handleDungeonMonsterDeath(session, coopNPCContributionBody(t, specialChildKey, uint32(^uint16(0)), 61235, 0x211)); err != nil {
		t.Fatal(err)
	}
	if !seekerQST012HasOp38(splitAllGameServerUpperPackets(t, conn.write.Bytes()), specialChildKey) {
		t.Fatal("missing op38 for special child monster under room_proven")
	}
}

// TestRealPVFMagmaCaveQuest3246ParisKillsCoffinAndRoomMonsters verifies the exact
// user-reported scenario: Sewer Princess Paris (AIC 6516) in MagmaCave (dungeon 34,
// quest 3246, maps 91451..91457) killing monsters across rooms including Coffin
// special children (403/404 in 91454, 408 in 91456).
func TestRealPVFMagmaCaveQuest3246ParisKillsCoffinAndRoomMonsters(t *testing.T) {
	pvfPath := os.Getenv("DNF_WORLDMAP_REAL_PVF_SMOKE")
	if pvfPath == "" {
		pvfPath = os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	}
	if pvfPath == "" {
		t.Skip("matching real PVF required")
	}
	ctx := context.Background()
	archive, err := platformpvf.Open(pvfPath)
	if err != nil {
		t.Fatal(err)
	}
	table, err := worldmap.LoadSource(ctx, archive, worldmap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	resolver, err := worldmap.NewResolver(table)
	if err != nil {
		t.Fatal(err)
	}
	monsters, err := newPVFDungeonMonsterCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	aiCharacters, err := newPVFDungeonAICharacterCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	questIndex, err := dnfpvf.Build(ctx, archive, dnfpvf.BuildOptions{Lists: []string{dnfquest.DefaultList}})
	if err != nil {
		t.Fatal(err)
	}
	questCatalog, err := dnfquest.Load(ctx, questIndex)
	if err != nil {
		t.Fatal(err)
	}
	repositories := dnfrepomemory.NewMemoryGroup()
	if err := repositories.Character.Save(ctx, dnfrepo.CharacterRecord{
		CharacterID: "99",
		AccountID:   "account-1",
		Name:        "MagmaParis",
		Job:         "0",
		Level:       40,
		Stats:       map[string]int64{"fatigue": 156, "exp": 0},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repositories.Inventory.Save(ctx, dnfrepo.InventoryRecord{
		CharacterID: "99",
		Slots:       map[string]dnfrepo.ItemStack{},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repositories.Quest.Save(ctx, dnfrepo.QuestRecord{
		CharacterID: "99",
		States:      map[int64]dnfrepo.QuestState{3246: {Status: "active", ProgressValue: 0}},
	}); err != nil {
		t.Fatal(err)
	}
	service := &Service{
		options:                 options{accountID: "account-1", currentClientVersion: "official-24.9", gameUpperBodyCodec: gameUpperBodyCodecPlain},
		worldMapTable:           table,
		worldMapResolver:        resolver,
		dungeonMonsterTable:     monsters,
		dungeonAICharacterTable: aiCharacters,
		questCatalog:            questCatalog,
		dungeonChoice:           func(int) (int, error) { return 0, nil },
		dungeonSeed:             func() (uint32, error) { return 1, nil },
		repositoryProvider:      func() (dnfrepo.Group, bool) { return repositories, true },
	}
	conn := &bufferConn{}
	session := &gameSession{conn: conn, connID: "real-pvf-magmacave-paris", selectedCharacterID: 99}
	runtime, _, err := service.prepareDungeonRuntime(ctx, session, dungeoncmd.SelectDungeonRequest{DungeonID: 34, Difficulty: 0})
	if err != nil {
		t.Fatalf("prepare dungeon 34 quest 3246: %v", err)
	}
	session.dungeon.runtime = runtime
	if _, err := runtime.Room.AnnounceAllActors(runtime.Session); err != nil {
		t.Fatal(err)
	}
	var parisKey, lowellKey uint32
	for _, a := range runtime.Room.Snapshot().ExtendedActors {
		if a.Kind == runtimeDungeonActorAICharacter && a.AICharacter != nil && a.AICharacter.Code == 6516 {
			parisKey = a.ObjectKey
		}
	}
	for _, m := range runtime.Room.Snapshot().Monsters {
		if m.Spawn.MonsterID == 107000152 {
			lowellKey = m.ObjectKey
		}
	}
	if parisKey == 0 || lowellKey == 0 {
		t.Fatalf("missing MagmaCave room 1 allies: paris=%d lowell=%d", parisKey, lowellKey)
	}

	// Walk the MagmaCave quest 3246 path: (0,0)91451 -> (1,0)91452 -> (1,1)91453 -> (1,2)91454 -> (1,3)91455 -> (0,3)91456 -> (0,4)91457.
	path := []worldmap.RoomCoordinate{
		{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 1, Y: 1}, {X: 1, Y: 2}, {X: 1, Y: 3}, {X: 0, Y: 3},
	}
	specialKills := 0
	for stepIdx, coord := range path {
		if stepIdx > 0 {
			move := make([]byte, dungeoncmd.MoveMapRequestSize)
			move[0] = byte(coord.X)
			move[1] = byte(coord.Y)
			conn.write.Reset()
			if err := service.handleDungeonMoveMap(session, move); err != nil {
				t.Fatalf("handleDungeonMoveMap to %s: %v", coord, err)
			}
			nextScene, ok := runtime.Session.Scene()
			if !ok || nextScene.Coordinate != coord {
				t.Fatalf("room transition blocked at %s: got %+v", coord, nextScene.Coordinate)
			}
		}
		snap := runtime.Room.Snapshot()
		for _, m := range snap.Monsters {
			if m.ObjectKey == lowellKey {
				continue
			}
			conn.write.Reset()
			body := coopNPCContributionBody(t, m.ObjectKey, uint32(^uint16(0)), parisKey, 0x111)
			if err := service.handleDungeonMonsterDeath(session, body); err != nil {
				t.Fatalf("room %s monster %d death error: %v", coord, m.ObjectKey, err)
			}
			if !seekerQST012HasOp38(splitAllGameServerUpperPackets(t, conn.write.Bytes()), m.ObjectKey) {
				t.Fatalf("room %s map %d ordinary monster %d got no op38 when killed by Paris", coord, snap.MapID, m.ObjectKey)
			}
		}
		for _, a := range snap.ExtendedActors {
			if a.Kind != runtimeDungeonActorSpecialMonster || a.HostileReference != nil {
				continue
			}
			conn.write.Reset()
			body := coopNPCContributionBody(t, a.ObjectKey, uint32(^uint16(0)), parisKey, 0x111)
			if err := service.handleDungeonMonsterDeath(session, body); err != nil {
				t.Fatalf("room %s special monster %d death error: %v", coord, a.ObjectKey, err)
			}
			if !seekerQST012HasOp38(splitAllGameServerUpperPackets(t, conn.write.Bytes()), a.ObjectKey) {
				t.Fatalf("room %s map %d special monster %d (code %d) got no op38 when killed by Paris", coord, snap.MapID, a.ObjectKey, a.Packet.Code)
			}
			specialKills++
		}
	}
	if specialKills < 3 {
		t.Fatalf("expected >= 3 coffin special monsters retired across 91454/91456, got %d", specialKills)
	}
}
