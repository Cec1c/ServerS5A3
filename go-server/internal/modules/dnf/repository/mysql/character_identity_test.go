package mysql

import (
	"context"
	"errors"
	"testing"

	"longheng.io/server/internal/modules/dnf/repository"
)

func TestMySQLCharacterIdentityRequiresUniqueActiveIdentityAcrossShards(t *testing.T) {
	row := func(id, account string) fakeSQLRow { return fakeSQLRow{values: []any{id, account}} }
	for _, tc := range []struct {
		name    string
		sets    []fakeSQLRows
		wantErr bool
		found   bool
	}{
		{"absent", []fakeSQLRows{{}, {}}, false, false},
		{"second_shard", []fakeSQLRows{{}, {rows: []fakeSQLRow{row("88", "a")}}}, false, true},
		{"same_shard_ambiguous", []fakeSQLRows{{rows: []fakeSQLRow{row("88", "a"), row("99", "a")}}}, true, false},
		{"cross_shard_ambiguous", []fakeSQLRows{{rows: []fakeSQLRow{row("88", "a")}}, {rows: []fakeSQLRow{row("99", "b")}}}, true, false},
		{"same_identity_replicated", []fakeSQLRows{{rows: []fakeSQLRow{row("88", "a")}}, {rows: []fakeSQLRow{row("88", "a")}}}, false, true},
		{"account_conflict", []fakeSQLRows{{rows: []fakeSQLRow{row("88", "a")}}, {rows: []fakeSQLRow{row("88", "b")}}}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &fakeSQLDB{rowsets: tc.sets}
			g, err := NewMySQLGroup(db, MySQLGroupOptions{DatabasePlan: repository.DatabasePlan{WriteDatabases: []string{"w1"}, ReadDatabases: []string{"r1", "r2"}}})
			if err != nil {
				t.Fatal(err)
			}
			id, account, found, err := g.Character.(repository.CharacterIdentityByNameReader).FindIdentityByName(context.Background(), " receiver ")
			if errors.Is(err, repository.ErrCharacterNameAmbiguous) != tc.wantErr || found != tc.found || found && (id != "88" || account != "a") {
				t.Fatalf("%q %q %t %v", id, account, found, err)
			}
			if !tc.wantErr && len(db.execs) != 2 {
				t.Fatalf("skipped a shard: %+v", db.execs)
			}
			for _, call := range db.execs {
				assertContains(t, call.Query, "delete_flag = 0 LIMIT 2")
				if call.Args[0] != "receiver" {
					t.Fatal(call.Args)
				}
			}
		})
	}
}
