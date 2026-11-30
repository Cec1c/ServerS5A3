package dnfbridge

import (
	"context"
	"errors"
	"longheng.io/server/internal/modules/dnf/raid"
	r "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	"reflect"
	"testing"
	"time"
)

type wave34BridgeMirrorSpy struct {
	r.CharacterRepository
	row                            r.CharacterRecord
	fullLoads, identities, mirrors int
	keys                           []string
	found                          bool
	err                            error
}

func (s *wave34BridgeMirrorSpy) Load(context.Context, string) (r.CharacterRecord, bool, error) {
	s.fullLoads++
	return r.CharacterRecord{}, false, errors.New("unexpected full Character.Load")
}
func (s *wave34BridgeMirrorSpy) LoadCharacterIdentity(context.Context, string) (r.CharacterIdentity, bool, error) {
	s.identities++
	return r.CharacterIdentity{CharacterID: s.row.CharacterID, AccountID: s.row.AccountID}, s.found, s.err
}
func (s *wave34BridgeMirrorSpy) LoadCharacterMirrorStats(_ context.Context, _ string, keys ...string) (r.CharacterMirrorStats, bool, error) {
	s.mirrors++
	s.keys = append([]string(nil), keys...)
	return r.SelectCharacterMirrorStats(s.row, keys...), s.found, s.err
}

func TestWave34Batch3BridgeMirrorCallers(t *testing.T) {
	ctx := context.Background()
	t.Run("broadcast-name-base-only", func(t *testing.T) {
		spy := &wave34BridgeMirrorSpy{row: r.CharacterRecord{CharacterID: "19", Name: "name"}, found: true}
		svc := &Service{repositoryProvider: func() (r.Group, bool) { return r.Group{Character: spy}, true }}
		if got := svc.broadcastNoticeRecipientName(ctx, boundGameSessionCharacter{character: 19}); got != "name" || spy.fullLoads != 0 || spy.mirrors != 1 || len(spy.keys) != 0 {
			t.Fatal(got, spy)
		}
		spy.found = false
		if got := svc.broadcastNoticeRecipientName(ctx, boundGameSessionCharacter{character: 19}); got != "" {
			t.Fatal(got)
		}
	})
	t.Run("raid-cost-identity-and-owner", func(t *testing.T) {
		spy := &wave34BridgeMirrorSpy{row: r.CharacterRecord{CharacterID: "19", AccountID: "a"}, found: true}
		repos := memory.NewMemoryGroup()
		repos.Character = spy
		if err := repos.Inventory.Save(ctx, r.InventoryRecord{CharacterID: "19", Slots: map[string]r.ItemStack{"0:9": {ItemID: 100, Count: 3}}}); err != nil {
			t.Fatal(err)
		}
		svc := &Service{repositoryProvider: func() (r.Group, bool) { return repos, true }}
		session := &gameSession{selectedCharacterID: 19, accountID: "a"}
		got, err := svc.runtimeRaidEntryCostOwnedForSession(session, raid.AdmissionRule{ItemID: 100})
		if err != nil || got != 3 || spy.fullLoads != 0 || spy.identities != 1 {
			t.Fatal(got, err, spy)
		}
		spy.row.AccountID = "other"
		if _, err := svc.runtimeRaidEntryCostOwnedForSession(session, raid.AdmissionRule{ItemID: 100}); err == nil {
			t.Fatal("owner check removed")
		}
	})
	t.Run("trade-gold-and-created-at", func(t *testing.T) {
		f := tradeInvitationFixture(t)
		identity, ok := f.service.boundGameSessionCharacterSnapshot(f.offerer)
		if !ok {
			t.Fatal("binding")
		}
		record, found, err := f.repositories.Character.Load(ctx, "1")
		if err != nil || !found {
			t.Fatal(found, err)
		}
		record.CreatedAt = time.Unix(123456789, 0)
		spy := &wave34BridgeMirrorSpy{row: record, found: true}
		repos := f.repositories
		repos.Character = spy
		f.service.repositoryProvider = func() (r.Group, bool) { return repos, true }
		gold, created, ok := f.service.currentItemTradeInvitationCharacter(ctx, identity)
		if !ok || gold != uint32(record.Stats["gold"]) || created != 123456789 || spy.fullLoads != 0 || spy.mirrors != 1 || !reflect.DeepEqual(spy.keys, []string{"gold"}) {
			t.Fatal(gold, created, ok, spy)
		}
		spy.row.AccountID = "other"
		if _, _, ok := f.service.currentItemTradeInvitationCharacter(ctx, identity); ok {
			t.Fatal("owner check removed")
		}
	})
}
