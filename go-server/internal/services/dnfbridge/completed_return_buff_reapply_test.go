package dnfbridge

import (
	"context"
	"encoding/binary"
	"testing"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnftown "longheng.io/server/internal/modules/dnf/town"
)

func countBuffGroupEnvelopesForTest(packets []struct {
	msgID uint16
	body  []byte
}) map[byte]int {
	counts := map[byte]int{}
	for _, packet := range packets {
		if packet.msgID != currentBuffSwapRowsID || len(packet.body) < 4 || packet.body[0] != 0xfe {
			continue
		}
		counts[packet.body[1]]++
	}
	return counts
}

// 通关回城：客户端在 op24 之后重建城镇角色，op24 之前的配对 Buff 回放会被这次
// 重建清空。回城路线提交后、以及客户端首次证明已落在城镇（op35/op37/区域提交）
// 时应补发已登记的配对回放（0xFE 组信封），让原生 Buff 窗口继续显示"已设置"。
func TestCompletedDungeonReturnReappliesBuffProjection(t *testing.T) {
	t.Setenv("DNFBRIDGE_BUFF_GROUP_SYNC", "on")
	t.Setenv("DNFBRIDGE_BUFF_SWAP_REAPPLY", "on")
	service, session, runtime := newBackToVillageRuntime(t)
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
	route := countBuffGroupEnvelopesForTest(drainUpperPackets(t, connection))
	if route[0] == 0 || route[1] == 0 {
		t.Fatalf("completed return route must send paired buff envelopes before op24, got=%v", route)
	}

	// settle 路径（op35/op37/deferred select-scene tail）：补发一遍配对回放且只补一次。
	markCurrentCompletedTownReturnSettled(service, session)
	settled := countBuffGroupEnvelopesForTest(drainUpperPackets(t, connection))
	if settled[0] == 0 || settled[1] == 0 {
		t.Fatalf("settled completed return must re-send paired buff envelopes, got=%v", settled)
	}
	markCurrentCompletedTownReturnSettled(service, session)
	if got := drainUpperPackets(t, connection); len(got) != 0 {
		t.Fatalf("settled completed return replayed twice: packets=%v", got)
	}

	// 通关回城后的第一次区域提交（op36）：同样补发配对回放并结束旧 tail 所有权。
	body := make([]byte, currentTownSetUserAreaBodySize)
	body[0], body[1], body[6] = 7, 4, 5
	binary.LittleEndian.PutUint16(body[2:4], 1550)
	binary.LittleEndian.PutUint16(body[4:6], 396)
	if err := service.handleTownSetUserArea(session, body); err != nil {
		t.Fatal(err)
	}
	area := countBuffGroupEnvelopesForTest(drainUpperPackets(t, connection))
	if area[0] == 0 || area[1] == 0 {
		t.Fatalf("first area commit after completed return must re-send paired buff envelopes, got=%v", area)
	}
	if session.completedTownSceneTailOwner != nil || session.sceneBootstrapTailDeferred {
		t.Fatal("area commit did not retire the completed return tail owner")
	}
}
