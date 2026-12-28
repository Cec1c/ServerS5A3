package dnfbridge

import (
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/battlepass"
	"longheng.io/server/internal/modules/dnf/characterdata"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

func TestCompactCurrentRenameRosterRowsDropsHeavyState(t *testing.T) {
	rows := compactCurrentRenameRosterRows([]repo.CharacterRecord{{
		CharacterID: "19", AccountID: "a", Slot: 2, Name: "角色", Job: "swordman", Level: 100,
		Stats:  map[string]int64{characterdata.RenameEntitlementStat: 1, "gold": 999},
		Roster: repo.CharacterRoster{Entry: repo.CharacterRosterEntry{EquipSummary: []repo.CharacterRosterEquipSummary{{}}}},
	}})
	if len(rows) != 1 || rows[0].Stats[characterdata.RenameEntitlementStat] != 1 || rows[0].Stats["gold"] != 0 {
		t.Fatalf("compact rename row=%+v", rows)
	}
	if len(rows[0].Roster.Entry.EquipSummary) != 0 || rows[0].Location != (repo.CharacterLocation{}) {
		t.Fatalf("heavy rename fields retained=%+v", rows[0])
	}
}

func TestBattlePassPushCountersKeepsCurrentSeasonOnly(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	policy := battlepass.Policy{ID: 1, Start: now.AddDate(0, 0, -7), End: now.AddDate(0, 0, 10)}
	row := battlePassPushCounters(repo.CharacterRecord{AccountID: "a", CharacterID: "19", Stats: map[string]int64{
		repo.BattlePassCounterPrefix + "2026-12-20:1:0": 2,
		repo.BattlePassCounterPrefix + "2020-01-01:1:0": 8,
		"gold": 100,
	}}, policy, now)
	if len(row.Stats) != 1 || row.Stats[repo.BattlePassCounterPrefix+"2026-12-20:1:0"] != 2 {
		t.Fatalf("battlepass compact stats=%v", row.Stats)
	}
	if got := compactBattlePassAccount(repo.AccountRecord{AccountID: "a", State: "online", Metadata: map[string]string{battlepass.MetadataKey: "{}", "unrelated": "large"}}); len(got.Metadata) != 1 || got.Metadata[battlepass.MetadataKey] != "{}" || got.State != "" {
		t.Fatalf("battlepass compact account=%+v", got)
	}
}
