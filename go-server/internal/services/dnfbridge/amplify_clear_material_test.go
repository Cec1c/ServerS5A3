package dnfbridge

import (
	"context"
	"encoding/binary"
	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/inventory"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	platformpvf "longheng.io/server/internal/platform/pvf"
	"os"
	"testing"
)

func TestAmplifyGoldClearConfig(t *testing.T) {
	cfg, err := currentAmplifyItemConfigFromSource(dungeonDropCatalogTestSource{currentAmplifyItemPVFPath: testAmplifyItemConfigText() + "[gold purify material] 8123 2\n[gold purify material] 8124 1\n"})
	if err != nil || cfg.GoldClear[8123] != 2 || cfg.GoldClear[8124] != 1 || cfg.Clear[8123] != 0 || cfg.Purify[8124] != 0 {
		t.Fatalf("黄金清除材料表错误 %+v %v", cfg, err)
	}
}

// 只验证现有背包实例的使用流程，不假设所有活动材料仍在发售或均可领取。
func TestAmplifyMaterialMatrixRealPVF(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("未指定真实 PVF")
	}
	source, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := newPVFDungeonDropCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := currentAmplifyItemConfigFromSource(source)
	if err != nil {
		t.Fatal(err)
	}
	resolver := func(m, i int64) (alignedcmd.AmplifyItemResolution, error) {
		return resolveCurrentAmplifyItemMetadata(catalog, source, cfg, m, i)
	}
	const targetID = 100352903
	def, err := catalog.ResolveItem(targetID)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, tc := range []struct {
		mode  string
		items map[int64]int64
		attr  byte
	}{
		{"purify", cfg.Purify, 0x80}, {"clear", cfg.Clear, 0x80}, {"gold_clear", cfg.GoldClear, 0x80}, {"gold_clear", cfg.GoldClear, 3},
	} {
		if len(tc.items) == 0 {
			t.Errorf("当前配置缺少 %s 材料", tc.mode)
		}
		for id, n := range tc.items {
			g := memory.NewMemoryGroup()
			st, err := buildCurrentDungeonPickupStack(9, def, 1)
			if err != nil {
				t.Fatal(err)
			}
			st.RawEntry[19] = tc.attr
			if tc.attr == 3 {
				st.RawEntry[10] = 10
				st.RawEntry[20] = 7
			}
			if err := g.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: "77", Slots: map[string]repo.ItemStack{"0:9": st, "0:80": {ItemID: id, Count: n + 1}}}); err != nil {
				t.Fatal(err)
			}
			body := make([]byte, 12)
			binary.LittleEndian.PutUint16(body, 9)
			binary.LittleEndian.PutUint32(body[2:], targetID)
			binary.LittleEndian.PutUint16(body[6:], 80)
			binary.LittleEndian.PutUint32(body[8:], uint32(id))
			req := alignedcmd.Request{Opcode: uint16(dnfenum.CmdPacketPurifyItem), SelectedCharacterID: 77, Repositories: g, Body: body, AmplifyItemResolver: resolver}
			got, err := inventory.NewHandler().Handle(ctx, req)
			if err != nil || len(got.UpperResponses) != 1 {
				t.Errorf("%s 材料 %d 请求异常 %v", tc.mode, id, err)
				continue
			}
			ack := got.UpperResponses[0]
			if ack.MsgID != 204 || ack.Classification != 1 || len(ack.Body) != 12 || ack.Body[0] != 1 || binary.LittleEndian.Uint16(ack.Body[1:]) != 80 || binary.LittleEndian.Uint32(ack.Body[3:]) != 1 || binary.LittleEndian.Uint16(ack.Body[7:]) != 9 {
				t.Errorf("%s 材料 %d 回包异常 %x", tc.mode, id, ack.Body)
				continue
			}
			rec, ok, err := g.Inventory.Load(ctx, "77")
			if err != nil || !ok || rec.Slots["0:80"].Count != 1 {
				t.Fatalf("%d 材料扣除异常 %v", id, err)
			}
			row := currentItemListEntryFromStack(0, 9, rec.Slots["0:9"]).data
			if row[10]&31 != 0 || row[19] != ack.Body[9] || row[20] != ack.Body[10] || row[21] != ack.Body[11] || (tc.mode == "purify" && (row[19] < 1 || row[19] > 4 || binary.LittleEndian.Uint16(row[20:]) == 0)) || (tc.mode != "purify" && (row[19] != 0 || row[20] != 0 || row[21] != 0)) {
				t.Errorf("%s 材料 %d 属性或等级不符", tc.mode, id)
			}
			if (len(got.ItemSlotRefreshes) == 1) != (tc.mode == "gold_clear") {
				t.Errorf("%s 材料 %d 刷新格不符", tc.mode, id)
			}
		}
		t.Logf("材料类别 %s 初始类型 %d，共核对 %d 种", tc.mode, tc.attr, len(tc.items))
	}
}
