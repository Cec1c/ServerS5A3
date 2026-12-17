package mysql

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/platform/db"
)

func TestMailboxRecipientReadUsesLockedWriteDatabaseAndCannotWrite(t *testing.T) {
	ctx := context.Background()
	state := newSemesterSQLState("success")
	conn := sql.OpenDB(semesterSQLConnector{state})
	defer conn.Close()
	u := &mysqlMailboxAssetUnitOfWork{router: mysqlRouter{
		db: SQLDBAdapter{DB: conn}, readDBs: []string{"readonly"}, writeDBs: []string{"primary"},
		tablePrefix: "dnf", now: time.Now,
	}}
	err := u.WithinMailboxAssets(ctx, "77", "88", func(c repository.CharacterRepository, _ repository.InventoryRepository, _ repository.MailboxRepository) error {
		recipient, found, err := c.Load(ctx, "88")
		if err != nil || !found || recipient.CharacterID != "88" || recipient.AccountID != "a88" {
			t.Fatalf("recipient read: %q %q %t %v", recipient.CharacterID, recipient.AccountID, found, err)
		}
		if _, _, err := c.Load(ctx, "99"); !errors.Is(err, db.ErrRecordKeyRequired) {
			t.Fatalf("unrelated read=%v", err)
		}
		if err := c.Save(ctx, recipient); !errors.Is(err, db.ErrRecordKeyRequired) {
			t.Fatalf("recipient write=%v", err)
		}
		if err := repository.SaveCharacterFields(ctx, c, recipient, repository.CharacterFieldStats); !errors.Is(err, db.ErrRecordKeyRequired) {
			t.Fatalf("recipient partial write=%v", err)
		}
		recorder, ok := c.(interface {
			RecordActivity(context.Context, repository.ActivityEvent) (bool, error)
		})
		if !ok {
			t.Fatal("activity capability lost")
		}
		if _, err := recorder.RecordActivity(ctx, repository.ActivityEvent{CharacterID: "88"}); !errors.Is(err, db.ErrRecordKeyRequired) {
			t.Fatalf("recipient activity=%v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if begin, commit, rollback, writes := state.snapshot(); begin != 1 || commit != 1 || rollback != 0 || writes != 0 {
		t.Fatal(state.describe())
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if len(state.queries) == 0 {
		t.Fatal("missing recipient query")
	}
	assertContains(t, state.queries[0], "`primary`.`dnf_characters`")
	assertContains(t, state.queries[0], "FOR UPDATE")
}
