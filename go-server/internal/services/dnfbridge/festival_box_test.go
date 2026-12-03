package dnfbridge

import (
	"context"
	"encoding/binary"
	"os"
	"reflect"
	"testing"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestBoosterPlainTwoRewardConfirmation(t *testing.T) {
	// Fourth summer purchase, male slayer, first package colour.
	body := []byte{75, 0, 0, 0, 0xf7, 0x85, 0x3f, 0x1d, 0x64, 0x86, 0x3f, 0x1d, 0, 0}
	req, err := parseCurrentBoosterOpenRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	want := []currentBoosterSelectionRequest{{ItemID: 490702327}, {ItemID: 490702436}}
	if req.Kind != currentBoosterRequestSelection || req.SourceSlot != 75 || !reflect.DeepEqual(req.Selections, want) {
		t.Fatalf("decoded %+v", req)
	}
}

func TestRealPVFSummerFourthPurchaseAllChoices(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("set DNFBRIDGE_REAL_PVF_SMOKE")
	}
	a, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := newPVFDungeonDropCatalog(a)
	if err != nil {
		t.Fatal(err)
	}
	const source = 490702367
	const fixed = 490702327
	first := []uint32{490702436, 490702472, 490702464, 490702440, 490702444, 490702456, 490702468, 490702448, 490702452, 490702484, 490702460, 490702476, 490702480, 490702488}
	ctx := context.Background()
	for group, start := range first {
		for i := uint32(0); i < 4; i++ {
			choice := start + i
			body := make([]byte, 14)
			binary.LittleEndian.PutUint16(body, 75)
			binary.LittleEndian.PutUint16(body[2:], uint16(group))
			binary.LittleEndian.PutUint32(body[4:], fixed)
			binary.LittleEndian.PutUint32(body[8:], choice)
			repos := memory.NewMemoryGroup()
			if err := repos.Character.Save(ctx, dnfrepo.CharacterRecord{CharacterID: "19", AccountID: "account-1"}); err != nil {
				t.Fatal(err)
			}
			if err := repos.Inventory.Save(ctx, dnfrepo.InventoryRecord{CharacterID: "19", Slots: map[string]dnfrepo.ItemStack{"0:75": {ItemID: source, Count: 1}}}); err != nil {
				t.Fatal(err)
			}
			s := currentBoosterTestService(c, repos)
			s.options.currentClientVersion = "official-24.9"
			conn := &bufferConn{}
			if err := s.handleCurrentBoosterItem(&gameSession{conn: conn, selectedCharacterID: 19}, body); err != nil {
				t.Fatal(err)
			}
			ack, _ := splitGameServerUpperPacket(t, conn.write.Bytes())
			if len(ack.Body) == 0 || ack.Body[0] != 1 {
				t.Fatalf("category %d choice %d ack=%x", group, choice, ack.Body)
			}
			bag, ok, err := repos.Inventory.Load(ctx, "19")
			if !ok || err != nil {
				t.Fatal(err)
			}
			counts := map[int64]int64{}
			for _, s := range bag.Slots {
				counts[s.ItemID] += s.Count
			}
			if !reflect.DeepEqual(counts, map[int64]int64{fixed: 1, int64(choice): 1}) {
				t.Fatalf("category %d choice %d inventory=%v", group, choice, counts)
			}
		}
	}
}

func TestBoosterMixedAttributeConfirmation(t *testing.T) {
	const fixed, avatar = uint32(100), uint32(200)
	// Two IDs, one independently identified avatar attribute, trailing UI byte.
	body := []byte{75, 0, 3, 0, 100, 0, 0, 0, 200, 0, 0, 0, 1, 200, 0, 0, 0, 4, 0}
	req, err := parseCurrentBoosterOpenRequest(body)
	if err != nil {
		t.Fatal(err)
	}
	d := currentBoosterDefinition{SelectionRequired: 2, SelectionCategory: map[uint16][]currentBoosterSelectionCandidate{3: {
		{ItemID: fixed, Count: 3, DefaultSelected: true}, {ItemID: avatar, Count: 1, CategoryKind: 1}, {ItemID: 300, Count: 1},
	}}}
	amounts, opts, err := resolveCurrentBoosterRewardAmounts(d, req, nil)
	if err != nil || amounts[fixed] != 3 || amounts[avatar] != 1 || opts[avatar] != 4 {
		t.Fatalf("amounts=%v options=%v err=%v", amounts, opts, err)
	}
	for _, change := range []func([]byte){
		func(b []byte) { b[4], b[5] = 44, 1 }, // An optional row does not replace the fixed row.
		func(b []byte) { b[13] = 100 },        // Attribute belongs to the selected avatar.
		func(b []byte) { b[2] = 4 },           // Choices must come from the requested category.
	} {
		changed := append([]byte(nil), body...)
		change(changed)
		r, e := parseCurrentBoosterOpenRequest(changed)
		if e == nil {
			_, _, e = resolveCurrentBoosterRewardAmounts(d, r, nil)
		}
		if e == nil {
			t.Fatalf("accepted incompatible selection %v", changed)
		}
	}
}
