package dnfbridge

import (
	"context"
	r "longheng.io/server/internal/modules/dnf/repository"
	"reflect"
	"testing"
)

type wave33bInventory struct {
	r.InventoryRepository
	keys []string
}

func (s *wave33bInventory) LoadInventorySlotKeys(_ context.Context, id string, keys, warehouse []string) (r.InventorySlotKeys, bool, error) {
	s.keys = append([]string(nil), keys...)
	return r.InventorySlotKeys{CharacterID: id, Slots: map[string]r.ItemStack{"0:2": {ItemID: 1, Count: 1}}}, true, nil
}

type wave33bAccount struct {
	r.AccountRepository
	keys []string
}

func (s *wave33bAccount) LoadAccountMetadataKeys(_ context.Context, _ string, keys ...string) (map[string]string, bool, error) {
	s.keys = append([]string(nil), keys...)
	return map[string]string{r.AccountStoryDigestViewedLevelMetadataKey: "50"}, true, nil
}
func (s *wave33bAccount) LoadAccountMetadataOwner(_ context.Context, _ string, keys ...string) (r.AccountMetadataOwner, bool, error) {
	s.keys = append([]string(nil), keys...)
	return r.AccountMetadataOwner{AccountID: "actual-owner", Metadata: map[string]string{"k": "v"}}, true, nil
}
func TestWave33Batch2NarrowReads(t *testing.T) {
	ctx := context.Background()
	bag := &wave33bInventory{}
	s := &Service{}
	handled, err := s.tryCurrentGoldenWax(ctx, &gameSession{selectedCharacterID: 77}, currentResetItemAttrRequest{MaterialSlot: 2}, nil, r.Group{Inventory: bag})
	if err != nil || handled || !reflect.DeepEqual(bag.keys, []string{"0:2"}) {
		t.Fatal(handled, err, bag.keys)
	}
	account := &wave33bAccount{}
	record, found, err := loadReadOnlyAccountMetadata(ctx, account, "requested", r.AccountStoryDigestViewedLevelMetadataKey)
	if err != nil || !found || r.AccountStoryDigestViewedLevel(record) != 50 || !reflect.DeepEqual(account.keys, []string{r.AccountStoryDigestViewedLevelMetadataKey}) {
		t.Fatal(record, err)
	}
	record, found, err = loadReadOnlyOwnedAccountMetadata(ctx, account, "requested", "k")
	if err != nil || !found || record.AccountID != "actual-owner" {
		t.Fatal("owner synthesized", record, err)
	}
	quest := &wave32bQuestReader{}
	_, _, err = s.townAreaQuestRequirement(ctx, r.Group{Quest: quest}, "c", []int64{1})
	if err != nil || !reflect.DeepEqual(quest.ids, []int64{1}) {
		t.Fatal(err, quest.ids)
	}
	character := &wave32bCharacterReader{}
	identity, found, err := r.LoadCharacterIdentity(ctx, character, "c")
	if err != nil || !found || identity.AccountID != "a" || character.calls != 1 {
		t.Fatal(identity, err)
	}
}

type wave33bFullAccount struct{ r.AccountRepository }

func (*wave33bFullAccount) Load(context.Context, string) (r.AccountRecord, bool, error) {
	return r.AccountRecord{AccountID: "actual-owner", Metadata: map[string]string{"k": "v", "unrequested": "keep"}}, true, nil
}
func TestWave33Batch2OwnedFallbackKeepsActualIdentity(t *testing.T) {
	record, found, err := loadReadOnlyOwnedAccountMetadata(nil, &wave33bFullAccount{}, "requested", "k")
	if err != nil || !found || record.AccountID != "actual-owner" || len(record.Metadata) != 1 {
		t.Fatal(record, found, err)
	}
}

func TestWave33Batch2MemoAccountOwnerPassthrough(t *testing.T) {
	inner := &wave33bAccount{}
	memo := &repositoryMemo{}
	store := memoAccountRepository{memo: memo, inner: inner}
	got, found, err := store.LoadAccountMetadataOwner(context.Background(), "requested", "k")
	if err != nil || !found || got.AccountID != "actual-owner" || got.Metadata["k"] != "v" || !reflect.DeepEqual(inner.keys, []string{"k"}) {
		t.Fatal(got, found, err, inner.keys)
	}
	inner.keys = nil
	memo.account = map[string]memoAccountEntry{
		"requested": {record: r.AccountRecord{AccountID: "cached-owner", Metadata: map[string]string{"k": "cached", "extra": "skip"}}, found: true},
	}
	got, found, err = store.LoadAccountMetadataOwner(context.Background(), "requested", "k")
	if err != nil || !found || got.AccountID != "cached-owner" || len(got.Metadata) != 1 || got.Metadata["k"] != "cached" || len(inner.keys) != 0 {
		t.Fatal(got, found, err, inner.keys)
	}
	got.Metadata["k"] = "mutated"
	if memo.account["requested"].record.Metadata["k"] != "cached" {
		t.Fatal("memo metadata aliased")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := store.LoadAccountMetadataOwner(ctx, "requested", "k"); err != context.Canceled {
		t.Fatal(err)
	}
}
