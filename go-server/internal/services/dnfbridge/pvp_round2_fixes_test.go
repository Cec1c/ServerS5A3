package dnfbridge

import (
	"context"
	"encoding/binary"
	"testing"

	dnfenum "longheng.io/server/internal/modules/dnf/dnfenum"
)

func TestPVPRound2PracticeDojoAutoCancelAndHostKick(t *testing.T) {
	s := pvpRoomTestService(t)
	s.pvpMapOrder = []int64{50000, 50042}
	s.gameSessions = make(map[uint16]*gameSession)

	// 1. 玩家先排队匹配，切入道场且尚未走动（PositionValid=false）时点击“决斗练习”(special=1)
	//    必须自动取消遗留匹配并成功建房，不再报 19 错误。
	p := newPVPRegressionSession(s, 29, 1)
	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 520, []byte{1, 0, 0, 0, 0, 255, 255, 255, 255, 255, 255, 255, 255, 0}); err != nil {
		t.Fatalf("op520 queue failed: %v", err)
	}
	if len(s.pvpMatching) != 1 {
		t.Fatalf("expected 1 queued player, got %d", len(s.pvpMatching))
	}
	_ = drainGameSessionPackets(t, p)

	// 模拟刚切入道场（AreaID=4, PositionValid=false）
	p.townPositionSnapshot = currentTownPositionSnapshot{CharacterID: 29, TownID: 10, AreaID: 4, PositionValid: false}
	// op50: roomNameType=5, mapIndex=0, hasPassword=0, specialBattleMode=1, tail=0
	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 50, []byte{5, 0, 0, 0, 1, 0}); err != nil {
		t.Fatalf("practice op50 failed: %v", err)
	}
	if p.pvpRoom == nil || p.pvpRoom.battleMode != 6 {
		t.Fatalf("expected practice room battleMode=6, got %+v", p.pvpRoom)
	}
	if len(s.pvpMatching) != 0 {
		t.Fatalf("expected stale matching auto-cancelled, got %d", len(s.pvpMatching))
	}
	// 离开练习房
	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 52, []byte{0, 0xfe}); err != nil {
		t.Fatalf("leave practice failed: %v", err)
	}
	if p.pvpRoom != nil {
		t.Fatal("practice room still attached after leave")
	}

	// 2. 道场街机（special=3）传 difficulty=0 时归一化为 1 并成功进入
	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 50, []byte{5, 0, 0, 0, 3, 0}); err != nil {
		t.Fatalf("dojo op50 diff=0 failed: %v", err)
	}
	if p.pvpRoom == nil || p.pvpRoom.battleMode != 10 || p.pvpRoom.request.dojoDifficulty != 1 {
		t.Fatalf("expected dojo room battleMode=10 diff=1, got %+v", p.pvpRoom)
	}
	_ = s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 52, []byte{0, 0xfe})

	// 3. 自由决斗房主踢人（op52 targetSeat=1, 0xfe）必须踢掉座位 1，房主留在房间
	host := newPVPRegressionSession(s, 29, 1)
	host.channel.Type = 24
	guest := newPVPRegressionSession(s, 30, 1)
	guest.channel.Type = 24
	if err := s.handleGameCommand(host, byte(dnfenum.GameCmdCommand), 50, []byte{5, 1, 0, 0, 0, 0}); err != nil {
		t.Fatalf("host make room failed: %v", err)
	}
	roomID := host.pvpRoom.id
	if err := s.handleGameCommand(guest, byte(dnfenum.GameCmdCommand), 51, []byte{byte(roomID), byte(roomID >> 8), 0}); err != nil {
		t.Fatalf("guest enter room failed: %v", err)
	}
	if host.pvpRoom == nil || guest.pvpRoom != host.pvpRoom {
		t.Fatal("host and guest did not share free-duel room")
	}
	if err := s.handleGameCommand(host, byte(dnfenum.GameCmdCommand), 52, []byte{1, 0xfe}); err != nil {
		t.Fatalf("host kick guest failed: %v", err)
	}
	if host.pvpRoom == nil {
		t.Fatal("host was mistakenly kicked instead of guest")
	}
	if guest.pvpRoom != nil {
		t.Fatal("guest remained in room after host kick")
	}
}

func TestPVPRound2ColosseumMatchingCountsAndAPC(t *testing.T) {
	s := pvpRoomTestService(t)
	s.pvpMapOrder = []int64{50000, 50042}
	s.gameSessions = make(map[uint16]*gameSession)

	p := newPVPRegressionSession(s, 29, 1)
	repos, _ := s.repositoryGroup()
	ch, _, _ := repos.Character.Load(context.Background(), "29")
	if ch.Stats == nil {
		ch.Stats = map[string]int64{}
	}
	ch.Stats["gold"] = 100000
	ch.Stats["finish_loading_currency_slot2_total"] = 200
	_ = repos.Character.Save(context.Background(), ch)

	// 1. op572 返回排位与擂台拥挤度
	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 572, nil); err != nil {
		t.Fatalf("op572 failed: %v", err)
	}
	pkts := drainGameSessionPackets(t, p)
	if len(pkts) != 1 || pkts[0].Header.MsgID != 572 || len(pkts[0].Body) != 8 || binary.LittleEndian.Uint16(pkts[0].Body[0:2]) != 2 {
		t.Fatalf("unexpected op572 reply: %+v", pkts)
	}

	// 2. op526 购买/开启角斗场（消耗 200 胜利证明并下发真正的 18 字节 op609，不再误发 op460/op897）
	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 526, []byte{0, 0, 0, 0, 0, 0, 0}); err != nil {
		t.Fatalf("op526 failed: %v", err)
	}
	pkts = drainGameSessionPackets(t, p)
	found526, found609, foundBad460Or897 := false, false, false
	for _, pkt := range pkts {
		switch pkt.Header.MsgID {
		case 526:
			if pkt.Header.Classification == 1 && len(pkt.Body) == 9 && pkt.Body[0] == 1 {
				itemID := binary.LittleEndian.Uint32(pkt.Body[1:5])
				count := binary.LittleEndian.Uint32(pkt.Body[5:9])
				if itemID == colosseumEmblemCurrencyID && count == colosseumDefaultEmblemCost {
					found526 = true
				}
			}
		case 609:
			if pkt.Header.Classification == 0 && len(pkt.Body) == 18 &&
				binary.LittleEndian.Uint16(pkt.Body[0:2]) == 29 &&
				pkt.Body[4] == 1 && pkt.Body[5] == 1 && binary.LittleEndian.Uint32(pkt.Body[6:10]) == 10 {
				found609 = true
			}
		case 460, 897:
			foundBad460Or897 = true
		}
	}
	if !found526 || !found609 || foundBad460Or897 {
		t.Fatalf("op526 replies mismatch: 526=%v 609=%v bad460Or897=%v", found526, found609, foundBad460Or897)
	}

	// 3. APC AI 对战完整闭环：op50(special=2) -> op1268 -> op1269
	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 50, []byte{5, 0, 0, 0, 2, 0}); err != nil {
		t.Fatalf("apc op50 failed: %v", err)
	}
	if p.pvpRoom == nil || !p.pvpRoom.isAPC() {
		t.Fatalf("expected APC room battleMode=9, got %+v", p.pvpRoom)
	}
	_ = drainGameSessionPackets(t, p)
	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 1268, make([]byte, 13)); err != nil {
		t.Fatalf("op1268 failed: %v", err)
	}
	pkts = drainGameSessionPackets(t, p)
	if len(pkts) != 1 || pkts[0].Header.MsgID != 1268 || pkts[0].Header.Classification != 1 || pkts[0].Body[0] != 1 {
		t.Fatalf("unexpected op1268 ack: %+v", pkts)
	}
	// 模拟玩家 80% HP 击败 APC (0% HP)
	if err := s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), 1269, []byte{1, 0, 80, 0, 1, 0, 0, 0}); err != nil {
		t.Fatalf("op1269 failed: %v", err)
	}
	pkts = drainGameSessionPackets(t, p)
	has47 := false
	for _, pkt := range pkts {
		if pkt.Header.MsgID == 47 {
			has47 = true
		}
	}
	if !has47 {
		t.Fatalf("op1269 did not send op47 result packet, got %d packets", len(pkts))
	}
}
