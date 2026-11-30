package dnfbridge

import (
	"context"
	"errors"
	"testing"

	r "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

type wave3AppearanceRepository struct {
	r.CharacterRepository
	full, narrow int
	stats        map[string]int64
	err          error
}

func (s *wave3AppearanceRepository) Load(ctx context.Context, id string) (r.CharacterRecord, bool, error) {
	s.full++
	return r.CharacterRecord{CharacterID: id, Stats: s.stats}, true, s.err
}
func (s *wave3AppearanceRepository) LoadCharacterAppearanceStats(context.Context, string) (map[string]int64, bool, error) {
	s.narrow++
	return s.stats, true, s.err
}

func TestWave3ActorAppearanceUsesFreshNarrowRead(t *testing.T) {
	repos := memory.NewMemoryGroup()
	ch := &wave3AppearanceRepository{CharacterRepository: repos.Character, stats: map[string]int64{"name_tag_item_id": 9001}}
	repos.Character = ch
	if err := repos.Equipment.Save(context.Background(), r.EquipmentRecord{CharacterID: "19"}); err != nil {
		t.Fatal(err)
	}
	s := &Service{repositoryProvider: func() (r.Group, bool) { return repos, true }}
	session := &gameSession{selectedCharacterID: 19}
	for _, id := range []int64{9001, 9002} {
		ch.stats["name_tag_item_id"] = id
		rows, _, found, err := s.loadCurrentSelectedActorMode0AppearanceSummary(context.Background(), session, 19)
		if err != nil || !found || len(rows) != currentActorMode0AppearanceSlotCount+1 || rows[len(rows)-1].ItemIDOrIcon != id {
			t.Fatalf("rows=%v found=%v err=%v", rows, found, err)
		}
	}
	if ch.full != 0 || ch.narrow != 2 {
		t.Fatalf("full=%d narrow=%d", ch.full, ch.narrow)
	}
	ch.err = errors.New("database failure")
	rows, _, found, err := s.loadCurrentSelectedActorMode0AppearanceSummary(context.Background(), session, 19)
	if err != nil || !found || len(rows) != currentActorMode0AppearanceSlotCount {
		t.Fatalf("best-effort changed: rows=%d found=%v err=%v", len(rows), found, err)
	}
}
