package dnfbridge

import (
	"context"
	"encoding/binary"
	"os"
	"reflect"
	"testing"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnflimitedcube "longheng.io/server/internal/modules/dnf/limitedcube"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestRealPVF2016LaborDayTitleRandomChangeTicket490700080(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("real PVF required")
	}
	archive, err := platformpvf.LoadArchive(platformpvf.Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := newPVFDungeonDropCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}

	// Verify 2016 Labor Day ticket + sibling title change tickets parse cleanly from real PVF.
	policy, recognized, err := resolveCurrentLimitedCubePolicy(catalog, 490700080)
	if err != nil || !recognized {
		t.Fatalf("ticket 490700080 recognized=%t err=%v", recognized, err)
	}
	wantCond := []dnflimitedcube.Requirement{{ItemID: 400330076, Count: 1}, {ItemID: 400330077, Count: 1}, {ItemID: 400330078, Count: 1}}
	if !reflect.DeepEqual(policy.Conditions, wantCond) {
		t.Fatalf("conditions=%+v want=%+v", policy.Conditions, wantCond)
	}
	if !reflect.DeepEqual(policy.Materials, []dnflimitedcube.Requirement{{ItemID: 3037, Count: 10}}) {
		t.Fatalf("materials=%+v want 3037x10", policy.Materials)
	}
	if len(policy.Results) != 3 {
		t.Fatalf("results len=%d want 3", len(policy.Results))
	}
	for _, r := range policy.Results {
		if r.Stack.Extra["item_kind"] != "equipment" || r.Stack.Extra["equipment_type"] != "[title name]" {
			t.Fatalf("result stack=%+v want equipment [title name]", r.Stack)
		}
	}
	for _, siblingID := range []int64{490702315, 2683522, 10301395} {
		p, ok, err := resolveCurrentLimitedCubePolicy(catalog, siblingID)
		if err != nil || !ok || len(p.Results) == 0 {
			t.Fatalf("sibling title ticket %d recognized=%t results=%d err=%v", siblingID, ok, len(p.Results), err)
		}
	}

	t.Run("untradable_title_keeps_ordinary_bead_enchant_and_untradable_flag", func(t *testing.T) {
		service, session, repos, conn := newPremiumServiceTestRuntime(t)
		service.pvfItemCatalog = catalog
		ctx := context.Background()
		if err := repos.Inventory.Save(ctx, dnfrepo.InventoryRecord{
			CharacterID: "19",
			Slots: map[string]dnfrepo.ItemStack{
				"0:10": {
					ItemID: 400330076,
					Count:  1,
					Bind:   false,
					Extra: map[string]string{
						"item_kind":             "equipment",
						"equipment_type":        "[title name]",
						"seal_flag":             "0",
						"bind_flag":             "0",
						"enchant_card_id":       "10002222",
						"value_a":               "10002222",
						"enchant_upgrade_count": "1",
						"byte_12":               "1",
					},
				},
				"0:97": {ItemID: 490700080, Count: 2},
				"0:98": {ItemID: 3037, Count: 25},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := repos.AccountInventory.Save(ctx, dnfrepo.AccountInventoryRecord{AccountID: service.accountIDForSession(session), Slots: map[string]dnfrepo.ItemStack{}}); err != nil {
			t.Fatal(err)
		}

		body := make([]byte, 8)
		binary.LittleEndian.PutUint16(body[0:2], 10)
		binary.LittleEndian.PutUint32(body[2:6], 400330076)
		binary.LittleEndian.PutUint16(body[6:8], 97)
		if err := service.handleCurrentLimitedCubeOrCrystalContractCubeUse(session, body); err != nil {
			t.Fatal(err)
		}

		after, _, err := repos.Inventory.Load(ctx, "19")
		if err != nil {
			t.Fatal(err)
		}
		got := after.Slots["0:10"]
		if got.ItemID != 400330077 && got.ItemID != 400330078 {
			t.Fatalf("changed title item=%d want 400330077 or 400330078", got.ItemID)
		}
		if got.Extra["enchant_card_id"] != "10002222" || got.Extra["value_a"] != "10002222" || got.Extra["byte_12"] != "1" {
			t.Fatalf("ordinary enchant lost: %+v", got.Extra)
		}
		if got.Extra["seal_flag"] != "0" || got.Bind {
			t.Fatalf("untradable title became tradable: bind=%t extra=%+v", got.Bind, got.Extra)
		}
		if after.Slots["0:97"].Count != 1 || after.Slots["0:98"].Count != 15 {
			t.Fatalf("ticket/cube consumption mismatch: ticket=%+v cube=%+v", after.Slots["0:97"], after.Slots["0:98"])
		}
		entry := currentItemListEntryFromStack(dnfrepo.MainInventoryListType, 10, got)
		if entry.data[0x0D] != 0 || binary.LittleEndian.Uint32(entry.data[0x0E:0x12]) != 10002222 || entry.data[0x12] != 1 {
			t.Fatalf("projected 0x77 wire mismatch: seal=%d card=%d upg=%d", entry.data[0x0D], binary.LittleEndian.Uint32(entry.data[0x0E:0x12]), entry.data[0x12])
		}
		var ackFound bool
		for remaining := conn.write.Bytes(); len(remaining) > 0; {
			pkt, next := splitGameServerUpperPacket(t, remaining)
			remaining = next
			if pkt.Header.MsgID == uint16(dnfenum.CmdPacketUseLimitCube) {
				ackFound = true
				if len(pkt.Body) != 12 || pkt.Body[0] != 1 || int64(binary.LittleEndian.Uint32(pkt.Body[1:5])) != got.ItemID || binary.LittleEndian.Uint32(pkt.Body[7:11]) != 10 {
					t.Fatalf("unexpected op338 ack body=%x", pkt.Body)
				}
			}
		}
		if !ackFound {
			t.Fatal("missing op338 ACK packet")
		}
	})

	t.Run("sealed_title_keeps_random_title_enchant_and_seal_flag", func(t *testing.T) {
		service, session, repos, _ := newPremiumServiceTestRuntime(t)
		service.pvfItemCatalog = catalog
		ctx := context.Background()
		if err := repos.Inventory.Save(ctx, dnfrepo.InventoryRecord{
			CharacterID: "19",
			Slots: map[string]dnfrepo.ItemStack{
				"0:11": {
					ItemID: 400330077,
					Count:  1,
					Bind:   true,
					Extra: map[string]string{
						"item_kind":                      "equipment",
						"equipment_type":                 "[title name]",
						"seal_flag":                      "1",
						"bind_flag":                      "1",
						"random_title_enchant_config_id": "23",
						"random_title_enchant_row_id":    "105",
					},
				},
				"0:97": {ItemID: 490700080, Count: 1},
				"0:98": {ItemID: 3037, Count: 10},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := repos.AccountInventory.Save(ctx, dnfrepo.AccountInventoryRecord{AccountID: service.accountIDForSession(session), Slots: map[string]dnfrepo.ItemStack{}}); err != nil {
			t.Fatal(err)
		}
		body := make([]byte, 8)
		binary.LittleEndian.PutUint16(body[0:2], 11)
		binary.LittleEndian.PutUint32(body[2:6], 400330077)
		binary.LittleEndian.PutUint16(body[6:8], 97)
		if err := service.handleCurrentLimitedCubeOrCrystalContractCubeUse(session, body); err != nil {
			t.Fatal(err)
		}
		after, _, err := repos.Inventory.Load(ctx, "19")
		if err != nil {
			t.Fatal(err)
		}
		got := after.Slots["0:11"]
		if got.ItemID != 400330076 && got.ItemID != 400330078 {
			t.Fatalf("changed title item=%d want 400330076 or 400330078", got.ItemID)
		}
		if got.Extra["random_title_enchant_config_id"] != "23" || got.Extra["random_title_enchant_row_id"] != "105" {
			t.Fatalf("random title enchant lost: %+v", got.Extra)
		}
		entry := currentItemListEntryFromStack(dnfrepo.MainInventoryListType, 11, got)
		if entry.data[0x0D] != 1 || binary.LittleEndian.Uint16(entry.data[0x61:0x63]) != 23 || binary.LittleEndian.Uint16(entry.data[0x63:0x65]) != 105 {
			t.Fatalf("projected 0x77 random title enchant mismatch: seal=%d cfg=%d row=%d",
				entry.data[0x0D], binary.LittleEndian.Uint16(entry.data[0x61:0x63]), binary.LittleEndian.Uint16(entry.data[0x63:0x65]))
		}
	})
}
