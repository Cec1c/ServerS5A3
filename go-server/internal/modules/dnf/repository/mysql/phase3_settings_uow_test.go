package mysql

import (
	"context"
	"database/sql"
	"errors"
	r "longheng.io/server/internal/modules/dnf/repository"
	"strings"
	"testing"
	"time"
)

func TestPhase3SettingsUOWCache(t *testing.T) {
	for _, kind := range []string{"raid"} {
		t.Run(kind, func(t *testing.T) {
			state := &phase2SettingsCacheDriverState{settingExists: true, settingValues: map[string]string{"state": "old"}, updatedAt: time.Now()}
			db := openPhase2SettingsCacheTestDB(t, state)
			router := mysqlRouter{db: SQLDBAdapter{DB: db}, readDBs: []string{"dnf_local"}, writeDBs: []string{"dnf_local"}, tablePrefix: "dnf", now: time.Now}
			ctx := context.Background()
			scope := r.GuildRegistryScope
			run := func(f func(r.SettingsRepository) error) error {
				u := &mysqlCharacterTradeUnitOfWork{router: router}
				return u.WithinRaidEntryAssets(ctx, []string{"42"}, scope, func(_ r.CharacterRepository, _ r.InventoryRepository, s r.SettingsRepository) error { return f(s) })
			}

			count := func() int {
				state.mu.Lock()
				defer state.mu.Unlock()
				n := 0
				for _, q := range state.queries {
					if strings.Contains(q, "SELECT entry_key, entry_value") {
						n++
					}
				}
				return n
			}
			var escaped r.SettingsRepository
			err := run(func(s r.SettingsRepository) error {
				escaped = s
				a, ok, e := s.Load(ctx, scope)
				if e != nil || !ok {
					t.Fatal(e, ok)
				}
				n := count()
				a.Values["state"] = "mutated"
				b, _, e := s.Load(ctx, scope)
				if e != nil || b.Values["state"] != "old" || count() != n {
					t.Fatalf("repeat load cache/ownership failed: reads %d -> %d, %v", n, count(), e)
				}
				b.Values["state"] = "new"
				if e = s.Save(ctx, b); e != nil {
					return e
				}
				c, _, e := s.Load(ctx, scope)
				if e != nil || c.Values["state"] != "new" || count() != n+1 {
					t.Fatal("save failed to invalidate", c, e)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, e := escaped.Load(ctx, scope); !errors.Is(e, sql.ErrTxDone) {
				t.Fatalf("escaped transaction served cached data: %v", e)
			}
			state.mu.Lock()
			state.settingValues["state"] = "external"
			state.mu.Unlock()
			if e := run(func(s r.SettingsRepository) error {
				x, _, e := s.Load(ctx, scope)
				if x.Values["state"] != "external" {
					t.Fatal("cache leaked between transactions")
				}
				return e
			}); e != nil {
				t.Fatal(e)
			}
		})
	}
}
