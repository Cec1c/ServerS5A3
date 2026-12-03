package pet

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
)

type countingPetUOW struct {
	base          dnfrepo.CharacterPetUnitOfWork
	txCount       atomic.Int64
	fullEquipLoad atomic.Int64
	slotEquipLoad atomic.Int64
	lastSlot      atomic.Int32
}

func (u *countingPetUOW) WithinCharacterPets(
	ctx context.Context,
	characterID string,
	apply func(dnfrepo.InventoryRepository, dnfrepo.EquipmentRepository, dnfrepo.PetRepository) error,
) error {
	u.txCount.Add(1)
	return u.base.WithinCharacterPets(ctx, characterID, func(
		inventory dnfrepo.InventoryRepository,
		equipment dnfrepo.EquipmentRepository,
		pets dnfrepo.PetRepository,
	) error {
		return apply(inventory, &countingEquipmentSlotRepo{
			EquipmentRepository: equipment,
			uow:                 u,
		}, pets)
	})
}

type countingEquipmentSlotRepo struct {
	dnfrepo.EquipmentRepository
	uow *countingPetUOW
}

var _ dnfrepo.EquipmentSlotLockedReader = (*countingEquipmentSlotRepo)(nil)

func (r *countingEquipmentSlotRepo) Load(ctx context.Context, characterID string) (dnfrepo.EquipmentRecord, bool, error) {
	r.uow.fullEquipLoad.Add(1)
	return r.EquipmentRepository.Load(ctx, characterID)
}

func (r *countingEquipmentSlotRepo) LoadEquipmentSlot(ctx context.Context, characterID string, slotIndex int) (dnfrepo.EquipmentRecord, bool, error) {
	r.uow.slotEquipLoad.Add(1)
	r.uow.lastSlot.Store(int32(slotIndex))
	rec, ok, err := r.EquipmentRepository.Load(ctx, characterID)
	if err != nil || !ok {
		return rec, ok, err
	}
	filtered := dnfrepo.EquipmentRecord{
		CharacterID: rec.CharacterID,
		Entries:     map[string]dnfrepo.EquipmentEntry{},
	}
	for k, e := range rec.Entries {
		if int(e.SlotIndex) == slotIndex {
			filtered.Entries[k] = e
		}
	}
	return filtered, true, nil
}

func TestApplyDungeonRoomClearMergesSatietyAndExpIntoSingleTxWithNarrowSlotRead(t *testing.T) {
	ctx := context.Background()
	catalog := newPetGrowthTestCatalog(t, false)

	// Legacy two-transaction path
	legacyRepos := dnfrepomemory.NewMemoryGroup()
	legacyUOW := &countingPetUOW{base: legacyRepos.CharacterPets}
	legacyRepos.CharacterPets = legacyUOW
	legacyOwner := newGrowthTestOwner(t, legacyRepos)
	seedGrowthTestCreature(t, ctx, legacyRepos, 77, 37, 10, 1, 0, 100)

	// Merged single-transaction path
	mergedRepos := dnfrepomemory.NewMemoryGroup()
	mergedUOW := &countingPetUOW{base: mergedRepos.CharacterPets}
	mergedRepos.CharacterPets = mergedUOW
	mergedOwner := newGrowthTestOwner(t, mergedRepos)
	seedGrowthTestCreature(t, ctx, mergedRepos, 77, 37, 10, 1, 0, 100)

	// Add extra unrelated worn equipment slots to both repos to confirm narrow slot-26 load works cleanly.
	for _, repos := range []dnfrepo.Group{legacyRepos, mergedRepos} {
		eq, _, err := repos.Equipment.Load(ctx, "77")
		if err != nil {
			t.Fatal(err)
		}
		for slot := int16(0); slot < 20; slot++ {
			eq.Entries[uint32ID(uint32(slot))] = dnfrepo.EquipmentEntry{
				SlotIndex: slot,
				ItemID:    10000 + int64(slot),
				Extra:     map[string]string{"tag": "unrelated"},
			}
		}
		if err := repos.Equipment.Save(ctx, eq); err != nil {
			t.Fatal(err)
		}
	}

	elapsed := 2 * time.Minute
	legacySatiety, err := legacyOwner.ApplyDungeonElapsedWithCatalog(ctx, PetElapsedCommand{
		SelectedCharacterID: 77,
		Elapsed:             elapsed,
	}, catalog)
	if err != nil {
		t.Fatal(err)
	}
	legacyClear, err := legacyOwner.ApplyDungeonClear(ctx, DungeonClearGrowthCommand{
		SelectedCharacterID: 77,
		ClearToken:          "run-77-room-1",
		ConsumedFatigue:     1,
	})
	if err != nil {
		t.Fatal(err)
	}

	merged, err := mergedOwner.ApplyDungeonRoomClearWithCatalog(ctx, DungeonRoomClearCommand{
		SelectedCharacterID: 77,
		ClearToken:          "run-77-room-1",
		ConsumedFatigue:     1,
		SettleElapsed:       true,
		Elapsed:             elapsed,
		DungeonMode:         true,
	}, catalog)
	if err != nil {
		t.Fatal(err)
	}

	if legacyUOW.txCount.Load() != 2 {
		t.Fatalf("legacy txCount=%d want 2", legacyUOW.txCount.Load())
	}
	if mergedUOW.txCount.Load() != 1 {
		t.Fatalf("merged txCount=%d want 1", mergedUOW.txCount.Load())
	}
	if mergedUOW.fullEquipLoad.Load() != 0 {
		t.Fatalf("merged fullEquipLoad=%d want 0", mergedUOW.fullEquipLoad.Load())
	}
	if mergedUOW.slotEquipLoad.Load() != 1 || mergedUOW.lastSlot.Load() != int32(equippedCreatureSlot) {
		t.Fatalf("merged slotEquipLoad=%d lastSlot=%d want 1 and %d",
			mergedUOW.slotEquipLoad.Load(), mergedUOW.lastSlot.Load(), equippedCreatureSlot)
	}

	if !merged.SatietySettled || merged.Satiety.Changed != legacySatiety.Changed ||
		merged.Satiety.SatietyDelta != legacySatiety.SatietyDelta ||
		merged.Satiety.After != legacySatiety.After {
		t.Fatalf("satiety mismatch:\nmerged=%+v\nlegacy=%+v", merged.Satiety, legacySatiety)
	}
	if merged.Clear.Changed != legacyClear.Changed ||
		merged.Clear.Replayed != legacyClear.Replayed ||
		merged.Clear.ExperienceGained != legacyClear.ExperienceGained ||
		merged.Clear.After != legacyClear.After {
		t.Fatalf("clear mismatch:\nmerged=%+v\nlegacy=%+v", merged.Clear, legacyClear)
	}

	legacyPet, _, err := legacyRepos.Pet.Load(ctx, "77")
	if err != nil {
		t.Fatal(err)
	}
	mergedPet, _, err := mergedRepos.Pet.Load(ctx, "77")
	if err != nil {
		t.Fatal(err)
	}
	legacyPet.UpdatedAt = time.Time{}
	mergedPet.UpdatedAt = time.Time{}
	if !reflect.DeepEqual(mergedPet, legacyPet) {
		t.Fatalf("persisted pet mismatch:\nmerged=%+v\nlegacy=%+v", mergedPet, legacyPet)
	}

	// Replaying the same clear token still settles elapsed satiety cleanly without re-granting exp.
	replay, err := mergedOwner.ApplyDungeonRoomClearWithCatalog(ctx, DungeonRoomClearCommand{
		SelectedCharacterID: 77,
		ClearToken:          "run-77-room-1",
		ConsumedFatigue:     1,
		SettleElapsed:       true,
		Elapsed:             time.Minute,
		DungeonMode:         true,
	}, catalog)
	if err != nil {
		t.Fatal(err)
	}
	if !replay.Clear.Replayed || replay.Clear.Changed || !replay.SatietySettled || !replay.Satiety.Changed {
		t.Fatalf("replay unexpected: %+v", replay)
	}
	if mergedUOW.txCount.Load() != 2 {
		t.Fatalf("replay should use exactly 1 additional tx, total=%d", mergedUOW.txCount.Load())
	}
}
