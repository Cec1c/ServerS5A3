package mysql

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

// Exercise the settlement entry and real pet SQL store through the transaction
// observing driver. A pet reward must share the settlement commit/rollback and
// must never write another character's pets.
func TestMySQLCharacterSettlementPetUsesSameTransactionAndOwner(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		name := "commit"
		if rollback {
			name = "rollback"
		}
		t.Run(name, func(t *testing.T) {
			state := &raidLedgerSQLState{characterAccount: "a", allowOwnerHint: true}
			db := sql.OpenDB(raidLedgerSQLConnector{state: state})
			defer db.Close()
			u := &mysqlCharacterSettlementUnitOfWork{router: mysqlRouter{
				db: SQLDBAdapter{DB: db}, readDBs: []string{"readonly"},
				writeDBs: []string{"shard_a"}, tablePrefix: "dnf", now: time.Now,
			}}
			abort := errors.New("failure after pet reward")
			ctx := context.Background()
			err := u.WithinCharacterSettlement(ctx, "19", func(tx repo.Group) error {
				if tx.Pet == nil {
					t.Fatal("settlement pet repository missing")
				}
				writes, reads := len(state.writeSQL), len(state.queries)
				if _, _, err := tx.Pet.Load(ctx, "20"); err == nil {
					t.Fatal("foreign pet read accepted")
				}
				if err := tx.Pet.Save(ctx, repo.PetRecord{CharacterID: "20"}); err == nil {
					t.Fatal("foreign pet write accepted")
				}
				if len(state.writeSQL) != writes || len(state.queries) != reads {
					t.Fatal("foreign pet access reached SQL")
				}
				if err := tx.Pet.Save(ctx, repo.PetRecord{CharacterID: "19", Entries: map[string]repo.PetEntry{
					"reward": {PetKey: "reward", CreatureKey: 1, ItemID: 63493, SourceListType: 7, SourceSlotIndex: 1, Level: 1, Satiety: 100},
				}}); err != nil {
					return err
				}
				if rollback {
					return abort
				}
				return nil
			})
			if rollback && !errors.Is(err, abort) || !rollback && err != nil {
				t.Fatalf("settlement: %v", err)
			}
			if state.begins != 1 || state.outsideTxOperations != 1 {
				t.Fatalf("transaction escaped: %+v", state)
			}
			if rollback && (state.commits != 0 || state.rollbacks != 1) || !rollback && (state.commits != 1 || state.rollbacks != 0) {
				t.Fatalf("wrong outcome: %+v", state)
			}
			petWrite := false
			for _, query := range state.writeSQL {
				if strings.HasPrefix(query, "INSERT INTO") && strings.Contains(query, "`dnf_"+mysqlPetEntriesTable+"`") {
					petWrite = true
				}
			}
			if !petWrite {
				t.Fatalf("pet entry not written: %v", state.writeSQL)
			}
		})
	}
}
