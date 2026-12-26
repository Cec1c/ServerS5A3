package dnfbridge

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/inventory"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestDungeonAmplifyDropPVFBoundaries(t *testing.T) {
	const table = "[amplification rate by rarity]\n0 0 1 333 1234 9 10000\n[/amplification rate by rarity]\n[equip level const]\n67\n"
	rules, err := loadDungeonAmplifyDropRules(dungeonDropCatalogTestSource{currentAmplifyItemPVFPath: table})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		level, rarity int64
		part          string
		roll          int
		want          bool
	}{
		{67, 2, "[weapon]", 0, true}, {67, 2, "[weapon]", 1, false},
		{67, 3, "[ring]", 332, true}, {67, 3, "[ring]", 333, false},
		{67, 4, "[earring]", 1233, true}, {67, 4, "[earring]", 1234, false},
		{66, 4, "[weapon]", 0, false}, {70, 5, "[magic stone]", 8, true},
		{67, 6, "[coat]", 9999, true}, {67, 7, "[coat]", 0, false},
		{90, 1, "[weapon]", 0, false}, {90, -1, "[weapon]", 0, false},
		{90, 4, "[title name]", 0, false}, {90, 4, "[coat avatar]", 0, false}, {90, 4, "[creature]", 0, false},
	} {
		def := dungeonDropItemDefinition{Kind: dungeonDropItemEquipment, MinimumLevel: tc.level, Rarity: tc.rarity, EquipmentType: tc.part}
		got := rules.hit(def, func(bound int) int {
			if bound != currentDungeonDropDenominator {
				t.Fatalf("抽取范围错误 %d", bound)
			}
			return tc.roll
		})
		if got != tc.want {
			t.Fatalf("异界气息判定 %+v，实际 %v", tc, got)
		}
	}
	for _, invalid := range []string{"", strings.Replace(table, "1234", "", 1), strings.Replace(table, "1234", "-1", 1),
		strings.Replace(table, "1234", "10001", 1), strings.Replace(table, "1234", "1.5", 1), strings.Replace(table, "67", "0", 1), table + table} {
		if _, err := loadDungeonAmplifyDropRules(dungeonDropCatalogTestSource{currentAmplifyItemPVFPath: invalid}); err == nil {
			t.Fatalf("错误接受无效配置 %q", invalid)
		}
	}
}

func TestDungeonAmplifyDropToPurify(t *testing.T) {
	for _, scenario := range []struct {
		name  string
		abyss bool
		rate  string
		want  byte
	}{
		{"普通必出", false, "10000", 0x80}, {"深渊必出", true, "10000", 0x80}, {"概率为零", false, "0", 0}, {"配置异常保留掉落", true, "-1", 0},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			service, runtime, repos := prepareCurrentDungeonDropTest(t, 1, 3227)
			src := service.dungeonMonsterTable.source.(bridgePVFSource)
			src["monster/test.gob"] = strings.Replace(src["monster/test.gob"], "3227 10", "9001 10", 1)
			src[dungeonDropStackableList] += "1183 \x60material/purify.stk\x60\n"
			src["stackable/material/purify.stk"] = "[stackable type] \x60[material]\x60\n"
			src["equipment/weapon/test_drop.equ"] += "[minimum level] 90\n[rarity] 4\n[equipment type] \x60[weapon]\x60\n"
			text := strings.Replace(currentDungeonGoldDropTestRuleText(), "1 200 10000 0 0 0 0", "1 1 0 0 0 0 0", 1)
			src[dungeonCardDropRulePath] = strings.Replace(text, "\n1000\n", "\n10000\n", 1)
			src[currentAmplifyItemPVFPath] = testAmplifyItemConfigText() + "[amplification rate by rarity]\n0 0 0 0 " + scenario.rate + " 0 0\n[/amplification rate by rarity]\n"
			var err error
			service.dungeonMonsterTable, err = newPVFDungeonMonsterCatalog(src)
			if err != nil {
				t.Fatal(err)
			}
			catalog, err := service.dungeonMonsterTable.DropCatalog()
			if err != nil {
				t.Fatal(err)
			}
			scene, _ := runtime.Session.Scene()
			var wires []currentDungeonDeathDropWire
			if scenario.abyss {
				wires, err = service.registerHellPartyRewardDrops(runtime, scene, hellPartyRewardRequest{dropCatalog: catalog}, []hellPartyRewardItem{{ItemID: 9001, Amount: 1}}, 99, 99)
			} else {
				wires, err = service.planCurrentDungeonMonsterDrops(runtime, runtime.Room.Snapshot().Monsters[0], 99)
			}
			if err != nil || len(wires) != 1 {
				t.Fatalf("落地数量 %d，错误 %v", len(wires), err)
			}
			row := wires[0].Item.data
			drop := runtime.DropOwner.byObjectKey[wires[0].SceneObjectKey]
			if drop == nil || drop.Item.ItemID != 9001 || drop.Item.DropAmplifyType != scenario.want || row[0x13] != scenario.want || row[0x14] != 0 || row[0x15] != 0 {
				t.Fatalf("掉落账本和发包不符 %x", row)
			}
			def, err := catalog.ResolveItem(9001)
			if err != nil || def.DropAmplifyType != 0 {
				t.Fatalf("物品模板被修改 %v", err)
			}
			repeat, err := buildCurrentDungeonPickupStack(9, drop.Item, 1, drop.QualitySeed)
			if err != nil || repeat.RawEntry[0x13] != scenario.want {
				t.Fatalf("重建装备时状态变化 %v", err)
			}
			plain, err := buildCurrentDungeonPickupStack(9, def, 1, drop.QualitySeed)
			if err != nil || plain.RawEntry[0x13] != 0 {
				t.Fatalf("非怪物发放错误带入气息 %v", err)
			}
			// 同一模板先产生带气息的怪物掉落，再从翻牌结算，后者只消耗品质随机数。
			rng, expected := newCurrentDungeonDropLCG(42), newCurrentDungeonDropLCG(42)
			expected.NextUint32()
			card, err := currentDungeonCardItemReward(rng, catalog, def.ItemID, time.Now())
			if err != nil || card.ItemID != int64(def.ItemID) || card.Extra["amplify_type"] != "" || card.Extra["byte_13"] != "" || rng.Seed() != expected.Seed() {
				t.Fatalf("翻牌结果受到气息判定影响 %+v，错误 %v", card, err)
			}
			ctx := context.Background()
			slot, entry, err := grantCurrentDungeonPickupItem(ctx, repos, "99", drop.Item, 1, time.Now(), drop.QualitySeed)
			if err != nil || entry.data[0x13] != scenario.want {
				t.Fatalf("拾取数据 %x，错误 %v", entry.data, err)
			}
			record, found, err := repos.Inventory.Load(ctx, "99")
			if err != nil || !found {
				t.Fatalf("背包读回失败 %v", err)
			}
			stack := record.Slots[currentDungeonPickupMainSlotKey(int16(slot))]
			if len(stack.RawEntry) != currentItemListEntryWireSize || stack.RawEntry[0x13] != scenario.want {
				t.Fatal("背包原始行未保留气息状态")
			}
			if scenario.want == 0 {
				if stack.Extra["amplify_type"] != "" {
					t.Fatal("无气息装备多写了增幅字段")
				}
				return
			}
			if stack.Extra["amplify_type"] != "128" || stack.Extra["byte_13"] != "128" {
				t.Fatal("背包缺少未净化标记")
			}
			material, err := catalog.ResolveItem(1183)
			if err != nil {
				t.Fatal(err)
			}
			matSlot, _, err := grantCurrentDungeonPickupItem(ctx, repos, "99", material, 2, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			owner, err := inventory.NewOwner(repos)
			if err != nil {
				t.Fatal(err)
			}
			config, err := currentAmplifyItemConfigFromSource(src)
			if err != nil {
				t.Fatal(err)
			}
			cmd := inventory.NewPurifyItemCommand(alignedcmd.Request{SelectedCharacterID: 99}, inventory.PurifyItemRequest{TargetSlotIndex: int16(slot), TargetItemTemplateID: 9001, MaterialSlotIndex: int16(matSlot), MaterialItemTemplateID: 1183})
			result, err := owner.PurifyAmplifyItem(ctx, cmd, func(mat, id int64) (alignedcmd.AmplifyItemResolution, error) {
				return resolveCurrentAmplifyItemMetadata(catalog, src, config, mat, id)
			})
			if err != nil || !result.Success || result.AmplifyType < 1 || result.AmplifyType > 4 || result.AmplifyValue == 0 || result.MaterialRemainingCount != 0 {
				t.Fatalf("净化失败 %+v，错误 %v", result, err)
			}
		})
	}
}

func TestDungeonAmplifyDropRealPVF(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("未指定真实 PVF")
	}
	source, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := loadDungeonAmplifyDropRules(source)
	if err != nil {
		t.Fatal(err)
	}
	config, err := currentAmplifyItemConfigFromSource(source)
	if err != nil || config.EquipLevelConst != rules.minimum {
		t.Fatalf("掉落和净化门槛不一致 %v", err)
	}
	for i, rate := range rules.rates {
		item := dungeonDropItemDefinition{MinimumLevel: rules.minimum, Rarity: int64(i), Kind: dungeonDropItemEquipment, EquipmentType: "[weapon]"}
		hits := 0
		for n := 0; n < currentDungeonDropDenominator; n++ {
			if rules.hit(item, func(int) int { return n }) {
				hits++
			}
		}
		if inventory.AmplifyTargetEligible(item.MinimumLevel, item.Rarity, rules.minimum) && int64(hits) != rate {
			t.Fatalf("品级 %d 实测命中 %d，配置 %d", i, hits, rate)
		}
	}
	t.Logf("现装 PVF 等级下限 %d，各品级概率原值 %v", rules.minimum, rules.rates)
}
