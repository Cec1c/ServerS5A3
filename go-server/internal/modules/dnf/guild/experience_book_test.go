package guild

import (
	"context"
	"reflect"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestUseGuildExperienceBookRequiresConfiguredCompatibleGrowth(t *testing.T) {
	now := time.Unix(1770000000, 0).UTC()
	for _, tc := range []struct {
		name, ladder string
		level        uint16
		exp, wantExp uint32
		expiry       time.Time
		extra        map[string]string
	}{
		{name: "blank configuration", level: 1},
		{name: "invalid configuration", ladder: "0,500,500", level: 1},
		{name: "existing level incompatible", ladder: "0,500,1000", level: 4, exp: 200},
		{name: "existing experience above cap", ladder: "0,500,1000", level: 3, exp: 1200},
		{name: "at cap", ladder: "0,500,1000", level: 3, exp: 1000},
		{name: "expired", ladder: "0,500,1000", level: 1, expiry: now},
		{name: "locked", ladder: "0,500,1000", level: 1, extra: map[string]string{"equipment_lock_state": "1"}},
		{name: "commit cap and level", ladder: "0,500,1000", level: 2, exp: 800, wantExp: 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(guildLevelLadderEnv, tc.ladder)
			ctx := context.Background()
			repos := memory.NewMemoryGroup()
			registry, g, owner, _ := textRegistry(t)
			g.Level, g.Experience = tc.level, tc.exp
			if err := Save(ctx, repos.Settings, registry, now); err != nil {
				t.Fatal(err)
			}
			if err := repos.Character.Save(ctx, repo.CharacterRecord{CharacterID: owner.CharacterID, AccountID: owner.AccountID}); err != nil {
				t.Fatal(err)
			}
			stack := repo.ItemStack{ItemID: 1200, Count: 2, ExpireAt: tc.expiry, Extra: tc.extra}
			if err := repos.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: owner.CharacterID, Slots: map[string]repo.ItemStack{"0:9": stack}}); err != nil {
				t.Fatal(err)
			}
			before, _, err := repos.Inventory.Load(ctx, owner.CharacterID)
			if err != nil {
				t.Fatal(err)
			}

			result, useErr := UseExperienceBook(ctx, repos.Guild, ExperienceBookCommand{Owner: owner, SourceSlotIndex: 9, ItemID: 1200, Amount: 500, Now: now})
			updated, err := Load(ctx, repos.Settings)
			if err != nil {
				t.Fatal(err)
			}
			afterGuild, _, ok := updated.GuildForOwner(owner)
			if !ok {
				t.Fatal("missing membership")
			}
			afterBag, _, err := repos.Inventory.Load(ctx, owner.CharacterID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantExp == 0 {
				if useErr == nil || afterGuild.Experience != tc.exp || afterGuild.Level != tc.level || !reflect.DeepEqual(before.Slots, afterBag.Slots) {
					t.Fatalf("rejected use mutated state: result=%+v level=%d exp=%d error=%v", result, afterGuild.Level, afterGuild.Experience, useErr)
				}
				return
			}
			if useErr != nil || result.RemainingCount != 1 || afterBag.Slots["0:9"].Count != 1 || afterGuild.Experience != tc.wantExp || afterGuild.Level != 3 {
				t.Fatalf("result=%+v level=%d exp=%d stack=%+v error=%v", result, afterGuild.Level, afterGuild.Experience, afterBag.Slots["0:9"], useErr)
			}
		})
	}
}
