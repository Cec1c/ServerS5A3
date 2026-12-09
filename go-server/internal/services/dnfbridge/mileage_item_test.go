package dnfbridge

import (
	"context"
	"encoding/binary"
	"os"
	"strings"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/mileage"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	dnftown "longheng.io/server/internal/modules/dnf/town"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func buildMileageItemActionRequest(slot int16, action uint32) []byte {
	b := make([]byte, 19)
	binary.LittleEndian.PutUint16(b[0:2], uint16(slot))
	b[2] = dnfrepo.MainInventoryListType
	binary.LittleEndian.PutUint32(b[7:11], action)
	return b
}

func TestCurrentMileageItemUseSeriaAndVillage(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	source := bridgePVFSource{
		"monster/monster.lst":     "",
		"stackable/stackable.lst": "490702045\t`cash/chn_490702045.stk`\n",
		"stackable/cash/chn_490702045.stk": `
[name]
` + "`积分礼袋 (501)`" + `
[minimum level]
1
[stackable type]
` + "`[waste]`" + ` 0
[expiration date]
` + "`2028-08-16 06:00:00`" + `
[action type]
` + "`[add mileage]`" + ` 501
[/action type]
[stack limit]
1000
[action usable place]
` + "`[village]`" + ` ` + "`[seria room]`" + `
[/action usable place]
[use action packet]
1
`,
		"equipment/equipment.lst": "",
	}
	catalog, err := newPVFDungeonDropCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	def, err := catalog.ResolveItem(490702045)
	if err != nil {
		t.Fatal(err)
	}
	if def.MileageItem == nil || def.MileageItem.Amount != 501 || !def.MileageItem.AllowVillage || !def.MileageItem.AllowSeriaRoom {
		t.Fatalf("unexpected mileage item def: %+v", def.MileageItem)
	}

	g := memory.NewMemoryGroup()
	if err := g.Account.Save(ctx, dnfrepo.AccountRecord{AccountID: "acc-mileage"}); err != nil {
		t.Fatal(err)
	}
	if err := g.Character.Save(ctx, dnfrepo.CharacterRecord{CharacterID: "501", AccountID: "acc-mileage", Name: "MileageTester", Level: 90}); err != nil {
		t.Fatal(err)
	}
	if err := g.Inventory.Save(ctx, dnfrepo.InventoryRecord{
		CharacterID: "501",
		Slots: map[string]dnfrepo.ItemStack{
			"0:9": {
				ItemID:   490702045,
				Count:    2,
				ExpireAt: now.Add(24 * time.Hour),
				Extra: map[string]string{
					"item_kind": "stackable",
					"pvf_path":  "stackable/cash/chn_490702045.stk",
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	townTbl, err := dnftown.Load(ctx, bridgePVFSource{
		"town/town.lst":   "1\t`hendon.twn`\n",
		"town/hendon.twn": "[name]\n`Hendon`\n[area]\n0\t`map/town/seria_room/seria_room.map`\n[/area]\n[area]\n1\t`map/town/hendonmyre/hendonmyre_01.map`\n[/area]\n",
	}, dnftown.Options{})
	if err != nil {
		t.Fatal(err)
	}

	conn := &bufferConn{}
	session := &gameSession{
		conn:                      conn,
		accountID:                 "acc-mileage",
		selectedCharacterID:       501,
		characterGeneration:       1,
		townSceneReadyCharacterID: 501,
		townPositionSnapshot: currentTownPositionSnapshot{
			TownID:        1,
			AreaID:        0, // seria room
			PositionValid: true,
		},
	}
	svc := &Service{
		options: options{
			accountID:            "acc-mileage",
			currentClientVersion: "official-24.9",
			gameUpperHeader:      gameUpperHeaderChannel13,
			gameUpperBodyCodec:   gameUpperBodyCodecPlain,
			mileageShopEnabled:   true,
		},
		pvfItemCatalog:     catalog,
		townCatalog:        townTbl,
		gameSessions:       map[uint16]*gameSession{501: session},
		repositoryProvider: func() (dnfrepo.Group, bool) { return g, true },
	}

	// 1. Use first bag in Seria Room
	handled, err := svc.handleCurrentMileageItem(session, buildMileageItemActionRequest(9, currentMileageItemAction))
	if err != nil || !handled {
		t.Fatalf("seria room use failed: handled=%v err=%v", handled, err)
	}
	acc, _, err := g.Account.Load(ctx, "acc-mileage")
	if err != nil {
		t.Fatal(err)
	}
	st, err := mileage.Load(acc)
	if err != nil || st.Balance != 501 {
		t.Fatalf("expected mileage balance 501, got state=%+v err=%v", st, err)
	}
	inv, _, _ := g.Inventory.Load(ctx, "501")
	if inv.Slots["0:9"].Count != 1 {
		t.Fatalf("expected remaining count 1, got %+v", inv.Slots["0:9"])
	}
	// Verify packet sequence: op515 ACK (8 bytes) -> op14 slot refresh -> op427 mileage state (9 bytes)
	raw := conn.write.Bytes()
	p1, rest := splitGameServerUpperPacket(t, raw)
	if p1.Header.MsgID != uint16(dnfenum.CmdPacketUseStackableAction) || len(p1.Body) != 8 || p1.Body[0] != 1 || binary.LittleEndian.Uint32(p1.Body[4:8]) != currentMileageItemAction {
		t.Fatalf("unexpected op515 ack: msg=%d body=%x", p1.Header.MsgID, p1.Body)
	}
	p2, rest := splitGameServerUpperPacket(t, rest)
	if p2.Header.MsgID != uint16(dnfenum.CmdPacketWalkoutPartyMember) {
		t.Fatalf("expected op14 slot refresh, got msg=%d", p2.Header.MsgID)
	}
	p3, rest := splitGameServerUpperPacket(t, rest)
	if p3.Header.MsgID != currentMileageStateMsgID || len(p3.Body) != 9 || binary.LittleEndian.Uint32(p3.Body[1:5]) != 501 {
		t.Fatalf("unexpected op427 state: msg=%d body=%x", p3.Header.MsgID, p3.Body)
	}
	if len(rest) != 0 {
		t.Fatalf("unexpected trailing bytes: %d", len(rest))
	}

	// 2. Use second (last) bag in Village -> slot deleted, balance 1002
	conn.write.Reset()
	session.townPositionSnapshot.AreaID = 1
	handled, err = svc.handleCurrentMileageItem(session, buildMileageItemActionRequest(9, currentMileageItemAction))
	if err != nil || !handled {
		t.Fatalf("village use failed: handled=%v err=%v", handled, err)
	}
	acc, _, _ = g.Account.Load(ctx, "acc-mileage")
	st, _ = mileage.Load(acc)
	if st.Balance != 1002 {
		t.Fatalf("expected mileage balance 1002, got %+v", st)
	}
	inv, _, _ = g.Inventory.Load(ctx, "501")
	if _, exists := inv.Slots["0:9"]; exists {
		t.Fatalf("expected slot 0:9 deleted after consuming last bag")
	}

	// 3. Reject when in dungeon (does not consume)
	inv.Slots = map[string]dnfrepo.ItemStack{
		"0:9": {ItemID: 490702045, Count: 1},
	}
	_ = g.Inventory.Save(ctx, inv)
	session.dungeon.runtime = &runtimeDungeonState{}
	conn.write.Reset()
	handled, err = svc.handleCurrentMileageItem(session, buildMileageItemActionRequest(9, currentMileageItemAction))
	if err != nil || !handled {
		t.Fatalf("dungeon rejection should return handled failure ACK: handled=%v err=%v", handled, err)
	}
	pFail, _ := splitGameServerUpperPacket(t, conn.write.Bytes())
	if pFail.Header.MsgID != uint16(dnfenum.CmdPacketUseStackableAction) || pFail.Body[0] != 0 {
		t.Fatalf("expected op515 failure ack, got msg=%d body=%x", pFail.Header.MsgID, pFail.Body)
	}
	acc, _, _ = g.Account.Load(ctx, "acc-mileage")
	st, _ = mileage.Load(acc)
	if st.Balance != 1002 {
		t.Fatalf("balance must not change on rejection, got %d", st.Balance)
	}
}

func TestRealPVF2018LaborDayMileageBag501(t *testing.T) {
	pvfPath := strings.TrimSpace(os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE"))
	if pvfPath == "" {
		t.Skip("set DNFBRIDGE_REAL_PVF_SMOKE to run real Script.pvf verification")
	}
	src, err := platformpvf.Open(pvfPath)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := newPVFDungeonDropCatalog(src)
	if err != nil {
		t.Fatal(err)
	}
	def, err := catalog.ResolveItem(490702045)
	if err != nil {
		t.Fatal(err)
	}
	if def.MileageItem == nil {
		t.Fatalf("item 490702045 did not parse as MileageItem: %+v", def)
	}
	if def.MileageItem.Amount != 501 || !def.MileageItem.AllowVillage || !def.MileageItem.AllowSeriaRoom {
		t.Fatalf("unexpected 490702045 MileageItem contract: %+v", def.MileageItem)
	}
}
