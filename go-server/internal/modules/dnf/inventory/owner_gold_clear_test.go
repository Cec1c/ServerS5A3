package inventory

import (
	"context"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	"testing"
)

func TestGoldClearAmplifyOnlyEligibleEquipment(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name              string
		attr              byte
		count             int64
		ordinary, success bool
	}{
		{"未净化", 128, 2, false, true},
		{"已净化", 4, 3, false, true},
		{"普通装备仅有强化", 0, 2, false, false},
		{"非法属性", 5, 2, false, false},
		{"材料不足", 2, 1, false, false},
		{"普通清除不能清除已净化", 3, 2, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := memory.NewMemoryGroup()
			saveAmplifyFixture(t, ctx, g, tc.attr, 7, 0x6b, 8123, tc.count)
			res := validAmplifyResolution()
			if tc.ordinary {
				res.ClearMaterialCount = 2
			} else {
				res.GoldClearMaterialCount = 2
			}
			use := func() bool {
				r := handleAmplifyRequest(t, g, dnfenum.CmdPacketPurifyItem, purifyRequestBody(9, 700, 12, 8123), staticAmplifyResolver(res))
				if len(r.UpperResponses) != 1 {
					t.Fatal("缺少204应答")
				}
				ack := r.UpperResponses[0]
				if ack.MsgID != 204 || ack.Classification != 1 || len(ack.Body) == 0 {
					t.Fatalf("应答不符 %+v", ack)
				}
				if ack.Body[0] == 0 {
					if len(r.ItemSlotRefreshes) != 0 {
						t.Fatal("失败不应刷新装备")
					}
					return false
				}
				if len(ack.Body) != 12 || ack.Body[9] != 0 || ack.Body[10] != 0 || ack.Body[11] != 0 || len(r.ItemSlotRefreshes) != 1 || r.ItemSlotRefreshes[0].ListType != 0 || r.ItemSlotRefreshes[0].SlotIndex != 9 {
					t.Fatalf("黄金清除应答或刷新异常 %+v", r)
				}
				return true
			}
			if use() != tc.success {
				t.Fatal("黄金清除结果不符")
			}
			if tc.success && use() {
				t.Fatal("重复操作成功")
			}
			inv := loadTestInventory(t, ctx, g, "77")
			target := inv.Slots["0:9"]
			remain := tc.count
			if tc.success {
				remain -= 2
				typ, value := upgradeAmplifyState(target)
				if typ != 0 || value != 0 || target.RawEntry[0x0a] != 0x60 || upgradeLevelOf(target) != 0 {
					t.Fatal("清除不完整或误改其他标志")
				}
			} else if target.RawEntry[0x0a] != 0x6b || target.RawEntry[0x13] != tc.attr {
				t.Fatal("拒绝后装备变化")
			}
			if inv.Slots["0:12"].Count != remain {
				t.Fatal("材料数量不符")
			}
		})
	}
}

func TestGoldClearOldAmplifyPrefix(t *testing.T) {
	ctx := context.Background()
	g := memory.NewMemoryGroup()
	saveAmplifyFixture(t, ctx, g, 0, 0, 0x8b, 8123, 2)
	rec := loadTestInventory(t, ctx, g, "77")
	st := rec.Slots["0:9"]
	st.Extra = map[string]string{"prefix_data_0e": "1234567890030700"}
	rec.Slots["0:9"] = st
	saveTestInventory(t, ctx, g, rec)
	res := validAmplifyResolution()
	res.GoldClearMaterialCount = 1
	owner, err := NewOwner(g)
	if err != nil {
		t.Fatal(err)
	}
	for _, ok := range []bool{true, false} {
		r, err := owner.PurifyAmplifyItem(ctx, purifyAmplifyCommand(8123), staticAmplifyResolver(res))
		if err != nil || r.Success != ok {
			t.Fatalf("旧前缀清除结果异常 %+v %v", r, err)
		}
	}
	items := loadTestInventory(t, ctx, g, "77").Slots
	if items["0:9"].Extra["prefix_data_0e"] != "1234567890000000" || items["0:12"].Count != 1 {
		t.Fatal("旧前缀或剩余数量不符")
	}
}
