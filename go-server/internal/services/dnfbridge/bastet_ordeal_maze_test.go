package dnfbridge

import (
	"testing"

	dnfdungeon "longheng.io/server/internal/modules/dnf/dungeon"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

func buildSyntheticBastetDungeon(id int64, w, h int) worldmap.Dungeon {
	specs := make([]worldmap.MapSpecification, 0, w*h)
	start := &worldmap.MazePoint{X: 0, Y: 0}
	boss := &worldmap.MazePoint{X: int64(w - 1), Y: int64(h - 1)}
	sphinx := worldmap.Point{X: int64(w - 2), Y: int64(h - 1)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			pt := worldmap.Point{X: int64(x), Y: int64(y)}
			switch {
			case x == int(start.X) && y == int(start.Y):
				specs = append(specs, worldmap.MapSpecification{Coordinate: pt, MapIDs: []int64{90001}})
			case x == int(boss.X) && y == int(boss.Y):
				specs = append(specs, worldmap.MapSpecification{Coordinate: pt, MapIDs: []int64{90002}})
			case pt == sphinx:
				specs = append(specs, worldmap.MapSpecification{Coordinate: pt, MapIDs: []int64{90003, 90003, 90003, 90003}})
			default:
				base := int64((y*w+x)*10 + 1000)
				specs = append(specs, worldmap.MapSpecification{
					Coordinate: pt,
					MapIDs:     []int64{base + 0, base + 1, base + 2, base + 3},
				})
			}
		}
	}
	return worldmap.Dungeon{
		ID: id,
		Mazes: []worldmap.Maze{
			{
				Index:             0,
				Start:             start,
				Boss:              boss,
				MapSpecifications: specs,
			},
		},
	}
}

func TestBuildBastetOrdealBalancedRoomMapsExactRatios(t *testing.T) {
	cases := []struct {
		name        string
		dungeonID   int64
		w, h        int
		wantNormal  int
		wantTrigger int
		wantMap     int
		wantTrap    int
	}{
		{
			name:        "4986_royal_tomb_6x3",
			dungeonID:   dnfdungeon.BastetOrdealNormalDungeonID,
			w:           6,
			h:           3,
			wantNormal:  6,
			wantTrigger: 3,
			wantMap:     3,
			wantTrap:    3,
		},
		{
			name:        "4987_bastet_ordeal_6x6",
			dungeonID:   dnfdungeon.BastetOrdealHardDungeonID,
			w:           6,
			h:           6,
			wantNormal:  18,
			wantTrigger: 3,
			wantMap:     5,
			wantTrap:    7,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := buildSyntheticBastetDungeon(tc.dungeonID, tc.w, tc.h)
			step := 0
			choose := func(n int) (int, error) {
				step = (step*7 + 3) % n
				return step, nil
			}
			assigned, ok, err := buildBastetOrdealBalancedRoomMaps(d, 0, choose)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !ok {
				t.Fatalf("expected balanced assignment to activate for dungeon %d", tc.dungeonID)
			}
			// Start, boss, and sphinx must not be in assigned map.
			for _, excluded := range []worldmap.RoomCoordinate{
				{X: 0, Y: 0},
				{X: int64(tc.w - 1), Y: int64(tc.h - 1)},
				{X: int64(tc.w - 2), Y: int64(tc.h - 1)},
			} {
				if _, exists := assigned[excluded]; exists {
					t.Fatalf("fixed room %s should not be overridden", excluded)
				}
			}
			counts := [4]int{}
			for _, mapID := range assigned {
				slot := int(mapID % 10)
				if slot < 0 || slot > 3 {
					t.Fatalf("unexpected mapID=%d", mapID)
				}
				counts[slot]++
			}
			if counts[0] != tc.wantNormal || counts[1] != tc.wantTrigger || counts[2] != tc.wantMap || counts[3] != tc.wantTrap {
				t.Fatalf("slot counts got=[normal:%d trigger:%d map:%d trap:%d] want=[normal:%d trigger:%d map:%d trap:%d]",
					counts[0], counts[1], counts[2], counts[3],
					tc.wantNormal, tc.wantTrigger, tc.wantMap, tc.wantTrap)
			}
		})
	}
}

func TestBuildBastetOrdealBalancedRoomMapsIgnoresOtherDungeons(t *testing.T) {
	d := buildSyntheticBastetDungeon(4979, 3, 2)
	assigned, ok, err := buildBastetOrdealBalancedRoomMaps(d, 0, func(n int) (int, error) { return 0, nil })
	if err != nil || ok || assigned != nil {
		t.Fatalf("expected no-op for tutorial dungeon 4979, got assigned=%v ok=%v err=%v", assigned, ok, err)
	}
}
