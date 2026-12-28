package dnfbridge

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"testing"

	dnfexpertjob "longheng.io/server/internal/modules/dnf/expertjob"
	r "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestRealPVFGroupDisjointerTiers(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("real PVF required")
	}
	source, err := platformpvf.LoadArchive(platformpvf.Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	jobs, err := dnfexpertjob.Load(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	items, err := newPVFDungeonDropCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	config, _ := jobs.Disjointer()
	town, err := items.currentDisjointPVFConfig()
	if err != nil {
		t.Fatal(err)
	}
	// The previous legendary sample is now explicitly non-disjointable.
	forbidden, err := jobs.Equipment(101000718)
	if err != nil || !forbidden.DisjointForbidden {
		t.Fatalf("legendary prohibition: %+v %v", forbidden, err)
	}
	testGroupDisjointerMonteCarlo(t, jobs, town)
	for _, sample := range []struct {
		item, core, soul int64
		amp              byte
		chronicle        bool
	}{
		{101000723, 0, 10100115, 0, false}, {101000722, 0, 10100116, 0, false},
		{101000721, 3166, 10099773, 0, false}, {101000724, 3167, 10099774, 0, false},
		{101000720, 0, 10158124, 0, false}, {500072, 3300, 0, 0, false},
		{101000719, 3332, 10099775, 0, false}, {100050746, 3332, 0, 0, false},
		{101000721, 0, 10099773, 128, false}, {101000721, 0, 10099773, 3, false},
		{101000724, 10099777, 10099774, 131, true}, {101000724, 10099777, 10099774, 4, true},
		{101000720, 0, 10158124, 1, false}, {500072, 3300, 0, 2, false}, {101000719, 3332, 10099775, 128, false},
	} {
		eq, err := jobs.Equipment(sample.item)
		if err != nil {
			t.Fatal(err)
		}
		sysClear := math.Max(1, math.Floor(float64(eq.SellGold)*town.CubeMultipliers[eq.Rarity]/town.CubeBase))
		def, err := items.ResolveItem(uint32(sample.item))
		if err != nil {
			t.Fatal(err)
		}
		doc, err := parseDungeonCardPVFDocument(source, def.PVFPath)
		if err != nil {
			t.Fatal(err)
		}
		piece, err := items.currentDisjointEpicPieceID(def, doc)
		if err != nil {
			t.Fatal(err)
		}
		for grade := 1; grade <= 11; grade++ {
			base := sysClear * float64(88+3*grade) / 100
			for _, self := range []bool{false, true} {
				for _, batch := range []bool{false, true} {
					t.Run(fmt.Sprintf("item%d/amp%d/grade%d/self%t/batch%t", sample.item, sample.amp, grade, self, batch), func(t *testing.T) {
						g := memory.NewMemoryGroup()
						repair, ok := config.RepairRule(grade)
						if !ok {
							t.Fatal("missing repair grade")
						}
						for _, id := range []string{"19", "20"} {
							if err := g.Account.Save(ctx, r.AccountRecord{AccountID: "account-" + id, Metadata: map[string]string{}}); err != nil {
								t.Fatal(err)
							}
							if err := g.Character.Save(ctx, r.CharacterRecord{CharacterID: id, AccountID: "account-" + id, Level: 90, Stats: map[string]int64{"gold": 10000, "expert_job_type": 3, "expert_job_exp": 1200, currentExpertJobMachineGradeStat: int64(grade), currentExpertJobMachineEnduranceStat: repair.MaxEndurance}}); err != nil {
								t.Fatal(err)
							}
							bag := map[string]r.ItemStack{}
							if id == "19" {
								bag["0:10"] = r.ItemStack{ItemID: sample.item, Count: 1}
								second := r.ItemStack{ItemID: sample.item, Count: 1}
								if sample.amp != 0 {
									second.RawEntry = make([]byte, 20)
									second.RawEntry[19], second.RawEntry[10] = sample.amp, 0x49
									if sample.chronicle {
										second.Extra = map[string]string{"chronicle_option_count": "1"}
									}
									if grade >= 4 {
										bag["0:10"] = second
									}
								}
								bag["0:11"] = second
							}
							if err := g.Inventory.Save(ctx, r.InventoryRecord{CharacterID: id, Slots: bag}); err != nil {
								t.Fatal(err)
							}
							if err := g.AccountInventory.Save(ctx, r.AccountInventoryRecord{AccountID: "account-" + id, Slots: map[string]r.ItemStack{}}); err != nil {
								t.Fatal(err)
							}
						}
						owner := uint16(20)
						if self {
							owner = 19
						}
						session := &gameSession{selectedCharacterID: 19, accountID: "account-19"}
						store := &currentExpertJobStore{OwnerCharacterID: owner, OwnerSession: &gameSession{selectedCharacterID: owner, accountID: fmt.Sprintf("account-%d", owner)}, MachineGrade: grade, Endurance: repair.MaxEndurance, Cost: 100}
						service := &Service{repositoryProvider: func() (r.Group, bool) { return g, true }, expertJobCatalog: jobs, pvfItemCatalog: items}
						requests := []currentExpertJobStoreDisjointRequest{{OwnerID: owner, TargetSlot: 10}, {OwnerID: owner, TargetSlot: 11}}
						settle := func(reqs []currentExpertJobStoreDisjointRequest) (currentExpertJobStoreUseResult, error) {
							if batch {
								return service.commitCurrentExpertJobStoreDisjointBatch(ctx, session, store, reqs)
							}
							return service.commitCurrentExpertJobStoreDisjoint(ctx, session, store, reqs[0])
						}
						if sample.amp != 0 && grade < 4 {
							snapshot := func() []any {
								c, _, _ := g.Character.Load(ctx, "19")
								o, _, _ := g.Character.Load(ctx, "20")
								bag, _, _ := g.Inventory.Load(ctx, "19")
								inv, _, _ := g.Inventory.Load(ctx, "20")
								wh, _, _ := g.AccountInventory.Load(ctx, "account-19")
								a, _, _ := g.Account.Load(ctx, "account-19")
								return []any{c, o, bag, inv, wh, a}
							}
							before := snapshot()
							if !batch {
								requests = requests[1:]
							}
							_, reject := settle(requests)
							if !errors.Is(reject, dnfexpertjob.ErrMachineGradeTooLow) || currentExpertJobStoreError(reject) != 212 || !reflect.DeepEqual(before, snapshot()) {
								t.Fatalf("grade gate did not roll back: %v", reject)
							}
							return
						}
						var gold int64
						for len(requests) > 0 {
							n := 1
							if batch {
								n = len(requests)
							}
							result, err := settle(requests[:n])
							if err != nil {
								t.Fatal(err)
							}
							for _, m := range result.Materials {
								if m.ItemID == 3262 {
									if m.Slot != 359 {
										t.Fatalf("gold slot=%d", m.Slot)
									}
									gold += int64(m.Count)
								}
							}
							store.Endurance = result.Endurance
							requests = requests[n:]
						}
						warehouse, _, _ := g.AccountInventory.Load(ctx, "account-19")
						cube := warehouse.Slots[currentCeraShopInventorySlotKey(0, currentDisjointWarehouseFixedSlots[3037])]
						lo, hi := 2*max(1, int64(math.Floor(base*.98))), 2*int64(math.Ceil(base*3))
						if eq.WarriorsDungeon {
							lo = 2 * max(1, int64(math.Floor(base)))
							hi = lo
						}
						if cube.ItemID != 3037 || cube.Count < lo || cube.Count > hi {
							t.Fatalf("clear=%+v want %d..%d", cube, lo, hi)
						}
						if stack := warehouse.Slots["0:359"]; stack.Count != gold || gold != 0 && stack.ItemID != 3262 {
							t.Fatalf("gold=%d stack=%+v", gold, stack)
						}
						for slot, id := range []int64{10100115, 10100116, 10099773, 10099774, 10099775, 10158124} {
							stack := warehouse.Slots[fmt.Sprintf("0:%d", 360+slot)]
							if id == sample.soul && (stack.ItemID != id || stack.Count < 2) || id != sample.soul && stack.ItemID != 0 {
								t.Fatalf("soul slot=%d stack=%+v want item=%d", 360+slot, stack, sample.soul)
							}
						}
						if eq.Rarity == 1 && warehouse.Slots["0:354"].Count+warehouse.Slots["0:355"].Count+warehouse.Slots["0:356"].Count+warehouse.Slots["0:357"].Count < 2 {
							t.Fatal("no colored cubes")
						}
						other, _, _ := g.AccountInventory.Load(ctx, "account-20")
						if len(other.Slots) != 0 {
							t.Fatal("rewards credited to machine owner")
						}
						bag, _, _ := g.Inventory.Load(ctx, "19")
						counts := map[int64]int64{}
						for _, stack := range bag.Slots {
							counts[stack.ItemID] += stack.Count
						}
						if sample.core != 0 && counts[sample.core] < 2 || sample.amp != 0 && eq.Rarity == 2 && (counts[3166] != 0 || gold != 0) {
							t.Fatalf("core placement: %v", counts)
						}
						if sample.amp >= 128 && counts[3242]+counts[3245] != 2 || sample.amp > 0 && sample.amp < 128 && (counts[3242] != 20 || counts[3245] != 0) {
							t.Fatalf("amp placement: %v", counts)
						}
						if bag.Slots["0:10"].ItemID != 0 || bag.Slots["0:11"].ItemID != 0 {
							t.Fatal("source not consumed")
						}
						requester, _, _ := g.Character.Load(ctx, "19")
						ownerRecord, _, _ := g.Character.Load(ctx, fmt.Sprint(owner))
						wantGold := int64(9800)
						if self {
							wantGold = 10000
						} else if ownerRecord.Stats["gold"] != 10200 {
							t.Fatalf("owner fee = %d", ownerRecord.Stats["gold"])
						}
						if requester.Stats["gold"] != wantGold {
							t.Fatalf("requester gold = %d, want %d", requester.Stats["gold"], wantGold)
						}
						loss := repair.MaxEndurance - ownerRecord.Stats[currentExpertJobMachineEnduranceStat]
						if loss < 2 || loss > 6 || ownerRecord.Stats["expert_job_exp"] < 1200 || ownerRecord.Stats["expert_job_exp"] > 1202 {
							t.Fatalf("machine state changed: %+v", ownerRecord.Stats)
						}
						if piece != 0 {
							account, _, _ := g.Account.Load(ctx, "account-19")
							if got := r.ParseAccountEpicPieceBalance(account.Metadata[r.AccountEpicPieceMetadataKey(piece)]); got != 60 {
								t.Fatalf("two epics returned %d pieces, want 60", got)
							}
						}
					})
				}
			}
		}
	}
}
