package memory

import (
	"context"
	"errors"
	"testing"

	"longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/platform/db"
)

func TestMailboxRecipientIsReadOnlyAndCloned(t *testing.T) {
	ctx := context.Background()
	g := NewMemoryGroup()
	for _, id := range []string{"77", "88"} {
		if err := g.Character.Save(ctx, repository.CharacterRecord{CharacterID: id, AccountID: "a", Stats: map[string]int64{"gold": 100}}); err != nil {
			t.Fatal(err)
		}
	}
	err := g.MailboxAssets.WithinMailboxAssets(ctx, "77", "88", func(c repository.CharacterRepository, _ repository.InventoryRepository, _ repository.MailboxRepository) error {
		r, found, err := c.Load(ctx, "88")
		if err != nil || !found {
			t.Fatalf("recipient=%v %v", found, err)
		}
		r.Stats["gold"] = 0
		again, _, err := c.Load(ctx, "88")
		if err != nil || again.Stats["gold"] != 100 {
			t.Fatal("recipient snapshot aliased")
		}
		if err := c.Save(ctx, r); !errors.Is(err, db.ErrRecordKeyRequired) {
			t.Fatalf("recipient write=%v", err)
		}
		if err := repository.SaveCharacterFields(ctx, c, r, repository.CharacterFieldStats); !errors.Is(err, db.ErrRecordKeyRequired) {
			t.Fatalf("recipient partial write=%v", err)
		}
		if _, _, err := c.Load(ctx, "99"); !errors.Is(err, db.ErrRecordKeyRequired) {
			t.Fatalf("unrelated read=%v", err)
		}
		if _, ok := c.(interface {
			RecordActivity(context.Context, repository.ActivityEvent) (bool, error)
		}); !ok {
			t.Fatal("activity capability lost")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r, _, _ := g.Character.Load(ctx, "88")
	if r.Stats["gold"] != 100 {
		t.Fatal("recipient mutated")
	}
}
