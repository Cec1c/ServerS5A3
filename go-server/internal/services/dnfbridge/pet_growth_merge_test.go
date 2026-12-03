package dnfbridge

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
	dnfpet "longheng.io/server/internal/modules/dnf/pet"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

type bridgeCountingPetUOW struct {
	base    dnfrepo.CharacterPetUnitOfWork
	txCount atomic.Int64
}

func (u *bridgeCountingPetUOW) WithinCharacterPets(
	ctx context.Context,
	characterID string,
	apply func(dnfrepo.InventoryRepository, dnfrepo.EquipmentRepository, dnfrepo.PetRepository) error,
) error {
	u.txCount.Add(1)
	return u.base.WithinCharacterPets(ctx, characterID, apply)
}

func TestAwardCurrentPetRoomClearUsesSingleTransactionWhenSatietyAlsoElapsed(t *testing.T) {
	ctx := context.Background()
	repositories := dnfrepomemory.NewMemoryGroup()
	uow := &bridgeCountingPetUOW{base: repositories.CharacterPets}
	repositories.CharacterPets = uow

	if err := repositories.Pet.Save(ctx, dnfrepo.PetRecord{
		CharacterID: "19",
		EquippedKey: "37",
		Entries: map[string]dnfrepo.PetEntry{
			"37": {
				PetKey:          "37",
				CreatureKey:     37,
				ItemID:          63000,
				SourceListType:  3,
				SourceSlotIndex: 26,
				Satiety:         100,
				SatietyMicros:   100_000_000,
				Level:           1,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repositories.Equipment.Save(ctx, dnfrepo.EquipmentRecord{
		CharacterID: "19",
		Entries: map[string]dnfrepo.EquipmentEntry{
			"26": {SlotIndex: 26, ItemID: 63000, RawEntry: testCurrentEquippedCreatureRaw(26, 63000, 37)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	catalog, err := dnfpet.NewPVFCatalog(bridgePetCatalogFixture())
	if err != nil {
		t.Fatal(err)
	}
	anchor := time.Now().Add(-2 * time.Minute)
	connection := &bufferConn{}
	service := &Service{
		options: options{
			accountID:          "dnf:1",
			gameUpperHeader:    gameUpperHeaderServer16,
			gameUpperBodyCodec: gameUpperBodyCodecPlain,
		},
		petCatalog:         catalog,
		repositoryProvider: func() (dnfrepo.Group, bool) { return repositories, true },
	}
	session := &gameSession{
		conn:                connection,
		connID:              "pet-growth-merge",
		channel:             channelcatalog.Channel{ID: 19},
		selectedCharacterID: 19,
		petGrowth: petGrowthClockState{
			mode:        currentPetGrowthClockDungeon,
			characterID: 19,
			anchor:      anchor,
		},
	}
	runtime := &runtimeDungeonState{
		Dungeon:        worldmap.Dungeon{ID: 1001},
		MazeIndex:      2,
		startedAt:      anchor,
		lifecycleToken: 7,
		fatigueRooms:   map[worldmap.RoomCoordinate]bool{{X: 3, Y: 4}: true},
	}
	scene := worldmap.DungeonRoomScene{Coordinate: worldmap.RoomCoordinate{X: 3, Y: 4}, Cleared: true}

	service.awardCurrentPetRoomClearLocked(session, runtime, scene, "room_clear_merge_test")

	if got := uow.txCount.Load(); got != 1 {
		t.Fatalf("WithinCharacterPets txCount=%d want 1", got)
	}
	petRecord, ok, err := repositories.Pet.Load(ctx, "19")
	if err != nil || !ok {
		t.Fatalf("load pet ok=%t err=%v", ok, err)
	}
	entry := petRecord.Entries["37"]
	if entry.Exp <= 0 {
		t.Fatalf("expected pet exp gain, got %+v", entry)
	}
	if entry.Satiety >= 100 {
		t.Fatalf("expected pet satiety settlement (<100), got %+v", entry)
	}
	if connection.write.Len() == 0 {
		t.Fatalf("expected op102 notification packet to be sent")
	}
}
