package repository

import (
	"context"
	"errors"
	"testing"
)

type wave32bBag struct {
	InventoryRepository
	record InventoryRecord
	err    error
	calls  int
}

func (s *wave32bBag) Load(context.Context, string) (InventoryRecord, bool, error) {
	s.calls++
	return s.record, true, s.err
}

type wave32bQuest struct {
	QuestRepository
	record QuestRecord
	err    error
}

func (s *wave32bQuest) Load(context.Context, string) (QuestRecord, bool, error) {
	return s.record, true, s.err
}
func TestWave32BFallbackOwnershipAndErrors(t *testing.T) {
	bag := &wave32bBag{record: InventoryRecord{CharacterID: "c", Slots: map[string]ItemStack{"x": {ItemID: 1, RawEntry: []byte{7}, Extra: map[string]string{"k": "v"}}, "other": {ItemID: 9}}}}
	got, found, err := LoadInventorySlotKeys(nil, bag, "c", []string{"x", "missing"}, nil)
	if err != nil || !found || len(got.Slots) != 1 {
		t.Fatal(got, err)
	}
	stack := got.Slots["x"]
	stack.RawEntry[0] = 9
	stack.Extra["k"] = "bad"
	if bag.record.Slots["x"].RawEntry[0] != 7 || bag.record.Slots["x"].Extra["k"] != "v" {
		t.Fatal("aliases full record")
	}
	q := &wave32bQuest{record: QuestRecord{CharacterID: "c", States: map[int64]QuestState{1: {Status: "active", Extra: map[string]string{"k": "v"}}, 2: {Status: "complete"}}, Progress: map[int64]QuestState{1: {Status: "complete"}}}}
	headers, found, err := LoadQuestStatesByIDs(nil, q, "c", 1)
	if err != nil || !found || len(headers.States) != 1 || headers.States[1].Extra != nil || headers.Progress[1].Status != "complete" || q.record.States[1].Extra["k"] != "v" {
		t.Fatal(headers, err)
	}
	failure := errors.New("load failure")
	bag.err = failure
	q.err = failure
	if _, found, err := LoadInventorySlotKeys(nil, bag, "c", nil, nil); err != failure || found {
		t.Fatal("bag error")
	}
	if _, found, err := LoadQuestStatesByIDs(nil, q, "c"); err != failure || found {
		t.Fatal("quest error")
	}
}
