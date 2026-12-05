package dnfbridge

import (
	"sort"

	dnfdungeon "longheng.io/server/internal/modules/dnf/dungeon"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

// bastetOrdealRoomDistribution matches the official `[bastet ordeal map info]`
// counts from normal_01.dgn (4986) and hard_01.dgn (4987).
// Each regular cell in `[map specification]` lists 4 candidate map IDs in fixed order:
//
//	slot 0 = normal, slot 1 = trigger (brazier), slot 2 = map piece, slot 3 = ordeal/trap.
type bastetOrdealRoomDistribution struct {
	TriggerCount int
	MapCount     int
	TrapCount    int
}

func bastetOrdealDistributionForDungeon(dungeonID int64) (bastetOrdealRoomDistribution, bool) {
	switch dungeonID {
	case dnfdungeon.BastetOrdealNormalDungeonID: // 4986 王室陵墓 (6x3, 15 regular cells)
		return bastetOrdealRoomDistribution{
			TriggerCount: 3,
			MapCount:     3,
			TrapCount:    3,
		}, true
	case dnfdungeon.BastetOrdealHardDungeonID: // 4987 巴斯泰托的试炼 (6x6, 33 regular cells)
		return bastetOrdealRoomDistribution{
			TriggerCount: 3,
			MapCount:     5,
			TrapCount:    7,
		}, true
	default:
		return bastetOrdealRoomDistribution{}, false
	}
}

func isBastetOrdealMultiRoleCell(spec worldmap.MapSpecification, maze worldmap.Maze) bool {
	if len(spec.MapIDs) < 4 {
		return false
	}
	if maze.Start != nil && spec.Coordinate.X == maze.Start.X && spec.Coordinate.Y == maze.Start.Y {
		return false
	}
	if maze.Boss != nil && spec.Coordinate.X == maze.Boss.X && spec.Coordinate.Y == maze.Boss.Y {
		return false
	}
	// Fixed rooms (e.g. sphinx) repeat the same map ID across all 4 slots.
	first := spec.MapIDs[0]
	for _, id := range spec.MapIDs[1:4] {
		if id != first {
			return true
		}
	}
	return false
}

// buildBastetOrdealBalancedRoomMaps pre-assigns balanced room roles (trigger / map / trap / normal)
// across all regular cells in 4986/4987 mazes, shuffled via choose so each run is dynamic
// while preserving the official room-type ratios and leaving start/boss/sphinx untouched.
func buildBastetOrdealBalancedRoomMaps(
	dungeon worldmap.Dungeon,
	mazeIndex int,
	choose func(int) (int, error),
) (map[worldmap.RoomCoordinate]int64, bool, error) {
	dist, ok := bastetOrdealDistributionForDungeon(dungeon.ID)
	if !ok || mazeIndex < 0 || mazeIndex >= len(dungeon.Mazes) {
		return nil, false, nil
	}
	maze := dungeon.Mazes[mazeIndex]

	type cellEntry struct {
		coord  worldmap.RoomCoordinate
		mapIDs []int64
	}
	seen := make(map[worldmap.RoomCoordinate]struct{}, len(maze.MapSpecifications))
	cells := make([]cellEntry, 0, len(maze.MapSpecifications))
	for _, spec := range maze.MapSpecifications {
		if !isBastetOrdealMultiRoleCell(spec, maze) {
			continue
		}
		coord := worldmap.RoomCoordinate{X: spec.Coordinate.X, Y: spec.Coordinate.Y}
		if _, dup := seen[coord]; dup {
			continue
		}
		seen[coord] = struct{}{}
		cells = append(cells, cellEntry{coord: coord, mapIDs: spec.MapIDs})
	}
	if len(cells) == 0 {
		return nil, false, nil
	}
	sort.Slice(cells, func(i, j int) bool {
		if cells[i].coord.Y != cells[j].coord.Y {
			return cells[i].coord.Y < cells[j].coord.Y
		}
		return cells[i].coord.X < cells[j].coord.X
	})

	slots := make([]int, 0, len(cells))
	appendSlot := func(slot, count int) {
		for i := 0; i < count && len(slots) < len(cells); i++ {
			slots = append(slots, slot)
		}
	}
	appendSlot(1, dist.TriggerCount) // trigger
	appendSlot(2, dist.MapCount)     // map piece
	appendSlot(3, dist.TrapCount)    // trap / ordeal
	for len(slots) < len(cells) {
		slots = append(slots, 0) // normal
	}

	// Fisher-Yates shuffle using the service's deterministic/injectable RNG.
	for i := len(slots) - 1; i > 0; i-- {
		j, err := choose(i + 1)
		if err != nil {
			return nil, false, err
		}
		slots[i], slots[j] = slots[j], slots[i]
	}

	assigned := make(map[worldmap.RoomCoordinate]int64, len(cells))
	for i, cell := range cells {
		assigned[cell.coord] = cell.mapIDs[slots[i]]
	}
	return assigned, true, nil
}
