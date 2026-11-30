package dnfbridge

import (
	"context"
	"fmt"
	"longheng.io/server/internal/modules/dnf/premium"
	r "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	"testing"
	"time"
)

type wave32Account struct {
	r.AccountRepository
	reads  int
	values map[string]string
}

func (s *wave32Account) Load(context.Context, string) (r.AccountRecord, bool, error) {
	panic("full account Load on narrow caller")
}
func (s *wave32Account) LoadAccountMetadataKeys(_ context.Context, _ string, keys ...string) (map[string]string, bool, error) {
	s.reads++
	return r.SelectAccountMetadataKeys(s.values, keys...), true, nil
}

type wave32Identity struct {
	r.CharacterRepository
	reads int
}

func (s *wave32Identity) Load(context.Context, string) (r.CharacterRecord, bool, error) {
	panic("full character Load on identity caller")
}
func (s *wave32Identity) LoadCharacterIdentity(context.Context, string) (r.CharacterIdentity, bool, error) {
	s.reads++
	return r.CharacterIdentity{CharacterID: "19", AccountID: "owner"}, true, nil
}
func TestWave32WalletAndBlackDiamondUseFreshNarrowReads(t *testing.T) {
	g := memory.NewMemoryGroup()
	a := &wave32Account{AccountRepository: g.Account, values: map[string]string{"account_cera": "12", premium.MetadataKey(premium.TypeBlackDiamond): fmt.Sprint(time.Now().Add(time.Hour).Unix())}}
	c := &wave32Identity{CharacterRepository: g.Character}
	g.Account = a
	g.Character = c
	s := &Service{repositoryProvider: func() (r.Group, bool) { return g, true }}
	if got := s.loadCurrentAccountCera(context.Background(), g); got != 12 {
		t.Fatal(got)
	}
	a.values["account_cera"] = "34"
	if got := s.loadCurrentAccountCera(context.Background(), g); got != 34 {
		t.Fatal(got)
	}
	if !s.partyMemberBlackDiamondActive(context.Background(), 19) || c.reads != 1 || a.reads != 3 {
		t.Fatalf("reads=%d/%d", c.reads, a.reads)
	}
}
