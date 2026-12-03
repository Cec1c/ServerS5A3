package dnfbridge

import (
	"fmt"
	"testing"
	"time"
)

func TestTownVisibilityCrowd(t *testing.T) {
	for _, n := range []int{80, 100, 150} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			peers := make([]onlinePlayerInfo, n)
			for i := range peers {
				peers[i] = onlinePlayerInfo{CharacterID: uint16(i + 1), PositionX: uint16(i * 10)}
			}
			for _, v := range peers {
				got := selectTownVisible(v, peers, 30, nil, nil, time.Now())
				if len(got) != 30 {
					t.Fatalf("viewer %d: got %d", v.CharacterID, len(got))
				}
				for _, p := range got {
					if p.CharacterID == v.CharacterID {
						t.Fatal("self in remote roster")
					}
				}
			}
			t.Logf("%d players: %d -> 30 remote actors, %.1f%% reduction", n, n-1, 100*(1-30/float64(n-1)))
		})
	}
}
func TestTownVisibilityReplacement(t *testing.T) {
	now := time.Now()
	v := onlinePlayerInfo{CharacterID: 1}
	peers := []onlinePlayerInfo{{CharacterID: 2, PositionX: 100}, {CharacterID: 3, PositionX: 80}}
	old := map[uint16]time.Time{2: now.Add(-time.Second)}
	check := func(want uint16) {
		t.Helper()
		got := selectTownVisible(v, peers, 1, old, nil, now)
		if len(got) != 1 || got[0].CharacterID != want {
			t.Fatalf("want %d got %v", want, got)
		}
	}
	check(2)
	peers[1].PositionX = 79
	check(3)
	old[2] = now
	check(2)
	peers = peers[1:]
	check(3)
}
