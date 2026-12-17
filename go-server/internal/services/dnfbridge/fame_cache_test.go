package dnfbridge

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dnfcollectbox "longheng.io/server/internal/modules/dnf/collectbox"
	dnffame "longheng.io/server/internal/modules/dnf/fame"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

type fameSlowEquipment struct {
	repo.EquipmentRepository
	loads   atomic.Int32
	blocked chan struct{}
}

func (e *fameSlowEquipment) Load(ctx context.Context, id string) (repo.EquipmentRecord, bool, error) {
	if e.loads.Add(1) == 3 {
		close(e.blocked)
		<-ctx.Done()
		return repo.EquipmentRecord{}, false, ctx.Err()
	}
	return e.EquipmentRepository.Load(ctx, id)
}

func TestFameStaleHTTPAndCancelledPartialScan(t *testing.T) {
	g := memory.NewMemoryGroup()
	eq := &fameSlowEquipment{EquipmentRepository: g.Equipment, blocked: make(chan struct{})}
	g.Equipment = eq
	s := &Service{repositoryProvider: func() (repo.Group, bool) { return g, true }}
	defer func() { s.stopFameLeaderboardSync(); s.wg.Wait() }()
	var entries []dnffame.LeaderboardEntry
	for i := range 10 {
		id := fmt.Sprint(100 + i)
		if err := g.Character.Save(t.Context(), repo.CharacterRecord{CharacterID: id, AccountID: "a" + id, Name: "user" + id, Job: "0", Level: 90}); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, dnffame.LeaderboardEntry{CharacterID: id, Total: 100 + i})
	}
	old := s.gameplayNow().Add(-time.Hour)
	lb := s.fameLeaderboardStore()
	lb.ReplaceAll(entries, old)
	api := &accountAPIServer{service: s}
	mux := http.NewServeMux()
	api.registerFameRankRoutes(mux)
	// Warm the JSON encoder before timing the handler under -race.
	_ = s.currentFameRules()
	_, _ = json.Marshal(fameRankAPIResponse{Data: &dnffame.LeaderboardPage{}})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/fame/leaderboard", nil)
	start := time.Now()
	mux.ServeHTTP(rec, req)
	elapsed := time.Since(start)
	var reply fameRankAPIResponse
	if elapsed >= 20*time.Millisecond || rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &reply) != nil || reply.Data == nil || len(reply.Data.Items) != 10 {
		t.Fatal(elapsed, rec.Body.String())
	}
	t.Logf("stale 10-row GET %s", elapsed)
	select {
	case <-eq.blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("no refresh")
	}
	done := s.triggerAsyncFameSync(true)
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if s.triggerAsyncFameSync(true) != done {
				t.Error("duplicate scan")
			}
		})
	}
	wg.Wait()
	select {
	case <-done:
		t.Fatal("early completion")
	case <-time.After(210 * time.Millisecond):
	}
	s.stopFameLeaderboardSync()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("refresh leaked")
	}
	if eq.loads.Load() != 3 || lb.Count() != 10 || !old.Equal(lb.LastSyncedAt()) {
		t.Fatal(eq.loads.Load(), lb.Count(), lb.LastSyncedAt())
	}
	if e, _ := lb.Lookup("109"); e.Total != 109 {
		t.Fatal("changed previous score", e)
	}
}

func TestFameSyncLifecycleAndForce(t *testing.T) {
	g := memory.NewMemoryGroup()
	s := &Service{repositoryProvider: func() (repo.Group, bool) { return g, true }}
	for raw, want := range map[string]time.Duration{"": 3 * time.Minute, "bad": 3 * time.Minute, "2s": 30 * time.Second, "2h": 30 * time.Minute, "70s": 70 * time.Second} {
		t.Setenv("DNFBRIDGE_FAME_SYNC_INTERVAL", raw)
		if s.fameSyncInterval() != want {
			t.Fatal(raw, s.fameSyncInterval())
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.startFameLeaderboardSyncLoop(ctx)
	lb := s.fameLeaderboardStore()
	until := time.Now().Add(3 * time.Second)
	for lb.LastSyncedAt().IsZero() && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if lb.LastSyncedAt().IsZero() || s.triggerAsyncFameSync(true) != nil {
		t.Fatal("missing warmup or ignored minimum gap")
	}
	cancel()
	s.stopFameLeaderboardSync()
	s.wg.Wait()
	if s.triggerAsyncFameSync(true) != nil {
		t.Fatal("restarted after stop")
	}
}

func TestFameMySQLBundleEqualsSingleScore(t *testing.T) {
	g := clearSettlementMySQLFixture(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	catalog := &pvfDungeonDropCatalog{source: dungeonAICatalogSource{
		"equipment/test.equ": "[part set index]\n42\n",
	}, itemCache: map[uint32]dungeonDropItemDefinition{}}
	for _, id := range []uint32{10012, 10014, 10015} {
		catalog.itemCache[id] = dungeonDropItemDefinition{ItemID: id, PVFPath: "equipment/test.equ", Rarity: 4, MinimumLevel: 90}
	}
	s := &Service{repositoryProvider: func() (repo.Group, bool) { return g, true }, pvfItemCatalog: catalog}
	raw := make([]byte, currentItemListEntryWireSize)
	raw[0x0a] = 12
	raw[0x57] = 8
	raw[0x13] = 1
	binary.LittleEndian.PutUint32(raw[0x0E:], 800001)
	raw[currentEquipmentVectorOffset] = 1
	binary.LittleEndian.PutUint32(raw[currentEquipmentVectorOffset+1:], 700001)
	var socket [currentAvatarSocketBytes]byte
	socket[0] = 1
	binary.LittleEndian.PutUint32(socket[2:6], 700002)
	medal := make([]byte, currentItemListEntryWireSize)
	medal[0x0a] = 7
	binary.LittleEndian.PutUint16(medal[currentGuardianGemRawSocketOffset:], 10)
	eq := repo.EquipmentRecord{CharacterID: "77", Entries: map[string]repo.EquipmentEntry{
		"0":  {SlotIndex: 0, ItemID: 20000, Extra: map[string]string{"current_exe_equipment_type": "0", "item_kind": "avatar", "avatar_socket_data": encodeHexBytes(socket[:])}},
		"12": {SlotIndex: 12, ItemID: 10012, RawEntry: raw, Extra: map[string]string{"current_exe_equipment_type": "12", "byte_57": "8", "byte_13": "1", "enchant_card_id": "800001"}},
		"14": {SlotIndex: 14, ItemID: 10014, Extra: map[string]string{"current_exe_equipment_type": "14"}},
		"15": {SlotIndex: 15, ItemID: 10015, Extra: map[string]string{"current_exe_equipment_type": "15"}},
		"16": {SlotIndex: 16, ItemID: 10016, ExpireAt: now, Extra: map[string]string{"current_exe_equipment_type": "16"}},
		"32": {SlotIndex: 32, ItemID: 30032, RawEntry: medal, Extra: map[string]string{"current_exe_equipment_type": "32"}},
	}}
	if err := g.Equipment.Save(ctx, eq); err != nil {
		t.Fatal(err)
	}
	pet := repo.PetRecord{CharacterID: "77", EquippedKey: "pet", Entries: map[string]repo.PetEntry{"pet": {PetKey: "pet", ItemID: 40001, Level: 50, Extra: map[string]string{"pet_enchant_card_item_id": "800003", "pet_enchant_upgrade_count": "2"}, AppliedClearTokens: map[string]bool{"done": true}, AppliedClearTokenOrder: []string{"done"}}}, Artifacts: map[string]repo.ItemStack{"red": {ItemID: 41001, Count: 1}, "blue": {ItemID: 41002, Count: 1, ExpireAt: now}}}
	if err := g.Pet.Save(ctx, pet); err != nil {
		t.Fatal(err)
	}
	inv := repo.InventoryRecord{CharacterID: "77", Slots: map[string]repo.ItemStack{dnfcollectbox.RegisteredSlotKey(5, 0): {ItemID: 90001, Count: 1}, "1:2": {ItemID: 90003, Count: 1}}, Warehouse: map[string]repo.ItemStack{dnfcollectbox.RegisteredSlotKey(5, 1): {ItemID: 99999, Count: 1}}}
	if err := g.Inventory.Save(ctx, inv); err != nil {
		t.Fatal(err)
	}
	batch, err := g.Character.(repo.FameInputsBatchReader).LoadFameInputsBatch(ctx, []string{"77", "78"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"77", "78"} {
		eq, _, err := g.Equipment.Load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		single := s.buildCharacterFameInput(ctx, id, eq, now)
		b := batch[id]
		projected := s.buildCharacterFameInputFromBundle(catalog, b.Equipment, b.EquippedPet, b.PetArtifacts, b.CollectBoxSlots, now)
		rules := s.currentFameRules()
		want, got := dnffame.Calculate(single, rules), dnffame.Calculate(projected, rules)
		if got != want {
			t.Fatalf("projection %+v single %+v", got, want)
		}
		if id == "77" {
			if len(projected.Equipment) != 3 || projected.Equipment[0].PartSetID != 42 || !projected.Pet.Equipped || projected.Pet.EnchantUpgrade != 2 || len(projected.Pet.Artifacts) != 1 || len(projected.CollectBoxes) != 1 || !projected.Medal.Equipped {
				t.Fatalf("fixture %+v", projected)
			}
			for i, score := range got.Categories() {
				if score == 0 {
					t.Fatalf("category %d has no coverage: %+v", i, got)
				}
			}
			t.Logf("single = batch %+v", got)
		}
	}
}
