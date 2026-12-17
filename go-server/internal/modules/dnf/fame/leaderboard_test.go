package fame

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestLeaderboardRankingFilterAndAssets(t *testing.T) {
	lb := NewLeaderboard()
	now := time.Unix(1795875000, 0)
	lb.ReplaceAll([]LeaderboardEntry{
		{CharacterID: "101", Name: "张三", Profession: "剑神", Level: 90, Total: 13439, Core: 12068, Other: 1371, RankIndex: 5, RankName: "英杰", Categories: [8]uint16{5233, 6555, 280, 0, 855, 516, 0, 0}},
		{CharacterID: "102", Name: "武炼大佬", Profession: "帝血弑天", Level: 90, Total: 15200, Core: 12800, Other: 2400, RankIndex: 6, RankName: "武炼"},
		{CharacterID: "103", Name: "萌新", Profession: "鬼剑士", Level: 85, Total: 1800, Core: 1800, Other: 0, RankIndex: 0, RankName: "探索"},
		{CharacterID: "104", Name: "同分二号", Profession: "天帝", Level: 90, Total: 13439, Core: 12200, Other: 1239, RankIndex: 5, RankName: "英杰"},
	}, now)

	rules := DefaultRules()
	page := lb.Query(LeaderboardQuery{SelfCharacterID: "101", RankIndex: -1, Page: 1, PageSize: 10}, rules)
	if page.TotalPlayers != 4 || page.FilteredPlayers != 4 || len(page.Items) != 4 {
		t.Fatalf("unexpected counts: %+v", page)
	}
	if page.Items[0].CharacterID != "102" || page.Items[0].Rank != 1 {
		t.Fatalf("expected #1=102, got %+v", page.Items[0])
	}
	// Tie on Total=13439 broken by Core DESC (104 has Core 12200 > 101's 12068)
	if page.Items[1].CharacterID != "104" || page.Items[2].CharacterID != "101" {
		t.Fatalf("unexpected tie-break order: %+v", page.Items)
	}
	if page.Self == nil || page.Self.Rank != 3 || page.Self.RankName != "英杰" {
		t.Fatalf("unexpected self entry: %+v", page.Self)
	}
	if page.TierCounts[6] != 1 || page.TierCounts[5] != 2 || page.TierCounts[0] != 1 {
		t.Fatalf("unexpected tier counts: %v", page.TierCounts)
	}

	// Real-time Upsert elevates 101 to #1
	lb.Upsert(LeaderboardEntry{
		CharacterID: "101", Name: "张三", Profession: "剑神", Level: 90,
		Total: 16000, Core: 13500, Other: 2500, RankIndex: 6, RankName: "武炼",
	})
	page2 := lb.Query(LeaderboardQuery{SelfCharacterID: "101", RankIndex: 6, Search: "剑神", Page: 1, PageSize: 10}, rules)
	if page2.Self == nil || page2.Self.Rank != 1 || page2.FilteredPlayers != 1 || page2.Items[0].CharacterID != "101" {
		t.Fatalf("upsert/filter failed: %+v", page2)
	}
	if len(page2.Professions) != 4 {
		t.Fatalf("expected 4 unique professions, got %v", page2.Professions)
	}
	pageByName := lb.Query(LeaderboardQuery{RankIndex: -1, Search: "同分", Page: 1, PageSize: 10}, rules)
	if pageByName.FilteredPlayers != 1 || pageByName.Items[0].CharacterID != "104" {
		t.Fatalf("Chinese character name search failed: %+v", pageByName)
	}
	pageByProf := lb.Query(LeaderboardQuery{RankIndex: -1, Profession: "帝血弑天", Page: 1, PageSize: 10}, rules)
	if pageByProf.FilteredPlayers != 1 || pageByProf.Items[0].CharacterID != "102" {
		t.Fatalf("profession dropdown filter failed: %+v", pageByProf)
	}

	// Verify embedded HTML and all 7 classic badge PNGs
	if len(LeaderboardHTML) < 1000 {
		t.Fatalf("embedded LeaderboardHTML unexpectedly short: %d", len(LeaderboardHTML))
	}
	for i := 0; i < 7; i++ {
		png, ok := BadgePNG(i)
		if !ok || len(png) < 100 || string(png[:4]) != "\x89PNG" {
			t.Fatalf("badge %d invalid (ok=%v len=%d)", i, ok, len(png))
		}
	}
	if _, ok := BadgePNG(7); ok {
		t.Fatalf("out-of-range badge should fail")
	}
}

func TestTGPBadgePNGForJob(t *testing.T) {
	for rank := 0; rank < 7; rank++ {
		base, ok := BadgePNG(rank)
		if !ok || len(base) < 1000 || string(base[:4]) != "\x89PNG" {
			t.Fatalf("BadgePNG(%d) invalid: ok=%v len=%d", rank, ok, len(base))
		}
		for _, job := range []int{0, 1, 2, 3, 4, 6, 12, 13, 14, 99} {
			got, ok := BadgePNGForJob(rank, job)
			if !ok || len(got) < 1000 || string(got[:4]) != "\x89PNG" {
				t.Fatalf("BadgePNGForJob(%d, %d) invalid: ok=%v len=%d", rank, job, ok, len(got))
			}
		}
	}
	if _, ok := BadgePNGForJob(7, 0); ok {
		t.Fatal("expected rank=7 to return false")
	}
}

func TestLeaderboardLookupNoRebuildAndConcurrentPublication(t *testing.T) {
	l := NewLeaderboard()
	e := LeaderboardEntry{CharacterID: "1", Total: 50, UpdatedAt: 1}
	l.Upsert(e)
	snap := l.snap.Load()
	e.UpdatedAt = 2
	l.Upsert(e)
	if snap != l.snap.Load() {
		t.Fatal("timestamp rebuilt ranking")
	}
	if got, ok := l.Lookup(" 1 "); !ok || got.UpdatedAt != 2 || got.Rank != 1 {
		t.Fatal(got)
	}
	q := LeaderboardQuery{RankIndex: -1, SelfCharacterID: "1"}
	if got := l.Query(q, DefaultRules()); got.Self.UpdatedAt != 2 || got.Items[0].UpdatedAt != 2 {
		t.Fatal(got)
	}
	e.Categories[0]++
	l.Upsert(e)
	if snap == l.snap.Load() {
		t.Fatal("category change ignored")
	}
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			for j := range 100 {
				switch i {
				case 0:
					l.ReplaceAll([]LeaderboardEntry{e, {CharacterID: "2", Total: j}}, time.Unix(int64(j), 0))
				case 1:
					v := e
					v.Total = j
					l.Upsert(v)
				default:
					got, ok := l.Lookup("1")
					if !ok || got.Rank < 1 || l.Count() == 0 {
						t.Error("missing entry")
					}
					p := l.Query(q, DefaultRules())
					if p.Self == nil || p.Items[p.Self.Rank-1].CharacterID != "1" {
						t.Error("mixed snapshot")
					}
				}
			}
		})
	}
	wg.Wait()
}

func TestLeaderboardScanPreservesOnlineWrites(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scores []int
	}{
		{"raise", []int{200}},
		{"same-second decrease", []int{200, 50}},
		{"timestamp only", []int{100}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lb := NewLeaderboard()
			initial := LeaderboardEntry{CharacterID: "1", Total: 100, UpdatedAt: 10}
			lb.ReplaceAll([]LeaderboardEntry{initial}, time.Unix(10, 0))
			seq := lb.UpsertSeq()
			scan := time.Unix(20, 0)
			stale := []LeaderboardEntry{{CharacterID: "1", Total: 100, UpdatedAt: 20}}
			for _, score := range tc.scores {
				lb.Upsert(LeaderboardEntry{CharacterID: "1", Total: score, UpdatedAt: 21})
			}
			lb.Upsert(LeaderboardEntry{CharacterID: "2", Total: 300, UpdatedAt: 21})
			if err := lb.ReplaceAllSince(t.Context(), seq, stale, scan, nil); err != nil {
				t.Fatal(err)
			}
			page := lb.Query(LeaderboardQuery{SelfCharacterID: "1", RankIndex: -1}, DefaultRules())
			if page.UpdatedAt != 20 || page.TotalPlayers != 2 || len(page.Items) != 2 || page.Self == nil || *page.Self != page.Items[1] {
				t.Fatalf("bad publication: %+v", page)
			}
			for i, want := range []LeaderboardEntry{
				{CharacterID: "2", Total: 300, UpdatedAt: 21},
				{CharacterID: "1", Total: tc.scores[len(tc.scores)-1], UpdatedAt: 21},
			} {
				got, ok := lb.Lookup(want.CharacterID)
				if !ok || got != page.Items[i] || got.Rank != i+1 || got.Total != want.Total || got.UpdatedAt != want.UpdatedAt {
					t.Fatalf("rank %d: got %+v, want %+v", i+1, got, want)
				}
			}

			// A later scan can replace 1 and remove the no-longer-active 2.
			nextSeq := lb.UpsertSeq()
			next := []LeaderboardEntry{{CharacterID: "1", Total: 75, UpdatedAt: 22}}
			if err := lb.ReplaceAllSince(t.Context(), nextSeq, next, time.Unix(22, 0), nil); err != nil {
				t.Fatal(err)
			}
			if _, exists := lb.Lookup("2"); exists || lb.Count() != 1 {
				t.Fatal("deleted character retained")
			}
			if e, ok := lb.Lookup("1"); !ok || e.Rank != 1 || e.Total != 75 {
				t.Fatalf("newer scan ignored: %+v", e)
			}
		})
	}
}

func TestLeaderboardScanOrderIgnoresWallClock(t *testing.T) {
	lb := NewLeaderboard()
	seq := lb.UpsertSeq()
	lb.Upsert(LeaderboardEntry{CharacterID: "1", Total: 50, UpdatedAt: 20})
	stale := []LeaderboardEntry{{CharacterID: "1", Total: 100, UpdatedAt: 20}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := lb.ReplaceAllSince(ctx, seq, stale, time.Unix(20, 0), nil); err != context.Canceled || !lb.LastSyncedAt().IsZero() {
		t.Fatal("cancelled scan published", err)
	}
	if err := lb.ReplaceAllSince(t.Context(), seq, stale, time.Unix(20, 0), nil); err != nil {
		t.Fatal(err)
	}
	if got, ok := lb.Lookup("1"); !ok || got.Total != 50 {
		t.Fatalf("lost lower score in same second: %+v", got)
	}
}
