package wedding

import (
	"context"
	"errors"
	"testing"
	"time"

	r "longheng.io/server/internal/modules/dnf/repository"
)

func TestEngageReturnsErrCooldownWhenEitherPartyInDivorceCooldown(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cooldownA bool
		cooldownB bool
	}{
		{"actor_in_cooldown", true, false},
		{"partner_in_cooldown", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, now := ownerFixture(t)
			ctx := context.Background()
			if tc.cooldownA {
				a, _, _ := o.Repositories.Character.Load(ctx, "1")
				a.Stats["wedding_v1_cooldown_until"] = now.Add(24 * time.Hour).Unix()
				if err := r.SaveCharacterFields(ctx, o.Repositories.Character, a, r.CharacterFieldWedding); err != nil {
					t.Fatal(err)
				}
			}
			if tc.cooldownB {
				b, _, _ := o.Repositories.Character.Load(ctx, "2")
				b.Stats["wedding_v1_cooldown_until"] = now.Add(24 * time.Hour).Unix()
				if err := r.SaveCharacterFields(ctx, o.Repositories.Character, b, r.CharacterFieldWedding); err != nil {
					t.Fatal(err)
				}
			}
			req := pairRequest(now)
			if _, err := o.Engage(ctx, req); !errors.Is(err, ErrCooldown) {
				t.Fatalf("Engage err=%v, want ErrCooldown", err)
			}
			// Once cooldown expires, engagement succeeds.
			req.Now = now.Add(24*time.Hour + time.Second)
			res, err := o.Engage(ctx, req)
			if err != nil {
				t.Fatalf("Engage after cooldown expired: %v", err)
			}
			x, _ := Read(res.Actor)
			y, _ := Read(res.Partner)
			if x.Phase != Engaged || y.Phase != Engaged {
				t.Fatalf("expected Engaged, got %+v %+v", x, y)
			}
		})
	}
}
