package dnfbridge

import (
	"context"
	"fmt"
	r "longheng.io/server/internal/modules/dnf/repository"
	"reflect"
	"testing"
)

type wave33EquipmentReader struct {
	r.EquipmentRepository
	calls  int
	keys   []string
	slots  []int
	record r.EquipmentRecord
}

func (s *wave33EquipmentReader) LoadEquipmentEntrySubset(_ context.Context, _ string, keys []string, slots []int) (r.EquipmentEntrySubset, bool, error) {
	s.calls++
	s.keys = append([]string(nil), keys...)
	s.slots = append([]int(nil), slots...)
	return r.SelectEquipmentEntrySubset(s.record, keys, slots), true, nil
}
func wave33EquipmentRecord() r.EquipmentRecord {
	return r.EquipmentRecord{CharacterID: "77", Entries: map[string]r.EquipmentEntry{"30": {SlotIndex: 30, ItemID: 123, RawEntry: []byte{1, 2}, Extra: map[string]string{"k": "v"}}, "noncanonical": {SlotIndex: 26, ItemID: 456, RawEntry: testCurrentEquippedCreatureRaw(26, 456, 37)}}}
}
func TestWave33EquipmentMemoHitMissAndIsolation(t *testing.T) {
	inner := &wave33EquipmentReader{record: wave33EquipmentRecord()}
	memo := &repositoryMemo{}
	store := memoEquipmentRepository{memo: memo, inner: inner}
	got, found, err := store.LoadEquipmentEntrySubset(nil, "77", []string{"30"}, nil)
	if err != nil || !found || len(got.Entries) != 1 || inner.calls != 1 || memo.equipment != nil {
		t.Fatal(got, err, inner.calls)
	}
	memo.equipment = map[string]memoEquipmentEntry{"77": {record: inner.record, found: true}}
	got, _, err = store.LoadEquipmentEntrySubset(nil, "77", nil, []int{26})
	if err != nil || len(got.Entries) != 1 || inner.calls != 1 {
		t.Fatal(got, err)
	}
	got.Entries["noncanonical"].RawEntry[0] = 99
	if inner.record.Entries["noncanonical"].RawEntry[0] == 99 {
		t.Fatal("memo aliases")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := store.LoadEquipmentEntrySubset(ctx, "77", nil, nil); err != context.Canceled {
		t.Fatal(err)
	}
	memo.invalidate()
	_, _, _ = store.LoadEquipmentEntrySubset(nil, "77", nil, []int{26})
	if inner.calls != 2 {
		t.Fatal("invalidation")
	}
}
func TestWave33NameTagAndCreatureCallersUseSubset(t *testing.T) {
	inner := &wave33EquipmentReader{record: wave33EquipmentRecord()}
	repos := r.Group{Equipment: inner}
	s := &Service{repositoryProvider: func() (r.Group, bool) { return repos, true }}
	session := &gameSession{selectedCharacterID: 77}
	item, _, found, err := s.loadCurrentSelectedActorNameTagState(context.Background(), session, 77)
	if err != nil || !found || item != 123 || !reflect.DeepEqual(inner.keys, []string{"30"}) {
		t.Fatal(item, found, err, inner.keys)
	}
	creature, err := s.currentEquippedCreatureForCharacterWithError(context.Background(), "77")
	if err != nil || !creature.valid() || creature.itemID != 456 || !reflect.DeepEqual(inner.slots, []int{26}) {
		t.Fatal(creature, err, inner.slots)
	}
}
func BenchmarkWave33MemoEquipment(b *testing.B) {
	for _, hit := range []bool{false, true} {
		b.Run(fmt.Sprint(hit), func(b *testing.B) {
			inner := &wave33EquipmentReader{record: wave33EquipmentRecord()}
			memo := &repositoryMemo{}
			if hit {
				memo.equipment = map[string]memoEquipmentEntry{"77": {record: inner.record, found: true}}
			}
			store := memoEquipmentRepository{memo: memo, inner: inner}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, _, _ = store.LoadEquipmentEntrySubset(context.Background(), "77", []string{"30"}, nil)
			}
		})
	}
}
