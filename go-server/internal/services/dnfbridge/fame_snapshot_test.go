package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
	"time"

	dnfcollectbox "longheng.io/server/internal/modules/dnf/collectbox"
	dnffame "longheng.io/server/internal/modules/dnf/fame"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestPrivateFameSnapshotSelfAndPeerRoundTrip(t *testing.T) {
	ctx := context.Background()
	g := memory.NewMemoryGroup()
	conn := &bufferConn{}
	p := &gameSession{conn: conn, selectedCharacterID: 77}
	s := &Service{
		repositoryProvider: func() (repo.Group, bool) { return g, true },
		gameSessions:       map[uint16]*gameSession{77: p},
	}

	if err := g.Character.Save(ctx, repo.CharacterRecord{
		CharacterID: "77",
		AccountID:   "acc77",
		Name:        "FameHero",
		Level:       90,
		Job:         "0",
	}); err != nil {
		t.Fatal(err)
	}

	// Build weapon (+12 amplified, forge +8, enchant card, 1 emblem) + coat (+10 reinforced) + title + avatar + guild medal (+7, 2 gems)
	weaponRaw := make([]byte, currentItemListEntryWireSize)
	weaponRaw[0x0A] = 12
	binary.LittleEndian.PutUint32(weaponRaw[0x0E:0x12], 800001)
	weaponRaw[0x12] = 2
	weaponRaw[0x13] = 1 // amplified
	weaponRaw[0x57] = 8 // forge +8
	weaponRaw[currentEquipmentVectorOffset] = 1
	binary.LittleEndian.PutUint32(weaponRaw[currentEquipmentVectorOffset+1:currentEquipmentVectorOffset+5], 700001)

	coatRaw := make([]byte, currentItemListEntryWireSize)
	coatRaw[0x0A] = 10

	var avSock [currentAvatarSocketBytes]byte
	avSock[0] = 0x01
	binary.LittleEndian.PutUint32(avSock[2:6], 700002)

	medalRaw := make([]byte, currentItemListEntryWireSize)
	medalRaw[0x0A] = 7
	binary.LittleEndian.PutUint16(medalRaw[currentGuardianGemRawSocketOffset:], 10)
	binary.LittleEndian.PutUint16(medalRaw[currentGuardianGemRawSocketOffset+2:], 11)

	eq := repo.EquipmentRecord{
		CharacterID: "77",
		Entries: map[string]repo.EquipmentEntry{
			"12": {SlotIndex: 12, ItemID: 10012, RawEntry: weaponRaw, Extra: map[string]string{"current_exe_equipment_type": "12", "byte_57": "8", "byte_13": "1", "byte_12": "2"}},
			"14": {SlotIndex: 14, ItemID: 10014, RawEntry: coatRaw, Extra: map[string]string{"current_exe_equipment_type": "14"}},
			"25": {SlotIndex: 25, ItemID: 10025, Extra: map[string]string{"current_exe_equipment_type": "25", "enchant_card_id": "800002"}},
			"0":  {SlotIndex: 0, ItemID: 20000, Extra: map[string]string{"current_exe_equipment_type": "0", "item_kind": "avatar", "avatar_socket_data": encodeHexBytes(avSock[:])}},
			"32": {SlotIndex: 32, ItemID: 30032, RawEntry: medalRaw, Extra: map[string]string{"current_exe_equipment_type": "32"}},
		},
	}
	if err := g.Equipment.Save(ctx, eq); err != nil {
		t.Fatal(err)
	}

	petRec := repo.PetRecord{
		CharacterID: "77",
		EquippedKey: "pet1",
		Entries: map[string]repo.PetEntry{
			"pet1": {
				PetKey: "pet1",
				ItemID: 40001,
				Level:  50,
				Extra:  map[string]string{"pet_enchant_card_item_id": "800003"},
			},
		},
		Artifacts: map[string]repo.ItemStack{
			"red":   {ItemID: 41001, Count: 1},
			"blue":  {ItemID: 41002, Count: 1},
			"green": {ItemID: 41003, Count: 1},
		},
	}
	if err := g.Pet.Save(ctx, petRec); err != nil {
		t.Fatal(err)
	}

	inv := repo.InventoryRecord{
		CharacterID: "77",
		Slots: map[string]repo.ItemStack{
			dnfcollectbox.RegisteredSlotKey(5, 0): {ItemID: 90001, Count: 1},
			dnfcollectbox.RegisteredSlotKey(5, 1): {ItemID: 90002, Count: 1},
		},
	}
	if err := g.Inventory.Save(ctx, inv); err != nil {
		t.Fatal(err)
	}

	// Query self via CFQ1 v2 action 0
	q := make([]byte, 24)
	copy(q, "CFQ1")
	binary.LittleEndian.PutUint16(q[4:], 2)
	q[6] = 0
	if err := s.handlePrivateClientFeatures(p, 1, q); err != nil {
		t.Fatal(err)
	}
	pkt, rest := splitGameServerUpperPacket(t, conn.write.Bytes())
	if pkt.Header.MsgID != privateClientFeaturesOpcode || len(rest) != 0 || len(pkt.Body) != 512 {
		t.Fatalf("unexpected CFR1 response: msg=%d len=%d rest=%d", pkt.Header.MsgID, len(pkt.Body), len(rest))
	}

	total, core, rank, cats, ok := ParseCharacterFameFromCFR1(pkt.Body)
	if !ok {
		t.Fatalf("missing FAM1 block in CFR1")
	}
	// Verify every single one of the 8 categories contributed positive fame!
	for i, name := range []string{"Equipment", "Craft", "Enchant", "Emblem", "Avatar", "Pet", "Medal", "CollectBox"} {
		if cats[i] == 0 {
			t.Errorf("expected category %s (%d) > 0, got 0 (all=%v)", name, i, cats)
		}
	}
	wantCore := uint32(cats[0]) + uint32(cats[1]) + uint32(cats[2]) + uint32(cats[3])
	wantTotal := wantCore + uint32(cats[4]) + uint32(cats[5]) + uint32(cats[6]) + uint32(cats[7])
	if core != wantCore || total != wantTotal {
		t.Fatalf("sum mismatch: total=%d want=%d core=%d wantCore=%d cats=%v", total, wantTotal, core, wantCore, cats)
	}
	// An old client must retain the CombatPower summary, not the fame values.
	if binary.LittleEndian.Uint32(pkt.Body[0x50:]) == total {
		t.Fatal("fame overwrote legacy combat total")
	}
	rules := dnffame.DefaultRules()
	if int(rank) >= len(rules.RankNames) {
		t.Fatalf("rank out of range: %d", rank)
	}

	// Verify expired items are excluded
	expiredEq := eq
	expiredEntry := expiredEq.Entries["14"]
	expiredEntry.ExpireAt = time.Now().Add(-time.Hour)
	expiredEq.Entries = map[string]repo.EquipmentEntry{"14": expiredEntry}
	bdExpired := s.fillPrivateFameSnapshot(ctx, "77", expiredEq, time.Now(), 2, make([]byte, 512))
	if bdExpired.Equipment != 0 || bdExpired.Craft != 0 {
		t.Fatalf("expired equipment should not contribute fame: %+v", bdExpired)
	}
}

func TestParseFameEnchantStatsFromTextAndScoring(t *testing.T) {
	// 1. 升2次紫卡（例：冰强 +6 -> +8 -> +10，含 PVP 段）
	purpleCard := `
[enchant table]
	[enchant index]
		0
		[water attack]
			6
		[pvp]
			[water attack]
				2
		[/pvp]
	[/enchant index]
	[enchant index]
		1
		[water attack]
			8
	[/enchant index]
	[enchant index]
		2
		[water attack]
			10
	[/enchant index]
[/enchant table]
`
	// 2. 无升级粉卡（例：全属强 +12）
	pinkCard := `
[enchant table]
	[enchant index]
		0
		[all elemental attack]
			12
	[/enchant index]
	[enchant index]
		1
		[all elemental attack]
			15
	[/enchant index]
[/enchant table]
`
	// 3. 高物攻非属强卡片（+65 物攻 + 50 力量）
	atkCard := `
[enchant table]
	[enchant index]
		0
		[equipment physical attack]
			65
		[physical attack]
			50
	[/enchant index]
[/enchant table]
`
	rules := dnffame.DefaultRules()
	purple2Stats := parseFameEnchantStatsFromText(purpleCard, 2)
	pink0Stats := parseFameEnchantStatsFromText(pinkCard, 0)
	pink1Stats := parseFameEnchantStatsFromText(pinkCard, 1)
	atkStats := parseFameEnchantStatsFromText(atkCard, 0)

	if purple2Stats.MaxSingleElemental != 10 {
		t.Fatalf("expected purple upgrade 2 water=10, got %+v", purple2Stats)
	}
	if pink0Stats.AllElementalAttack != 12 || pink1Stats.AllElementalAttack != 15 {
		t.Fatalf("unexpected pink stats: u0=%+v u1=%+v", pink0Stats, pink1Stats)
	}
	if atkStats.EquipAttack != 65 || atkStats.PrimaryStat != 50 {
		t.Fatalf("unexpected atk stats: %+v", atkStats)
	}

	score := func(id uint32, st dnffame.EnchantStats) int {
		return dnffame.Calculate(dnffame.CharacterInput{
			Equipment: []dnffame.EquipmentPiece{{Slot: 12, ItemID: 1, EnchantCardID: id, EnchantStats: st}},
		}, rules).Enchant
	}
	sPurple2 := score(1, purple2Stats)
	sPink0 := score(2, pink0Stats)
	sPink1 := score(3, pink1Stats)
	sAtk := score(4, atkStats)
	if !(sAtk < sPurple2 && sPurple2 < sPink0 && sPink0 < sPink1) {
		t.Fatalf("expected atk(%d) < purple+2(%d) < pink+0(%d) < pink+1(%d)", sAtk, sPurple2, sPink0, sPink1)
	}
}

func encodeHexBytes(src []byte) string {
	const hexChars = "0123456789abcdef"
	out := make([]byte, len(src)*2)
	for i, v := range src {
		out[i*2] = hexChars[v>>4]
		out[i*2+1] = hexChars[v&0x0F]
	}
	return string(out)
}

func TestFameSnapshotPreservesLegacyCombatSlots(t *testing.T) {
	for _, size := range []int{256, 511, 512} {
		body := bytes.Repeat([]byte{0xa5}, size)
		before := append([]byte(nil), body...)
		bd := dnffame.Breakdown{Total: 15200, Core: 14100, RankIndex: 6}
		writePrivateFameToCFR1(body, bd)
		if !bytes.Equal(before[:min(size, 0x1e0)], body[:min(size, 0x1e0)]) {
			t.Fatal("legacy CFR1 bytes changed")
		}
		if size < 512 {
			if !bytes.Equal(before, body) {
				t.Fatal("short payload modified")
			}
			continue
		}
		total, core, rank, _, ok := ParseCharacterFameFromCFR1(body)
		if !ok || total != 15200 || core != 14100 || rank != 6 {
			t.Fatalf("invalid FAM1: %d %d %d %v", total, core, rank, ok)
		}
	}
}
