package memory

import (
	"context"
	"errors"
	"testing"

	"longheng.io/server/internal/modules/dnf/repository"
)

func TestCharacterIdentityAmbiguityDoesNotChangeNameExistenceLookup(t *testing.T) {
	ctx := context.Background()
	g := NewMemoryGroup()
	for _, r := range []repository.CharacterRecord{{CharacterID: "1", AccountID: "a", Name: "Receiver"}, {CharacterID: "2", AccountID: "b", Name: "RECEIVER"}} {
		if err := g.Character.Save(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	reader := g.Character.(repository.CharacterIdentityByNameReader)
	if _, _, found, err := reader.FindIdentityByName(ctx, " receiver "); found || !errors.Is(err, repository.ErrCharacterNameAmbiguous) {
		t.Fatalf("ambiguous=%t %v", found, err)
	}
	if _, found, err := g.Character.FindIDByName(ctx, "receiver"); found || err != nil {
		t.Fatalf("ordinary lookup lost exact matching: %t %v", found, err)
	}
	if id, found, err := g.Character.FindIDByName(ctx, "Receiver"); !found || id != "1" || err != nil {
		t.Fatalf("existence=%q %t %v", id, found, err)
	}
	r, _, _ := g.Character.Load(ctx, "2")
	r.Stats = map[string]int64{"delete_flag": 1}
	if err := g.Character.Save(ctx, r); err != nil {
		t.Fatal(err)
	}
	if id, account, found, err := reader.FindIdentityByName(ctx, "receiver"); id != "1" || account != "a" || !found || err != nil {
		t.Fatalf("active=%q %q %t %v", id, account, found, err)
	}
}

type characterWithoutIdentity struct{ repository.CharacterRepository }

type identityRedisForbidden struct{ t *testing.T }

func (r identityRedisForbidden) Do(context.Context, string, ...any) (any, error) {
	r.t.Fatal("unique identity lookup accessed Redis")
	return nil, nil
}

func TestCachedCharacterPreservesUniqueIdentityWithoutRedis(t *testing.T) {
	ctx := context.Background()
	g := NewMemoryGroup()
	if err := g.Character.Save(ctx, repository.CharacterRecord{CharacterID: "88", AccountID: "a", Name: "receiver"}); err != nil {
		t.Fatal(err)
	}
	cached := repository.NewRedisCachedCharacterRepository(g.Character, identityRedisForbidden{t}, repository.RedisCacheOptions{}).(repository.CharacterIdentityByNameReader)
	if id, account, found, err := cached.FindIdentityByName(ctx, " receiver "); id != "88" || account != "a" || !found || err != nil {
		t.Fatalf("identity=%q %q %t %v", id, account, found, err)
	}
	if err := g.Character.Save(ctx, repository.CharacterRecord{CharacterID: "99", AccountID: "b", Name: "RECEIVER"}); err != nil {
		t.Fatal(err)
	}
	if _, _, found, err := cached.FindIdentityByName(ctx, "receiver"); found || !errors.Is(err, repository.ErrCharacterNameAmbiguous) {
		t.Fatalf("ambiguous=%t %v", found, err)
	}
	for _, backing := range []repository.CharacterRepository{nil, characterWithoutIdentity{g.Character}} {
		reader := repository.NewRedisCachedCharacterRepository(backing, nil, repository.RedisCacheOptions{}).(repository.CharacterIdentityByNameReader)
		if _, _, found, err := reader.FindIdentityByName(ctx, "receiver"); found || !errors.Is(err, repository.ErrCharacterIdentityUnavailable) {
			t.Fatalf("missing capability=%t %v", found, err)
		}
	}
}
