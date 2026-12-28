package dnfbridge

import (
	"context"
	"encoding/binary"
	"os"
	"testing"
	"time"

	dnfauction "longheng.io/server/internal/modules/dnf/auction"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestParseCurrentAuctionItemInfoRarity(t *testing.T) {
	sample := "" +
		"1001 0 1 `普通剑` `剑` 10101\n" +
		"1002 1 1 `无色小晶块` `材料` 13002\n" +
		"1003 2 1 `矛盾的结晶体` `材料` 13002\n" +
		"1004 3 1 `神器卡片` `卡片` 13003\n" +
		"1005 4 85 `圣物防具` `防具` 11001\n" +
		"1006 6 90 `传说武器` `武器` 10101\n" +
		"-1007 2 85 `魔封稀有` `武器` 10101\n"
	got := parseCurrentAuctionItemInfoRarity(sample)
	want := map[uint32]uint8{
		1001: 0,
		1002: 1,
		1003: 2,
		1004: 3,
		1005: 4,
		1006: 6,
		1007: 2,
	}
	for id, wantRarity := range want {
		if got[id] != wantRarity {
			t.Fatalf("item %d rarity=%d want=%d", id, got[id], wantRarity)
		}
	}
}

func TestCurrentAuctionCategorySearchFiltersByRarity(t *testing.T) {
	ctx := context.Background()
	repositories := dnfrepomemory.NewMemoryGroup()
	seedCurrentAuctionBridgeCharacter(t, ctx, repositories, "10", "account-seller", "卖家", 50_000, map[string]dnfrepo.ItemStack{
		"0:9":  {ItemID: 7000, Count: 1}, // 普通 0
		"0:10": {ItemID: 7001, Count: 1}, // 高级 1
		"0:11": {ItemID: 7002, Count: 1}, // 稀有 2
		"0:12": {ItemID: 7003, Count: 1}, // 神器 3
		"0:13": {ItemID: 7004, Count: 1}, // 传承&圣物 4
		"0:14": {ItemID: 7006, Count: 1}, // 传说 6
	})
	owner, err := dnfauction.NewOwner(repositories)
	if err != nil {
		t.Fatal(err)
	}
	rarities := map[uint32]uint8{7000: 0, 7001: 1, 7002: 2, 7003: 3, 7004: 4, 7006: 6}
	for idx, row := range []struct {
		slot   int16
		itemID int64
	}{{9, 7000}, {10, 7001}, {11, 7002}, {12, 7003}, {13, 7004}, {14, 7006}} {
		if _, err := owner.Register(ctx, dnfauction.RegisterCommand{
			ListingID: uint64(100 + idx), SellerID: "10", AccountID: "account-seller", SellerName: "卖家",
			ListType: 0, SourceSlot: row.slot, ExpectedID: row.itemID, Count: 1,
			UnitPrice: 100, Duration: time.Hour, ListingLimit: 10,
		}); err != nil {
			t.Fatal(err)
		}
	}
	conn := &bufferConn{}
	svc := &Service{
		options:                options{gameUpperHeader: gameUpperHeaderChannel13, gameUpperBodyCodec: gameUpperBodyCodecPlain},
		repositoryProvider:     func() (dnfrepo.Group, bool) { return repositories, true },
		auctionItemEligibility: func(uint32) bool { return true },
		auctionRarityItem: func(want uint8, itemID uint32) bool {
			r, ok := rarities[itemID]
			return ok && r == want
		},
	}
	session := &gameSession{conn: conn, selectedCharacterID: 11, accountID: "account-buyer"}
	query := func(rarity uint8) (uint32, []uint32) {
		conn.write.Reset()
		body := make([]byte, 20)
		body[0] = currentAuctionPayTypeGold
		binary.LittleEndian.PutUint16(body[5:7], currentAuctionCategoryAllCode)
		body[7] = rarity
		if err := svc.searchCurrentAuctionCategoryLocked(session, body); err != nil {
			t.Fatal(err)
		}
		pkt, rest := splitGameServerUpperPacket(t, conn.write.Bytes())
		if len(rest) != 0 || pkt.Header.MsgID != uint16(dnfenum.CmdPacketAuctionSearchByItemkey) || pkt.Body[0] != 1 {
			t.Fatalf("rarity=%d bad reply header=%+v body=%x", rarity, pkt.Header, pkt.Body)
		}
		total := binary.LittleEndian.Uint32(pkt.Body[2:6])
		count := int(binary.LittleEndian.Uint16(pkt.Body[6:8]))
		ids := make([]uint32, 0, count)
		for i := 0; i < count; i++ {
			row := pkt.Body[8+i*0xA8 : 8+(i+1)*0xA8]
			ids = append(ids, binary.LittleEndian.Uint32(row[0x2B+1:0x2B+5]))
		}
		return total, ids
	}

	if total, ids := query(7); total != 6 || len(ids) != 6 {
		t.Fatalf("all(7) got total=%d ids=%v want 6", total, ids)
	}
	for _, tc := range []struct {
		rarity uint8
		wantID uint32
	}{{0, 7000}, {1, 7001}, {2, 7002}, {3, 7003}, {4, 7004}, {6, 7006}} {
		total, ids := query(tc.rarity)
		if total != 1 || len(ids) != 1 || ids[0] != tc.wantID {
			t.Fatalf("rarity=%d got total=%d ids=%v want [%d]", tc.rarity, total, ids, tc.wantID)
		}
	}
}

func TestCurrentAuctionRarityRealPVF(t *testing.T) {
	pvfPath := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if pvfPath == "" {
		t.Skip("set DNFBRIDGE_REAL_PVF_SMOKE to the runtime Script.pvf")
	}
	archive, err := platformpvf.Open(pvfPath)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{initialEquipmentArchive: archive}
	table, err := svc.currentAuctionItemInfoRarityMap()
	if err != nil || len(table) < 10000 {
		t.Fatalf("etc/iteminfo.dat entries=%d err=%v", len(table), err)
	}
	// 无色小晶块(3037)=高级(1)、矛盾的结晶体(3311)=稀有(2)，均应在 iteminfo.dat 与堆叠目录中匹配。
	for _, tc := range []struct {
		id     uint32
		rarity uint8
	}{{3037, 1}, {3311, 2}} {
		if !svc.currentAuctionRarityEligible(tc.rarity, tc.id) {
			t.Fatalf("item %d expected rarity %d", tc.id, tc.rarity)
		}
		if svc.currentAuctionRarityEligible(tc.rarity+1, tc.id) {
			t.Fatalf("item %d unexpectedly matched rarity %d", tc.id, tc.rarity+1)
		}
	}
	// 确认存在传承&圣物(4)与传说(6)条目。
	hasLegacy, hasLegend := false, false
	for _, r := range table {
		if r == 4 {
			hasLegacy = true
		}
		if r == 6 {
			hasLegend = true
		}
	}
	if !hasLegacy || !hasLegend {
		t.Fatalf("expected rarity 4 (legacy=%v) and 6 (legend=%v) in etc/iteminfo.dat", hasLegacy, hasLegend)
	}
}
