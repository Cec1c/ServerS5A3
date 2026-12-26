package dnfbridge

import (
	"context"
	"encoding/binary"
	"testing"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfexpertjob "longheng.io/server/internal/modules/dnf/expertjob"
	dnfpvp "longheng.io/server/internal/modules/dnf/pvp"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func TestBatch20261226ExpertJobErrorCodeMatrix(t *testing.T) {
	// 问题5核心：op601 附魔商店金币不足必须返回 10（手续费不足），绝不能返回 21（该商店不存在）。
	if got := currentExpertJobEnchantStoreError(dnfexpertjob.ErrInsufficientGold); got != 10 {
		t.Fatalf("op601 ErrInsufficientGold = %d, want 10", got)
	}
	if got := currentExpertJobEnchantStoreError(dnfexpertjob.ErrOwnerGoldOverflow); got != 94 {
		t.Fatalf("op601 ErrOwnerGoldOverflow = %d, want 94", got)
	}
	if got := currentExpertJobEnchantStoreError(errCurrentExpertJobInsufficientMaterials); got != 22 {
		t.Fatalf("op601 insufficient materials = %d, want 22", got)
	}
	if got := currentExpertJobEnchantStoreError(dnfexpertjob.ErrRecipeUnavailable); got != 8 {
		t.Fatalf("op601 ErrRecipeUnavailable = %d, want 8", got)
	}
	if got := currentExpertJobEnchantStoreError(dnfexpertjob.ErrEnchantTargetInvalid); got != 17 {
		t.Fatalf("op601 ErrEnchantTargetInvalid = %d, want 17", got)
	}
	if got := currentExpertJobEnchantStoreError(dnfexpertjob.ErrExtractionInvalid); got != 23 {
		t.Fatalf("op601 ErrExtractionInvalid = %d, want 23", got)
	}
	if got := currentExpertJobEnchantStoreError(dnfexpertjob.ErrMachineEndurance); got != 19 {
		t.Fatalf("op601 ErrMachineEndurance = %d, want 19 (must not be unknown 189)", got)
	}

	// op235 分解机商店错误码对齐
	if got := currentExpertJobDisjointStoreError(dnfexpertjob.ErrInsufficientGold); got != 21 {
		t.Fatalf("op235 ErrInsufficientGold = %d, want 21", got)
	}
	if got := currentExpertJobDisjointStoreError(dnfexpertjob.ErrOwnerGoldOverflow); got != 10 {
		t.Fatalf("op235 ErrOwnerGoldOverflow = %d, want 10", got)
	}
	if got := currentExpertJobDisjointStoreError(dnfexpertjob.ErrMachineEndurance); got != 190 {
		t.Fatalf("op235 ErrMachineEndurance = %d, want 190 (0xBE)", got)
	}

	// op598 开店错误码对齐
	if got := currentExpertJobStoreCreateError(dnfexpertjob.ErrMachineEndurance); got != 22 {
		t.Fatalf("op598 ErrMachineEndurance = %d, want 22", got)
	}
	if got := currentExpertJobStoreCreateError(dnfexpertjob.ErrStoreChargeTooHigh); got != 10 {
		t.Fatalf("op598 ErrStoreChargeTooHigh = %d, want 10", got)
	}
	if got := currentExpertJobStoreCreateError(dnfexpertjob.ErrStoreAlreadyOpen); got != 18 {
		t.Fatalf("op598 ErrStoreAlreadyOpen = %d, want 18", got)
	}
	if got := currentExpertJobStoreCreateError(dnfexpertjob.ErrStorePointUnavailable); got != 191 {
		t.Fatalf("op598 ErrStorePointUnavailable = %d, want 191", got)
	}

	// op236 & op611 修理错误码对齐（含 PlanMachineRepair 缺钱不再误返 ErrMachineInvalid）
	if _, err := dnfexpertjob.PlanMachineRepair(1, 0, dnfexpertjob.RepairRule{MaxEndurance: 100, FullRepairCost: 10000}); err != dnfexpertjob.ErrInsufficientGold {
		t.Fatalf("PlanMachineRepair insufficient gold err = %v, want ErrInsufficientGold", err)
	}
	if got := currentExpertJobRepairErrorForOpcode(uint16(dnfenum.CmdPacketRepairDisjointMachine), dnfexpertjob.ErrInsufficientGold); got != 22 {
		t.Fatalf("op236 ErrInsufficientGold = %d, want 22", got)
	}
	if got := currentExpertJobRepairErrorForOpcode(uint16(dnfenum.CmdPacketRepairExpertJobStore), dnfexpertjob.ErrInsufficientGold); got != 22 {
		t.Fatalf("op611 ErrInsufficientGold = %d, want 22", got)
	}
	if got := currentExpertJobRepairErrorForOpcode(uint16(dnfenum.CmdPacketRepairDisjointMachine), dnfexpertjob.ErrMachineInvalid); got != 60 {
		t.Fatalf("op236 ErrMachineInvalid = %d, want 60", got)
	}
	if got := currentExpertJobRepairErrorForOpcode(uint16(dnfenum.CmdPacketRepairExpertJobStore), dnfexpertjob.ErrMachineInvalid); got != 19 {
		t.Fatalf("op611 ErrMachineInvalid = %d, want 19", got)
	}

	// op240 升级分解机不再返回客户端不识别的 14
	if got := currentExpertJobUpgradeError(dnfexpertjob.ErrLevelTooLow); got != 19 {
		t.Fatalf("op240 ErrLevelTooLow = %d, want 19", got)
	}
	if got := currentExpertJobUpgradeError(dnfexpertjob.ErrInsufficientGold); got != 22 {
		t.Fatalf("op240 ErrInsufficientGold = %d, want 22", got)
	}
}

func TestBatch20261226ColosseumOp609AndFeeValidation(t *testing.T) {
	s := pvpRoomTestService(t)
	s.gameSessions = make(map[uint16]*gameSession)
	p := newPVPRegressionSession(s, 29, 1)

	repos, _ := s.repositoryGroup()
	ch, _, _ := repos.Character.Load(context.Background(), "29")
	ch.Stats["gold"] = 500000
	ch.Stats[dnfpvp.EmblemsKey] = 40 // 少于 200，且无入场券
	_ = repos.Character.Save(context.Background(), ch)

	// 1. 无入场券且胜利的证明不足时，必须拒绝并下发 0x0A + 10158894，绝不能静默成功或返回 10156734
	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 526, []byte{0, 0, 0, 0, 0, 0, 0}); err != nil {
		t.Fatalf("op526 insufficient fee failed: %v", err)
	}
	pkts := drainGameSessionPackets(t, p)
	foundFail := false
	for _, pkt := range pkts {
		if pkt.Header.MsgID == 526 && pkt.Header.Classification == 1 {
			if len(pkt.Body) == 6 && pkt.Body[0] == 0 && pkt.Body[1] == 0x0A && binary.LittleEndian.Uint32(pkt.Body[2:6]) == colosseumTicketFreeID {
				foundFail = true
			} else {
				t.Fatalf("unexpected op526 insufficient fee reply: %x", pkt.Body)
			}
		}
	}
	if !foundFail {
		t.Fatal("missing op526 insufficient fee rejection packet")
	}

	// 2. 放入真实斗兽场入场券 10158894 后，消耗 10158894 并下发 18 字节 op609 (state=1, daily=1/10)
	inv, _, _ := repos.Inventory.Load(context.Background(), "29")
	inv.CharacterID = "29"
	if inv.Slots == nil {
		inv.Slots = map[string]dnfrepo.ItemStack{}
	}
	inv.Slots["0:65"] = dnfrepo.ItemStack{ItemID: colosseumTicketFreeID, Count: 1}
	_ = repos.Inventory.Save(context.Background(), inv)

	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 526, []byte{0, 0, 0, 0, 0, 0, 0}); err != nil {
		t.Fatalf("op526 with ticket failed: %v", err)
	}
	pkts = drainGameSessionPackets(t, p)
	gotTicketOK, gotOp609 := false, false
	for _, pkt := range pkts {
		switch pkt.Header.MsgID {
		case 526:
			if pkt.Header.Classification == 1 && len(pkt.Body) == 9 && pkt.Body[0] == 1 &&
				binary.LittleEndian.Uint32(pkt.Body[1:5]) == colosseumTicketFreeID &&
				binary.LittleEndian.Uint32(pkt.Body[5:9]) == 1 {
				gotTicketOK = true
			}
		case 609:
			if pkt.Header.Classification == 0 && len(pkt.Body) == 18 &&
				binary.LittleEndian.Uint16(pkt.Body[0:2]) == 29 &&
				pkt.Body[2] == 0 && pkt.Body[3] == 0 && pkt.Body[4] == 1 && pkt.Body[5] == 1 &&
				binary.LittleEndian.Uint32(pkt.Body[6:10]) == 10 &&
				binary.LittleEndian.Uint32(pkt.Body[14:18]) == 15 {
				gotOp609 = true
			}
		case 460, 897:
			t.Fatalf("legacy broken opcode %d must not be emitted", pkt.Header.MsgID)
		}
	}
	if !gotTicketOK || !gotOp609 {
		t.Fatalf("ticket purchase mismatch: ticketOK=%v op609=%v", gotTicketOK, gotOp609)
	}

	// 3. 已处于入场态再发 op526：重推 op609 同步状态，绝不再返回 name_10156734
	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 526, []byte{0, 0, 0, 0, 0, 0, 0}); err != nil {
		t.Fatalf("op526 already active failed: %v", err)
	}
	pkts = drainGameSessionPackets(t, p)
	resynced609, rejectedActive := false, false
	for _, pkt := range pkts {
		if pkt.Header.MsgID == 609 && len(pkt.Body) == 18 && pkt.Body[4] == 1 {
			resynced609 = true
		}
		if pkt.Header.MsgID == 526 && pkt.Header.Classification == 1 && len(pkt.Body) >= 2 && pkt.Body[0] == 0 {
			rejectedActive = true
		}
	}
	if !resynced609 || !rejectedActive {
		t.Fatalf("already-active op526 mismatch: resynced609=%v rejectedActive=%v", resynced609, rejectedActive)
	}
}

func TestBatch20261226PVPRecord374(t *testing.T) {
	s := pvpRoomTestService(t)
	s.gameSessions = make(map[uint16]*gameSession)
	p := newPVPRegressionSession(s, 29, 1)

	repos, _ := s.repositoryGroup()
	ch, _, _ := repos.Character.Load(context.Background(), "29")
	ch.Stats[dnfpvp.WinsKey] = 12
	ch.Stats[dnfpvp.LossesKey] = 4
	ch.Stats[dnfpvp.DrawsKey] = 1
	ch.Stats[dnfpvp.RankPointKey] = 1450
	ch.Stats[dnfpvp.MaxRankKey] = 1520
	ch.Stats["pvp_win_streak"] = 3
	ch.Stats[dnfpvp.MaxWinStreakKey] = 6
	ch.Stats[colosseumWinsKey] = 5
	_ = repos.Character.Save(context.Background(), ch)

	// op374 排位战绩回包必须精确 69 字节（0x01 + 68 字节体）
	var req [2]byte
	binary.LittleEndian.PutUint16(req[:], 29)
	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 374, req[:]); err != nil {
		t.Fatalf("op374 failed: %v", err)
	}
	pkts := drainGameSessionPackets(t, p)
	if len(pkts) != 1 || pkts[0].Header.MsgID != 374 || pkts[0].Header.Classification != 1 || len(pkts[0].Body) != 69 || pkts[0].Body[0] != 1 {
		t.Fatalf("unexpected op374 reply: %+v", pkts)
	}
	body := pkts[0].Body[1:]
	if binary.LittleEndian.Uint16(body[0:2]) != 29 ||
		binary.LittleEndian.Uint32(body[2:6]) != 12 ||
		binary.LittleEndian.Uint32(body[6:10]) != 4 ||
		binary.LittleEndian.Uint32(body[10:14]) != 1 ||
		binary.LittleEndian.Uint32(body[54:58]) != 1450 {
		t.Fatalf("op374 payload mismatch: %x", body)
	}
}

func TestBatch20261226ExpertJobStoreZeroEnduranceAutoCloseAndEnterReject21(t *testing.T) {
	s := pvpRoomTestService(t)
	s.onlinePlayers = newOnlinePlayerManager()
	ownerSession := &gameSession{conn: &bufferConn{}, selectedCharacterID: 41, accountID: "acc-owner"}
	buyerSession := &gameSession{conn: &bufferConn{}, selectedCharacterID: 42, accountID: "acc-buyer"}
	s.onlinePlayers.EnterArea(&onlinePlayerInfo{CharacterID: 41, Session: ownerSession, TownID: 1, AreaID: 1, ChannelID: 1, Instance: 1})
	s.onlinePlayers.EnterArea(&onlinePlayerInfo{CharacterID: 42, Session: buyerSession, TownID: 1, AreaID: 1, ChannelID: 1, Instance: 1})

	// 1. 耐久为 0 的残留商店不允许 op599 进店，且必须返回 21（该商店不存在）
	s.expertJobStores = map[uint16]*currentExpertJobStore{
		41: {
			OwnerCharacterID: 41,
			OwnerSession:     ownerSession,
			Kind:             currentExpertJobDisjointStoreKind,
			Endurance:        0,
			TownID:           1,
			AreaID:           1,
			ChannelID:        1,
			Instance:         1,
		},
	}
	var enterBody [2]byte
	binary.LittleEndian.PutUint16(enterBody[:], 41)
	if err := s.handleCurrentExpertJobStoreEnter(buyerSession, uint16(dnfenum.CmdPacketEnterExpertJobStore), enterBody[:]); err != nil {
		t.Fatalf("op599 enter failed: %v", err)
	}
	pkts := drainGameSessionPackets(t, buyerSession)
	if len(pkts) != 1 || pkts[0].Header.MsgID != uint16(dnfenum.CmdPacketEnterExpertJobStore) ||
		len(pkts[0].Body) != 2 || pkts[0].Body[0] != 0 || pkts[0].Body[1] != 21 {
		t.Fatalf("op599 zero-endurance reply = %+v, want [0, 21]", pkts)
	}

	// 2. 耐久 > 0 时可正常进店；移出商店并发送 0 耐久关店通知 (NOTI 203 [0, 0xBE] + NOTI 539)
	s.expertJobStores[41].Endurance = 1
	if _, ok := s.enterCurrentExpertJobStore(buyerSession, 41); !ok {
		t.Fatal("expected buyer to enter store with endurance=1")
	}
	closed := s.removeCurrentExpertJobStore(41, ownerSession)
	if closed == nil {
		t.Fatal("expected removeCurrentExpertJobStore to return closed store")
	}
	if _, stillOpen := s.expertJobStores[41]; stillOpen {
		t.Fatal("store remained open after removeCurrentExpertJobStore")
	}
	if _, stillVisitor := s.expertJobVisitors[buyerSession]; stillVisitor {
		t.Fatal("visitor remained attached after store closed")
	}
	if err := s.sendGameUpperRawClass(closed.OwnerSession, currentExpertJobDisjointOwnerNotification, []byte{0, 0xBE}, 0); err != nil {
		t.Fatalf("send NOTI 203 close failed: %v", err)
	}
	s.broadcastCurrentExpertJobStoreClose(closed, true)

	ownerPkts := drainGameSessionPackets(t, ownerSession)
	found203Close, found539Owner := false, false
	for _, pkt := range ownerPkts {
		if pkt.Header.MsgID == currentExpertJobDisjointOwnerNotification && len(pkt.Body) == 2 && pkt.Body[0] == 0 && pkt.Body[1] == 0xBE {
			found203Close = true
		}
		if pkt.Header.MsgID == currentExpertJobStoreCloseNotification && len(pkt.Body) == 2 && binary.LittleEndian.Uint16(pkt.Body) == 41 {
			found539Owner = true
		}
	}
	if !found203Close || !found539Owner {
		t.Fatalf("owner close notifications mismatch: found203Close=%v found539=%v", found203Close, found539Owner)
	}
}

func TestBatch20261226PVPPrivateNonPVPSelectDoesNotEmitOp7(t *testing.T) {
	service, repos := newAccountRecordBootstrapFixture(t)
	service.options.currentClientVersion = "official-24.9"
	service.gameSessions = make(map[uint16]*gameSession)
	character, found, err := repos.Character.Load(context.Background(), "10")
	if err != nil || !found {
		t.Fatalf("load fixture character found=%t err=%v", found, err)
	}
	if character.Stats == nil {
		character.Stats = map[string]int64{}
	}
	character.Stats[dnfrepo.PVPPrivateCharacterKey] = 1
	if err := repos.Character.Save(context.Background(), character); err != nil {
		t.Fatal(err)
	}
	session := newAccountRecordBootstrapSession()
	conn := &bufferConn{}
	session.conn = conn
	session.channel.ID = 11
	session.channel.Type = 11
	session.channel.Group = "normal"
	session.residentChannel = session.channel
	var req [2]byte
	binary.LittleEndian.PutUint16(req[:], 0)
	if err := service.sendUpperCSharpSelectInit(session, req[:]); err != nil {
		t.Fatalf("sendUpperCSharpSelectInit failed: %v", err)
	}
	if session.selectedCharacterID != 0 {
		t.Fatalf("expected selectedCharacterID=0 on non-PVP channel, got %d", session.selectedCharacterID)
	}
	if !session.pendingPVPPrivateChannelSwitch {
		t.Fatal("expected pendingPVPPrivateChannelSwitch=true")
	}
	pkts := drainGameSessionPackets(t, session)
	foundOp4Fail := false
	for _, pkt := range pkts {
		if pkt.Header.MsgID == uint16(dnfenum.CmdPacketReturnSelectCharacter) {
			t.Fatalf("must NOT emit op7 (ReturnSelectCharacter) when redirecting PVP private character from ordinary channel")
		}
		if pkt.Header.MsgID == uint16(dnfenum.UpperMsgSelectCharacter) && len(pkt.Body) == 2 && pkt.Body[0] == 0 && pkt.Body[1] == 0 {
			foundOp4Fail = true
		}
	}
	if !foundOp4Fail {
		t.Fatalf("expected silent op4 failure [0,0], got %+v", pkts)
	}
}


