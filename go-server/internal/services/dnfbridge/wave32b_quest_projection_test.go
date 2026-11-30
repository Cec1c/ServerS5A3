package dnfbridge

import (
	"context"
	r "longheng.io/server/internal/modules/dnf/repository"
	"reflect"
	"testing"
)

type wave32bQuestReader struct {
	r.QuestRepository
	ids []int64
}

func (s *wave32bQuestReader) LoadQuestStatesByIDs(_ context.Context, id string, ids ...int64) (r.QuestStateHeaders, bool, error) {
	s.ids = append([]int64(nil), ids...)
	return r.QuestStateHeaders{CharacterID: id, States: map[int64]r.QuestState{1: {Status: "active"}}, Progress: map[int64]r.QuestState{1: {Status: "complete"}, 2: {Status: "complete"}}}, true, nil
}
func TestWave32BTownUsesHeadersAndPreservesPrecedence(t *testing.T) {
	reader := &wave32bQuestReader{}
	s := &Service{}
	ok, missing, err := s.townAreaQuestRequirement(context.Background(), r.Group{Quest: reader}, "c", []int64{2, 1})
	if err != nil || ok || missing != 1 || !reflect.DeepEqual(reader.ids, []int64{2, 1}) {
		t.Fatal(ok, missing, err, reader.ids)
	}
}
