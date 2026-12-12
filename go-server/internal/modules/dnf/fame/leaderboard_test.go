package fame

import (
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
