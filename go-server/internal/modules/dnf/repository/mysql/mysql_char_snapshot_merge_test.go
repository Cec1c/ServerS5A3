package mysql

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/repository"
)

func TestMySQLCharacterSaveFieldsMergesPartialSnapshotPerRole(t *testing.T) {
	database := &fakeSQLDB{}
	store := newTestMySQLGroup(t, database).Character.(*mysqlCharStore)
	store.trackStatChanges = true
	previous := repository.CharacterRecord{
		CharacterID: "A",
		AccountID:   "old-account",
		Slot:        1,
		Name:        "old-name",
		Job:         "old-job",
		Level:       90,
		CreatedAt:   time.Unix(100, 0).UTC(),
		Stats:       map[string]int64{"grow_type": 33, "gold": 10},
		Location:    repository.CharacterLocation{ChannelID: 7, TownID: 38, RoomID: "old-room"},
		Roster: repository.CharacterRoster{Entry: repository.CharacterRosterEntry{
			EquipSummary: []repository.CharacterRosterEquipSummary{{Slot: 12, ItemIDOrIcon: 123}},
		}},
	}
	store.loadedSnapshots = map[string]repository.CharacterRecord{
		previous.CharacterID: repository.CloneCharacter(previous),
		"B":                  repository.CharacterRecord{CharacterID: "B", AccountID: "other-account", Stats: map[string]int64{"gold": 1}},
	}

	base := repository.CharacterRecord{
		CharacterID: "A",
		AccountID:   "new-account",
		Slot:        2,
		Name:        "new-name",
		Job:         "new-job",
		Level:       91,
	}
	if err := store.SaveFields(context.Background(), base, repository.CharacterFieldBase); err != nil {
		t.Fatal(err)
	}
	got := store.loadedSnapshots["A"]
	if got.AccountID != "new-account" || got.Slot != 2 || got.Name != "new-name" || got.Level != 91 {
		t.Fatalf("base fields were not merged: %+v", got)
	}
	if got.Stats["grow_type"] != 33 || got.Location.RoomID != "old-room" || got.CreatedAt != previous.CreatedAt || len(got.Roster.Entry.EquipSummary) != 1 {
		t.Fatalf("unwritten fields were lost after base save: %+v", got)
	}

	stats := repository.CharacterRecord{CharacterID: "A", Stats: map[string]int64{"grow_type": 44, "gold": 20}}
	if err := store.SaveFields(context.Background(), stats, repository.CharacterFieldStats); err != nil {
		t.Fatal(err)
	}
	got = store.loadedSnapshots["A"]
	if got.AccountID != "new-account" || got.Name != "new-name" || got.Location.RoomID != "old-room" || got.Roster.Entry.EquipSummary[0].ItemIDOrIcon != 123 {
		t.Fatalf("unwritten fields were lost after stats save: %+v", got)
	}
	if got.Stats["grow_type"] != 44 || got.Stats["gold"] != 20 {
		t.Fatalf("stats fields were not updated: %+v", got.Stats)
	}
	if _, ok := store.loadedSnapshots["B"]; !ok {
		t.Fatal("saving A removed B snapshot")
	}
}

func TestMySQLCharacterSnapshotSurvivesOtherRoleLoadMiss(t *testing.T) {
	database := &fakeSQLDB{rows: []fakeSQLRow{{err: sql.ErrNoRows}}}
	store := newTestMySQLGroup(t, database).Character.(*mysqlCharStore)
	store.router.lockReads = true
	store.trackStatChanges = true
	store.loadedSnapshots = map[string]repository.CharacterRecord{
		"A": {CharacterID: "A", AccountID: "account-a", Stats: map[string]int64{"gold": 10}},
	}
	alias := store.loadedSnapshots["A"]
	store.loadedSnapshot = &alias
	if _, found, err := store.Load(context.Background(), "B"); err != nil || found {
		t.Fatalf("Load(B) miss = found=%t err=%v", found, err)
	}
	if snapshot, ok := store.characterSnapshot("A"); !ok || snapshot.Stats["gold"] != 10 {
		t.Fatalf("Load(B) miss damaged A snapshot: %+v ok=%t", snapshot, ok)
	}
}

func TestMySQLCharacterSaveFieldsWithoutPreviousDoesNotCreateBaseline(t *testing.T) {
	database := &fakeSQLDB{}
	store := newTestMySQLGroup(t, database).Character.(*mysqlCharStore)
	store.trackStatChanges = true
	if err := store.SaveFields(context.Background(), repository.CharacterRecord{CharacterID: "new", Name: "new"}, repository.CharacterFieldBase); err != nil {
		t.Fatal(err)
	}
	if store.loadedSnapshots != nil || store.loadedSnapshot != nil {
		t.Fatalf("save without previous created pseudo baseline: map=%v alias=%v", store.loadedSnapshots, store.loadedSnapshot)
	}
}

func TestMySQLCharacterListByAccountUsesOriginNewlineSeparator(t *testing.T) {
	database := &fakeSQLDB{rows: []fakeSQLRow{{values: []any{""}}}}
	store := newTestMySQLGroup(t, database).Character.(*mysqlCharStore)
	if _, err := store.ListByAccount(context.Background(), "account", 1); err != nil {
		t.Fatal(err)
	}
	if len(database.execs) != 1 {
		t.Fatalf("query count=%d", len(database.execs))
	}
	if !strings.Contains(database.execs[0].Query, "SEPARATOR '\n'") || strings.Contains(database.execs[0].Query, "SEPARATOR '\\n'") {
		t.Fatalf("ListByAccount separator drifted: %q", database.execs[0].Query)
	}
}
