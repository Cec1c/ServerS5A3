package dnfbridge

import (
	"context"
	"encoding/binary"
	"sync"
	"testing"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnftown "longheng.io/server/internal/modules/dnf/town"
)

type buffReplayTestPacket = struct {
	msgID uint16
	body  []byte
}

func countBuffGroupEnvelopesForTest(packets []buffReplayTestPacket) map[byte]int {
	counts := map[byte]int{}
	for _, packet := range packets {
		if packet.msgID != currentBuffSwapRowsID || len(packet.body) < 4 || packet.body[0] != 0xfe {
			continue
		}
		counts[packet.body[1]]++
	}
	return counts
}

// buffGroupEnvelopesAfterMsgID 只统计 after 之后出现的 0xFE 组信封，用于确认
// 配对回放确实排在客户端重建角色的 op24 之后。
func buffGroupEnvelopesAfterMsgID(packets []buffReplayTestPacket, after uint16) map[byte]int {
	last := -1
	for index, packet := range packets {
		if packet.msgID == after {
			last = index
		}
	}
	counts := map[byte]int{}
	if last < 0 {
		return counts
	}
	return countBuffGroupEnvelopesForTest(packets[last+1:])
}

// buffReplayTownMuProbe 记录配对 Buff 回放在读取数据库时是否仍持有 session.townMu。
// blocked 为 true 表示数据库读取发生在 townMu 持有期间。
type buffReplayTownMuProbe struct {
	session *gameSession
	mu      sync.Mutex
	blocked []bool
}

func (p *buffReplayTownMuProbe) recordLockedState() {
	held := !p.session.townMu.TryLock()
	if !held {
		p.session.townMu.Unlock()
	}
	p.mu.Lock()
	p.blocked = append(p.blocked, held)
	p.mu.Unlock()
}

func (p *buffReplayTownMuProbe) reset() {
	p.mu.Lock()
	p.blocked = nil
	p.mu.Unlock()
}

func (p *buffReplayTownMuProbe) snapshot() []bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]bool(nil), p.blocked...)
}

// buffReplayTownMuProbedAssets 在内存仓储的 Buff 归属快照读之前探测 townMu 状态。
type buffReplayTownMuProbedAssets struct {
	dnfrepo.CeraShopAssetUnitOfWork
	probe *buffReplayTownMuProbe
}

func (a *buffReplayTownMuProbedAssets) WithinBuffOwnedSnapshot(
	ctx context.Context,
	accountID, characterID, scope string,
	apply func(dnfrepo.CharacterRepository, dnfrepo.InventoryRepository, dnfrepo.EquipmentRepository, dnfrepo.SettingsRepository, dnfrepo.BuffPetMetadataReader, dnfrepo.OwnedLegacyInventoryRepository) error,
) error {
	a.probe.recordLockedState()
	u := a.CeraShopAssetUnitOfWork.(dnfrepo.BuffOwnedSnapshotUnitOfWork)
	return u.WithinBuffOwnedSnapshot(ctx, accountID, characterID, scope, apply)
}

// 通关回城：客户端在 op24 之后重建城镇角色，op24 之前的配对 Buff 回放会被这次
// 重建清空。因此只保留客户端重建后确实必需的两个触发点：回城路线提交后（op24
// 之后）、以及客户端首次 op36 区域提交（会再发一次 op24）后，各补发一次已登记的
// 配对回放（0xFE 组信封），让原生 Buff 窗口继续显示"已设置"。op24 之前不再回放，
// settle（op35/op37/deferred select-scene tail）不再重复回放；DB 读取必须在
// 释放 session.townMu 之后进行。
func TestCompletedDungeonReturnReappliesBuffProjection(t *testing.T) {
	t.Setenv("DNFBRIDGE_BUFF_GROUP_SYNC", "on")
	t.Setenv("DNFBRIDGE_BUFF_SWAP_REAPPLY", "on")
	probe := &buffReplayTownMuProbe{}
	service, session, runtime := newBackToVillageRuntimeAtOriginWithRepositories(t, 474, 234, func(repos dnfrepo.Group) dnfrepo.Group {
		repos.CeraShopAssets = &buffReplayTownMuProbedAssets{
			CeraShopAssetUnitOfWork: repos.CeraShopAssets,
			probe:                   probe,
		}
		return repos
	})
	probe.session = session
	service.options.currentClientVersion = "official-24.9"
	table, err := dnftown.Load(context.Background(), townMoveTestSource{
		"town/town.lst":     "7 `prepared.twn`",
		"town/prepared.twn": "[area]\n3 `a.map` `[normal]`\n[/area]\n[area]\n4 `b.map` `[normal]`\n[/area]",
	}, dnftown.Options{})
	if err != nil {
		t.Fatal(err)
	}
	service.townCatalog = table
	if err := runtime.Session.CompleteCurrentRoom(); err != nil {
		t.Fatal(err)
	}
	transition, err := service.prepareCurrentDungeonTownTransition(context.Background(), session.selectedCharacterID)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.sendCurrentCompletedDungeonReturnToTown(session, runtime, transition, uint16(dnfenum.CmdPacketEplpCommand), "prepared_completed_return_buff"); err != nil {
		t.Fatal(err)
	}
	connection := session.conn.(*bufferConn)
	routePackets := drainUpperPackets(t, connection)
	route := countBuffGroupEnvelopesForTest(routePackets)
	if route[0] != 1 || route[1] != 1 {
		t.Fatalf("completed return route must replay paired buff envelopes exactly once, after op24 (not before), got=%v", route)
	}
	if after := buffGroupEnvelopesAfterMsgID(routePackets, currentSceneTransitionMsgID); after[0] != 1 || after[1] != 1 {
		t.Fatalf("completed return route must replay paired buff envelopes after op24, got=%v", after)
	}
	routeReplay := probe.snapshot()
	// 1 次是 mode1 角色包自带的 Buff 行读取，2 次是 op24 之后这一轮分组配对回放
	// （op24 之前的回放已取消）；全部发生在释放 townMu 之后。
	if len(routeReplay) != 3 {
		t.Fatalf("completed return route must read mode1 + one paired buff replay round, got=%v", routeReplay)
	}
	for _, held := range routeReplay {
		if held {
			t.Fatalf("completed return route replayed buff projection while holding townMu: %v", routeReplay)
		}
	}

	// settle 路径（op35/op37/deferred select-scene tail）：只标记客户端已落地，
	// 不重复回放、不触发 Buff 仓储读取。
	probe.reset()
	markCurrentCompletedTownReturnSettled(session)
	if got := drainUpperPackets(t, connection); len(got) != 0 {
		t.Fatalf("settled completed return must not replay buff projection: packets=%v", got)
	}
	if got := probe.snapshot(); len(got) != 0 {
		t.Fatalf("settled completed return must not read buff projection: %v", got)
	}
	if session.completedTownSceneTailOwner == nil || !session.completedTownSceneTailOwner.clientSettled {
		t.Fatal("settle did not mark the completed return tail owner")
	}

	// 通关回城后的第一次区域提交（op36）：会再发一次 op24；配对回放必须排在
	// op24 之后，且 DB 读取/发包在释放 townMu 之后执行。
	body := make([]byte, currentTownSetUserAreaBodySize)
	body[0], body[1], body[6] = 7, 4, 5
	binary.LittleEndian.PutUint16(body[2:4], 1550)
	binary.LittleEndian.PutUint16(body[4:6], 396)
	if err := service.handleTownSetUserArea(session, body); err != nil {
		t.Fatal(err)
	}
	areaPackets := drainUpperPackets(t, connection)
	areaAfter := buffGroupEnvelopesAfterMsgID(areaPackets, currentSceneTransitionMsgID)
	if areaAfter[0] != 1 || areaAfter[1] != 1 {
		t.Fatalf("first area commit after completed return must replay paired buff envelopes after its op24, got=%v all=%v", areaAfter, areaPackets)
	}
	areaReplay := probe.snapshot()
	if len(areaReplay) != 2 {
		t.Fatalf("first area commit must read one paired buff round (2 groups), got=%v", areaReplay)
	}
	for _, held := range areaReplay {
		if held {
			t.Fatalf("first area commit replayed buff projection while holding townMu: %v", areaReplay)
		}
	}
	if session.completedTownSceneTailOwner != nil || session.sceneBootstrapTailDeferred {
		t.Fatal("area commit did not retire the completed return tail owner")
	}
}
