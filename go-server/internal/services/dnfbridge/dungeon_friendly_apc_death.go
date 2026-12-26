package dnfbridge

import (
	"bytes"
	"encoding/binary"
	"strings"

	"longheng.io/server/internal/modules/dnf/dungeoncmd"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

// The official native writer (0x02758b4b) writes the killer key independently
// of its contribution list. A friendly APC kill can therefore have owner=ffff
// and one or more 14-byte contributions. Prove both the contributor and target
// against this run; a nonempty list or sentinel alone grants no authority.
// Story allies can be AI characters (native kind 0x111) or ordinary monsters
// explicitly assigned to the player side by PVF [monster team] (kind 0x211).
//
// Tutorial dungeons use the same owner/contribution shape for their story APC.
// The PVF [tutorial dungeon] metadata is the tutorial ownership proof; its
// absence on a tutorial namespace stays fail-closed. The tutorial allowance is
// limited to a contributor announced in the current room, because the reported
// 7118 start room has [apc follow type] none. Ordinary dungeons keep their
// existing follower/cross-room contributor path unchanged.
func (s *Service) currentDungeonFriendlyAPCDeath(runtime *runtimeDungeonState, scene worldmap.DungeonRoomScene, request dungeoncmd.DieMonsterRequest) bool {
	if s.options.currentClientVersion != "official-24.9" ||
		request.OwnerObjectKey != ^uint16(0) || request.Layout != dungeoncmd.DieMonsterRequestLayoutVariableCombat ||
		request.CombatEntryCount == 0 || len(request.CombatEntries) != int(request.CombatEntryCount)*dungeoncmd.Official249DieMonsterEntrySize ||
		runtime == nil || runtime.Room == nil || runtime.Session == nil ||
		(currentDungeonPathUsesTutorialNamespace(runtime.Dungeon.Path) && !isPVFTutorialDungeon(runtime)) {
		return false
	}
	if !currentDungeonFriendlyDeathTarget(runtime, scene, request.RuntimeObjectKey) {
		return false
	}
	tutorial := isPVFTutorialDungeon(runtime)
	targetRef := scene.RuntimeObjects[request.RuntimeObjectKey]
	if targetRef.Kind == worldmap.HostileMonster {
		target, _ := runtime.Room.MonsterByReference(
			targetRef,
			runtimeDungeonMonsterAnnounced,
			runtimeDungeonMonsterDefeated,
		)
		if target.State == runtimeDungeonMonsterAnnounced {
			if _, ok := currentDungeonAnnouncedOrdinaryMonsterTarget(runtime, scene, request.RuntimeObjectKey); !ok {
				return false
			}
		}
	}
	for offset := 0; offset < len(request.CombatEntries); offset += dungeoncmd.Official249DieMonsterEntrySize {
		entry := request.CombatEntries[offset:]
		// Native kind selects the server-owned actor table; it is not proof of
		// allegiance. Do not use the opaque contribution value to settle damage.
		if binary.LittleEndian.Uint64(entry[4:]) == 0 {
			continue
		}
		kind := binary.LittleEndian.Uint16(entry)
		key := uint32(binary.LittleEndian.Uint16(entry[2:]))
		if currentDungeonRoomContainsFriendlyContributor(runtime.Room, scene, kind, key, false) {
			return true
		}
		// A native NPC retirement may precede the deaths caused by its last
		// projectile/lasting effect. Retired state alone is not ownership proof:
		// require this room's exact server-recorded non-hostile retirement ACK.
		// Keep tutorial and previous-room admission on their existing policy.
		if !tutorial && kind == 0x111 && currentDungeonRoomConfirmedRetiredFriendlyAPC(runtime.Room, scene, key) {
			s.logInfo("dnfbridge cooperative NPC lingering contribution proven",
				"dungeon_id", runtime.Dungeon.ID, "map_id", scene.Map.Map.ID,
				"npc_object_key", key, "target_object_key", request.RuntimeObjectKey,
				"proof", "same_room_retirement_receipt")
			return true
		}
		if !tutorial && kind == 0x211 && currentDungeonRoomConfirmedDefeatedFriendlyMonster(runtime.Room, scene, key, false) {
			return true
		}
		// Followers retain the original key and faction after leaving their
		// spawning room. Use that visit's PVF scene, not the destination's rows.
		// For tutorial dungeons, only admit an earlier-room APC when that room
		// explicitly declared `[apc follow type] follow` in PVF.
		for _, visit := range runtime.Rooms {
			if visit == nil || visit.Room == nil || visit.Room == runtime.Room {
				continue
			}
			if tutorial {
				if kind == 0x111 && currentDungeonSceneDeclaresAPCFollow(visit.Scene) &&
					currentDungeonRoomContainsFriendlyContributor(visit.Room, visit.Scene, kind, key, false) {
					return true
				}
				continue
			}
			if currentDungeonRoomContainsFriendlyContributor(visit.Room, visit.Scene, kind, key, false) ||
				(kind == 0x111 && currentDungeonRoomConfirmedRetiredFriendlyAPC(visit.Room, visit.Scene, key)) ||
				(kind == 0x211 && currentDungeonRoomConfirmedDefeatedFriendlyMonster(visit.Room, visit.Scene, key, true)) {
				return true
			}
		}
	}
	return false
}

func currentDungeonRoomConfirmedRetiredFriendlyAPC(room *runtimeDungeonRoom, scene worldmap.DungeonRoomScene, key uint32) bool {
	if room == nil || key == 0 {
		return false
	}
	room.mu.RLock()
	defer room.mu.RUnlock()
	if room.coordinate != scene.Coordinate || room.mapID != scene.Map.Map.ID {
		return false
	}
	index, found := room.extendedByObjectKey[key]
	if !found || index < 0 || index >= len(room.extendedActors) {
		return false
	}
	actor := room.extendedActors[index]
	if actor.ObjectKey != key || actor.Kind != runtimeDungeonActorAICharacter ||
		actor.HostileReference != nil || actor.Packet.Blocking != 0 || actor.State != runtimeDungeonMonsterDefeated {
		return false
	}
	expected, err := buildCurrentDungeonDeathNotificationBody(key, currentDungeonDeathResponseAICharacter)
	return err == nil && bytes.Equal(room.deathBodies[key], expected)
}

func currentDungeonRoomConfirmedDefeatedFriendlyMonster(room *runtimeDungeonRoom, scene worldmap.DungeonRoomScene, key uint32, requireMonsterFollow bool) bool {
	if room == nil || key == 0 {
		return false
	}
	room.mu.RLock()
	defer room.mu.RUnlock()
	if room.coordinate != scene.Coordinate || room.mapID != scene.Map.Map.ID {
		return false
	}
	index, found := room.byObjectKey[key]
	if !found || index < 0 || index >= len(room.monsters) {
		return false
	}
	monster := room.monsters[index]
	if monster.ObjectKey != key || monster.State != runtimeDungeonMonsterDefeated ||
		monster.Reference.Kind != worldmap.HostileMonster {
		return false
	}
	if len(room.deathBodies[key]) == 0 {
		return false
	}
	refIdx := monster.Reference.Index
	if refIdx < 0 || refIdx >= len(scene.Map.Map.MonsterTeam) || scene.Map.Map.MonsterTeam[refIdx] != 0 ||
		refIdx >= len(scene.Map.Map.Monsters) || scene.Map.Map.Monsters[refIdx].MonsterID != monster.Spawn.MonsterID {
		return false
	}
	if requireMonsterFollow &&
		(refIdx >= len(scene.Map.Map.MonsterFollowType) ||
			!strings.EqualFold(strings.TrimSpace(scene.Map.Map.MonsterFollowType[refIdx]), "follow")) {
		return false
	}
	reference, bound := scene.RuntimeObjects[key]
	return bound && reference == monster.Reference
}

func currentDungeonSceneDeclaresAPCFollow(scene worldmap.DungeonRoomScene) bool {
	if scene.Map.Map.APCFollow {
		return true
	}
	for _, sec := range scene.Map.Map.SourceSections {
		if !strings.EqualFold(strings.TrimSpace(sec.Name), "apc follow type") {
			continue
		}
		for _, tok := range sec.Tokens {
			if strings.EqualFold(strings.TrimSpace(strings.Trim(tok.Value, "`[]")), "follow") {
				return true
			}
		}
	}
	return false
}

// currentDungeonFriendlyOwnerDeath proves the real object key path written by
// the current client. The target remains a live or already-authoritative
// ordinary hostile in the current room. A current-room friend may be an
// announced non-hostile AI character or team=0 monster; a monster visiting
// from an earlier room must also carry the same-index PVF follow declaration.
func (s *Service) currentDungeonFriendlyOwnerDeath(
	runtime *runtimeDungeonState,
	scene worldmap.DungeonRoomScene,
	request dungeoncmd.DieMonsterRequest,
) bool {
	if s.options.currentClientVersion != "official-24.9" ||
		request.OwnerObjectKey == 0 || request.OwnerObjectKey == ^uint16(0) ||
		request.Layout != dungeoncmd.DieMonsterRequestLayoutVariableCombat ||
		runtime == nil || runtime.Room == nil || runtime.Session == nil ||
		isPVFTutorialDungeon(runtime) || currentDungeonPathUsesTutorialNamespace(runtime.Dungeon.Path) ||
		!currentDungeonFriendlyDeathTarget(runtime, scene, request.RuntimeObjectKey) {
		return false
	}
	owner := uint32(request.OwnerObjectKey)
	if currentDungeonRoomContainsFriendlyOwner(runtime.Room, scene, owner, false) {
		return true
	}
	// A client-local hit can carry its server-announced story APC (in this room
	// or following from an earlier room) as a contributor, or its parent can
	// retire before the hit arrives.
	if storyNPCDeathSourceInRuntime(runtime, scene, request, storyNPCOrdinaryHostile) {
		return true
	}
	for _, visit := range runtime.Rooms {
		if visit == nil || visit.Room == nil || visit.Room == runtime.Room {
			continue
		}
		if currentDungeonRoomContainsFriendlyOwner(visit.Room, visit.Scene, owner, true) {
			return true
		}
	}
	return false
}

func currentDungeonFriendlyDeathTarget(
	runtime *runtimeDungeonState,
	scene worldmap.DungeonRoomScene,
	targetKey uint32,
) bool {
	if runtime == nil || runtime.Room == nil || targetKey == 0 {
		return false
	}
	room := runtime.Room.Snapshot()
	if room.Coordinate != scene.Coordinate || room.MapID != scene.Map.Map.ID {
		return false
	}
	reference, bound := scene.RuntimeObjects[targetKey]
	if !bound || !runtimeSceneContainsHostile(scene.ExpectedHostiles, reference) {
		return false
	}
	if reference.Kind == worldmap.HostileAICharacter {
		for _, actor := range room.ExtendedActors {
			if actor.ObjectKey == targetKey &&
				actor.Kind == runtimeDungeonActorAICharacter &&
				actor.HostileReference != nil &&
				*actor.HostileReference == reference &&
				(actor.State == runtimeDungeonMonsterAnnounced || actor.State == runtimeDungeonMonsterDefeated) {
				return true
			}
		}
		return false
	}
	if reference.Kind != worldmap.HostileMonster ||
		reference.Index < 0 || reference.Index >= len(scene.Map.Map.Monsters) {
		return false
	}
	// A missing [monster team] row means hostile by default. Only an explicit
	// same-index team=0 declaration proves that this target is friendly.
	if reference.Index < len(scene.Map.Map.MonsterTeam) &&
		scene.Map.Map.MonsterTeam[reference.Index] == 0 {
		return false
	}
	target, found := runtime.Room.MonsterByReference(
		reference,
		runtimeDungeonMonsterAnnounced,
		runtimeDungeonMonsterDefeated,
	)
	return found && target.ObjectKey == targetKey
}

func currentDungeonRoomContainsFriendlyOwner(
	room *runtimeDungeonRoom,
	scene worldmap.DungeonRoomScene,
	objectKey uint32,
	requireMonsterFollow bool,
) bool {
	return currentDungeonRoomContainsFriendlyContributor(room, scene, 0x111, objectKey, false) ||
		currentDungeonRoomContainsFriendlyContributor(room, scene, 0x211, objectKey, requireMonsterFollow)
}

func currentDungeonRoomContainsFriendlyContributor(
	room *runtimeDungeonRoom,
	scene worldmap.DungeonRoomScene,
	kind uint16,
	key uint32,
	requireMonsterFollow bool,
) bool {
	switch kind {
	case 0x111:
		return room.ContainsAnnouncedNonHostileAICharacterObjectKey(key)
	case 0x211:
		monster, ok := room.AnnouncedMonster(key)
		if !ok || monster.Reference.Kind != worldmap.HostileMonster {
			return false
		}
		snapshot := room.Snapshot()
		index := monster.Reference.Index
		// A missing team row means hostile by default. Neither a nonblocking
		// flag nor a client-reported kind is enough to establish a friendly NPC.
		if snapshot.MapID != scene.Map.Map.ID || snapshot.Coordinate != scene.Coordinate ||
			index < 0 || index >= len(scene.Map.Map.MonsterTeam) || scene.Map.Map.MonsterTeam[index] != 0 ||
			index >= len(scene.Map.Map.Monsters) || scene.Map.Map.Monsters[index].MonsterID != monster.Spawn.MonsterID {
			return false
		}
		if requireMonsterFollow &&
			(index >= len(scene.Map.Map.MonsterFollowType) ||
				!strings.EqualFold(strings.TrimSpace(scene.Map.Map.MonsterFollowType[index]), "follow")) {
			return false
		}
		reference, bound := scene.RuntimeObjects[key]
		return bound && reference == monster.Reference
	default:
		return false
	}
}
