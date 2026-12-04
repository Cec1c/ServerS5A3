package guild

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func TestGuildReadSnapshotWarmSingleFlightAndRevision(t *testing.T) {
	store, reg, owner, now := newSnapshotSettingsFixture(t)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := WarmGuildReadSnapshot(context.Background(), store); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if store.loads != 1 {
		t.Fatalf("cold snapshot decoded from %d loads", store.loads)
	}
	if _, ok, err := ReadGuildEntitlement(context.Background(), store, owner); err != nil || !ok || store.loads != 1 {
		t.Fatal("prewarm did not populate read cache", err)
	}
	reg.Guilds[1].Members["1"] = Member{CharacterID: "1", AccountID: "changed", Name: "member", Grade: 1, Level: 90, ServerGroup: 1, JoinedAt: now}
	if err := Save(context.Background(), store, reg, now); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ReadGuildEntitlement(context.Background(), store, owner); err != nil || ok {
		t.Fatal("warmed cache bypassed new revision", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := WarmGuildReadSnapshot(ctx, store); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := WarmGuildReadSnapshot(ctx, nil); err != nil {
		t.Fatal("unsupported repository should not prewarm", err)
	}
}
