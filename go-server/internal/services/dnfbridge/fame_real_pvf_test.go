package dnfbridge

import (
	"bytes"
	"context"
	dnffame "longheng.io/server/internal/modules/dnf/fame"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	platformpvf "longheng.io/server/internal/platform/pvf"
	"os"
	"testing"
	"time"
)

func TestFameRealPVFEnchantAndSnapshot(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_FAME_REAL_PVF")
	if path == "" {
		t.Skip("set DNFBRIDGE_FAME_REAL_PVF to a released V218 Script.pvf")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := newPVFDungeonDropCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	g := memory.NewMemoryGroup()
	s := &Service{pvfItemCatalog: catalog, repositoryProvider: func() (repo.Group, bool) { return g, true }}
	// Public pet bead 10008161 references monster card 10006180.
	bead := s.fameResolveEnchantStats(catalog, 10008161, 0)
	card := s.fameResolveEnchantStats(catalog, 10006180, 0)
	if !bead.Resolved || bead != card {
		t.Fatalf("bead/card mismatch: %+v / %+v", bead, card)
	}
	if err := g.Pet.Save(ctx, repo.PetRecord{CharacterID: "77", EquippedKey: "pet", Entries: map[string]repo.PetEntry{"pet": {PetKey: "pet", ItemID: 400990168, Level: 50, Extra: map[string]string{"pet_enchant_card_item_id": "10006180"}}}}); err != nil {
		t.Fatal(err)
	}
	input := s.buildCharacterFameInput(ctx, "77", repo.EquipmentRecord{}, time.Now())
	if !input.Pet.Equipped || input.Pet.EnchantStats != card {
		t.Fatalf("pet enchant projection: %+v", input.Pet)
	}
	rules := dnffame.DefaultRules()
	scored := dnffame.Calculate(input, rules)
	input.Pet.EnchantCardID = 0
	input.Pet.EnchantStats = dnffame.EnchantStats{}
	plain := dnffame.Calculate(input, rules)
	if scored.Enchant <= plain.Enchant {
		t.Fatalf("enchant fame absent: %d <= %d", scored.Enchant, plain.Enchant)
	}
	body := bytes.Repeat([]byte{0xa5}, 512)
	before := append([]byte(nil), body[:0x1e0]...)
	bd := s.fillPrivateFameSnapshot(ctx, "77", repo.EquipmentRecord{}, time.Now(), 2, body)
	total, core, _, cats, ok := ParseCharacterFameFromCFR1(body)
	if !ok || total != uint32(bd.Total) || core != uint32(bd.Core) || cats[5] == 0 || cats[2] == 0 || !bytes.Equal(before, body[:0x1e0]) {
		t.Fatalf("snapshot mismatch: %+v cats=%v", bd, cats)
	}
	t.Logf("real PVF bead/card %+v; enchant fame %d -> %d; FAM1 total=%d", card, plain.Enchant, scored.Enchant, total)
}
