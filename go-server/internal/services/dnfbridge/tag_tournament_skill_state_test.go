package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"testing"

	"longheng.io/server/internal/modules/dnf/buffswap"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/skillcmd"
	"longheng.io/server/internal/modules/dnf/tagtournament"
)

func tagSkillStateFixture(t *testing.T) (*Service, *gameSession, repo.Group) {
	t.Helper()
	s, p, g := tagPlayFixture(t)
	for i, id := range []string{"29", "60"} {
		command := []byte{byte(i), 4}
		if err := g.Settings.Save(context.Background(), repo.SettingsRecord{Scope: skillcmd.SkillCommandScope(id), Values: map[string]string{"command_10": hex.EncodeToString(command), "command_count": "1"}}); err != nil {
			t.Fatal(err)
		}
		index := uint16(20 + i)
		if err := g.Inventory.Save(context.Background(), repo.InventoryRecord{CharacterID: id, Slots: map[string]repo.ItemStack{fmt.Sprintf("0:%d", index): {ItemID: int64(500 + i), Count: 1}}}); err != nil {
			t.Fatal(err)
		}
		// 先经已有拥有者事务登记实物身份，投影阶段不再触发旧坐标绑定迁移。
		if err := buffswap.ApplyCurrent(context.Background(), g, id, p.accountID, buffswap.Command{Skill: 10, Slot: byte(i), List: 0, Index: index}); err != nil {
			t.Fatal(err)
		}
	}
	return s, p, g
}

func TestTagSkillStateProductionSendsIndependentCommandsAndFullBuffItems(t *testing.T) {
	s, p, g := tagSkillStateFixture(t)
	before, _, _ := g.Inventory.Load(context.Background(), "60")
	if err := s.handleCurrentTagTournamentEnter(p, []byte{byte(tagtournament.Normal)}); err != nil {
		t.Fatal(err)
	}
	if p.tagTournamentBattle == nil {
		t.Fatal("生产挑战未创建")
	}
	state := p.tagTournamentBattle.prepared.skillState
	wantCommands := []byte{2, 0, 1, 6, 10, 0, 1, 2, 0, 4, 1, 1, 6, 10, 0, 2, 2, 1, 4}
	if !bytes.Equal(state.commands, wantCommands) {
		t.Fatal("技能指令未对应各自队员、槽位、等级", state.commands)
	}
	off := 1
	for i, selector := range []byte{0, 1} {
		if len(state.buffSwap)-off < 127 {
			t.Fatal("换装物品截断")
		}
		if state.buffSwap[off] != selector || binary.LittleEndian.Uint16(state.buffSwap[off+1:]) != 10 || state.buffSwap[off+3] != 1 || state.buffSwap[off+4] != byte(i) || state.buffSwap[off+5] != 0 || binary.LittleEndian.Uint16(state.buffSwap[off+6:]) != uint16(20+i) || binary.LittleEndian.Uint32(state.buffSwap[off+10:]) != uint32(500+i) {
			t.Fatal("Buff换装队员、技能、来源或完整物品错误", state.buffSwap)
		}
		off += 127
	}
	if off != len(state.buffSwap) {
		t.Fatal("换装尾部错位", off, len(state.buffSwap))
	}
	seen := map[uint16]int{}
	for rest := p.conn.(*bufferConn).write.Bytes(); len(rest) > 0; {
		packet, tail := splitCurrentGameServerUpperPacketAuto(t, rest)
		seen[packet.Header.MsgID]++
		if packet.Header.MsgID == 1391 && !bytes.Equal(packet.Body, state.commands) || packet.Header.MsgID == 1393 && !bytes.Equal(packet.Body, state.buffSwap) {
			t.Fatal("生产下发正文不同")
		}
		rest = tail
	}
	if seen[1391] != 1 || seen[1393] != 1 || seen[1458] != 1 {
		t.Fatal("创建未发送两种独立资料", seen)
	}
	after, _, _ := g.Inventory.Load(context.Background(), "60")
	if !reflect.DeepEqual(before, after) || p.selectedCharacterID != 29 || p.characterGeneration != 1 {
		t.Fatal("资料投影修改了库存或选中身份")
	}
	if target := os.Getenv("DNFBRIDGE_TAG_SKILL_STATE_FIXTURES"); target != "" {
		raw, _ := json.Marshal(map[string]any{"commands": state.commands, "buff_swap": state.buffSwap, "selectors": []byte{0, 1}})
		if err := os.WriteFile(target, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	p.conn.(*bufferConn).write.Reset()
	if err := s.handleDungeonSelectUpper(p, encodeCurrentDungeonSelectRequest(p.tagTournamentBattle.prepared.runtime.Request)); err != nil {
		t.Fatal(err)
	}
	seen = map[uint16]int{}
	for rest := p.conn.(*bufferConn).write.Bytes(); len(rest) > 0; {
		packet, tail := splitCurrentGameServerUpperPacketAuto(t, rest)
		seen[packet.Header.MsgID]++
		rest = tail
	}
	if seen[1389] != 0 || seen[1390] != 0 || seen[1391] != 0 || seen[1393] != 0 {
		t.Fatal("进图落位重建了已初始化的帝国角色容器", seen)
	}
}

func TestTagSkillStateDefaultsAndStaleBuffBindingDoNotInventItems(t *testing.T) {
	s, p, g := tagPlayFixture(t)
	rows, err := s.prepareCurrentTagTournamentCharacters(context.Background(), p, p.tagTournamentSentRosterCharactersForTest(t, g))
	if err != nil {
		t.Fatal(err)
	}
	state, err := s.prepareCurrentTagTournamentSkillState(context.Background(), p, rows)
	if err != nil || !bytes.Equal(state.commands, []byte{2, 0, 0, 1, 0}) || !bytes.Equal(state.buffSwap, []byte{2, 0, 0, 0, 0, 1, 0, 0, 0}) {
		t.Fatal("缺存档默认值错误", state, err)
	}
	saved := buffswap.State{WireProfile: buffswap.CurrentWireProfile, Skill: 10, Slots: map[byte]buffswap.Binding{0: {List: 0, Index: 20, ItemID: 999}}}
	raw, _ := json.Marshal(saved)
	if err := g.Settings.Save(context.Background(), repo.SettingsRecord{Scope: buffswap.Scope("60"), Values: map[string]string{"state": string(raw)}}); err != nil {
		t.Fatal(err)
	}
	state, err = s.prepareCurrentTagTournamentSkillState(context.Background(), p, rows)
	if err != nil || !bytes.Equal(state.buffSwap, []byte{2, 0, 0, 0, 0, 1, 10, 0, 0}) {
		t.Fatal("失效绑定被伪造物品或丢失独立技能", state, err)
	}
}

func (p *gameSession) tagTournamentSentRosterCharactersForTest(t *testing.T, g repo.Group) [2]repo.CharacterRecord {
	t.Helper()
	var result [2]repo.CharacterRecord
	for i, id := range []string{"29", "60"} {
		r, ok, err := g.Character.Load(context.Background(), id)
		if err != nil || !ok {
			t.Fatal(err)
		}
		result[i] = r
	}
	return result
}

func TestTagSkillStateRejectsBadOrChangingStoresBeforeFee(t *testing.T) {
	for _, scenario := range []string{"指令损坏", "指令超长", "指令变化", "换装损坏"} {
		t.Run(scenario, func(t *testing.T) {
			s, p, g := tagSkillStateFixture(t)
			ctx := context.Background()
			before, _, _ := g.Character.Load(ctx, "29")
			scope := skillcmd.SkillCommandScope("60")
			switch scenario {
			case "指令损坏", "指令超长":
				r, _, _ := g.Settings.Load(ctx, scope)
				r.Values["command_10"] = "XX"
				if scenario == "指令超长" {
					r.Values["command_10"] = hex.EncodeToString(make([]byte, 33))
				}
				if err := g.Settings.Save(ctx, r); err != nil {
					t.Fatal(err)
				}
			case "指令变化":
				g.Settings = &tagOptionsChangingRepository{SettingsRepository: g.Settings, scope: scope}
				s.repositoryProvider = func() (repo.Group, bool) { return g, true }
			case "换装损坏":
				if err := g.Settings.Save(ctx, repo.SettingsRecord{Scope: buffswap.Scope("60"), Values: map[string]string{"state": "{"}}); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.handleCurrentTagTournamentEnter(p, []byte{1}); err != nil {
				t.Fatal(err)
			}
			after, _, _ := g.Character.Load(ctx, "29")
			if p.tagTournamentBattle != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("失效资料仍扣费或创建")
			}
			for rest := p.conn.(*bufferConn).write.Bytes(); len(rest) > 0; {
				packet, tail := splitCurrentGameServerUpperPacketAuto(t, rest)
				if packet.Header.MsgID == 1389 || packet.Header.MsgID == 1391 || packet.Header.MsgID == 1393 {
					t.Fatal("失败仍下发创建资料")
				}
				rest = tail
			}
		})
	}
}

func TestTagSkillStateUnlearnedBuffSkillAllowsEntryAndPreservesStore(t *testing.T) {
	t.Run("single_group_unlearned", func(t *testing.T) {
		s, p, g := tagSkillStateFixture(t)
		ctx := context.Background()
		if err := buffswap.ApplyCurrent(ctx, g, "60", p.accountID, buffswap.Command{
			Skill: 30, Slot: 1, List: 0, Index: 21,
		}); err != nil {
			t.Fatal(err)
		}
		beforeSettings, found, err := g.Settings.Load(ctx, buffswap.Scope("60"))
		if err != nil || !found {
			t.Fatalf("load settings before: found=%t err=%v", found, err)
		}
		if err := s.handleCurrentTagTournamentEnter(p, []byte{byte(tagtournament.Normal)}); err != nil {
			t.Fatal(err)
		}
		if p.tagTournamentBattle == nil || p.tagTournamentBattle.prepared == nil {
			t.Fatal("当前页未学Buff换装技能时仍被拒绝入场")
		}
		body := p.tagTournamentBattle.prepared.skillState.buffSwap
		// count(1) + actor0(1 + 2 + 1 + 4 + 119 = 127) + actor1 empty(1 + 2 + 1 = 4)
		if len(body) != 1+127+4 || body[0] != 2 {
			t.Fatalf("单组未学换装正文长度或组数错误: len=%d hex=%x", len(body), body)
		}
		if body[1] != 0 || binary.LittleEndian.Uint16(body[2:4]) != 10 || body[4] != 1 {
			t.Fatalf("首名已学队员换装被破坏: %x", body[1:8])
		}
		if !bytes.Equal(body[1+127:], []byte{1, 0, 0, 0}) {
			t.Fatalf("未学队员未按原生空组编码: %x", body[1+127:])
		}
		afterSettings, found, err := g.Settings.Load(ctx, buffswap.Scope("60"))
		if err != nil || !found || !reflect.DeepEqual(beforeSettings, afterSettings) {
			t.Fatalf("入场投影改写了原 buff_swap_native 存档: found=%t after=%+v err=%v", found, afterSettings, err)
		}
	})

	for _, tc := range []struct {
		name           string
		group0, group1 uint16
		want0, want1   bool
	}{
		{"group0_unlearned_group1_learned", 30, 10, false, true},
		{"group0_learned_group1_unlearned", 10, 30, true, false},
		{"both_groups_unlearned", 30, 31, false, false},
	} {
		t.Run("paired_"+tc.name, func(t *testing.T) {
			t.Setenv("DNFBRIDGE_BUFF_GROUP_SYNC", "on")
			t.Setenv("DNFBRIDGE_TAG_BUFF_GROUP_SYNC", "on")
			s, p, g := tagSkillStateFixture(t)
			ctx := context.Background()
			if err := g.Inventory.Save(ctx, repo.InventoryRecord{
				CharacterID: "60",
				Slots: map[string]repo.ItemStack{
					"0:21": {ItemID: 501, Count: 1},
					"0:22": {ItemID: 502, Count: 1},
				},
			}); err != nil {
				t.Fatal(err)
			}
			// 先走真实事务登记双组，确保两件物品均带真实拥有实例。
			if err := buffswap.ApplyCurrentGroup(ctx, g, "60", p.accountID, 0, buffswap.Command{
				Skill: tc.group0, Slot: 12, List: 0, Index: 21,
			}); err != nil {
				t.Fatal(err)
			}
			if err := buffswap.ApplyCurrentGroup(ctx, g, "60", p.accountID, 1, buffswap.Command{
				Skill: tc.group1, Slot: 12, List: 0, Index: 22,
			}); err != nil {
				t.Fatal(err)
			}
			beforeSettings, found, err := g.Settings.Load(ctx, buffswap.Scope("60"))
			if err != nil || !found {
				t.Fatalf("load settings before: found=%t err=%v", found, err)
			}
			if err := s.handleCurrentTagTournamentEnter(p, []byte{byte(tagtournament.Normal)}); err != nil {
				t.Fatal(err)
			}
			if p.tagTournamentBattle == nil || p.tagTournamentBattle.prepared == nil {
				t.Fatalf("%s: 双组未学技能仍被拒绝入场", tc.name)
			}
			body := p.tagTournamentBattle.prepared.skillState.buffSwap
			if len(body) == 0 || body[0] != 4 {
				t.Fatalf("%s: 双组总条目数错误: hex=%x", tc.name, body)
			}
			// 解析全部 4 个条目：actor0(group0, group1), actor1(group0, group1)
			off := 1
			type parsedGroup struct {
				selector byte
				skill    uint16
				count    byte
				itemID   uint32
			}
			var got []parsedGroup
			for off < len(body) {
				if len(body)-off < 4 {
					t.Fatalf("%s: 换装正文截断 off=%d len=%d", tc.name, off, len(body))
				}
				sel := body[off]
				sk := binary.LittleEndian.Uint16(body[off+1 : off+3])
				cnt := body[off+3]
				off += 4
				var itemID uint32
				for k := byte(0); k < cnt; k++ {
					if len(body)-off < 4+119 {
						t.Fatalf("%s: 换装物品行截断 off=%d len=%d", tc.name, off, len(body))
					}
					itemID = binary.LittleEndian.Uint32(body[off+6 : off+10])
					off += 4 + 119
				}
				got = append(got, parsedGroup{selector: sel, skill: sk, count: cnt, itemID: itemID})
			}
			if len(got) != 4 {
				t.Fatalf("%s: 解析组数=%d want=4", tc.name, len(got))
			}
			// actor1 group0 = got[2] (selector 1), actor1 group1 = got[3] (selector 1|0x80 = 129)
			g0, g1 := got[2], got[3]
			if g0.selector != 1 || g1.selector != 129 {
				t.Fatalf("%s: actor1 selector=%d/%d want 1/129", tc.name, g0.selector, g1.selector)
			}
			if tc.want0 {
				if g0.skill != tc.group0 || g0.count != 1 || g0.itemID != 501 {
					t.Fatalf("%s: group0 已学组未下发完整物品: %+v", tc.name, g0)
				}
			} else if g0.skill != 0 || g0.count != 0 {
				t.Fatalf("%s: group0 未学组未编码为空组: %+v", tc.name, g0)
			}
			if tc.want1 {
				if g1.skill != tc.group1 || g1.count != 1 || g1.itemID != 502 {
					t.Fatalf("%s: group1 已学组未下发完整物品: %+v", tc.name, g1)
				}
			} else if g1.skill != 0 || g1.count != 0 {
				t.Fatalf("%s: group1 未学组未编码为空组: %+v", tc.name, g1)
			}
			afterSettings, found, err := g.Settings.Load(ctx, buffswap.Scope("60"))
			if err != nil || !found || !reflect.DeepEqual(beforeSettings, afterSettings) {
				t.Fatalf("%s: 入场投影改写了原 buff_swap_native 存档: found=%t after=%+v err=%v", tc.name, found, afterSettings, err)
			}
		})
	}
}

func TestTagSkillStateFreezesCurrent1426RegistrationInBothDispatchers(t *testing.T) {
	t.Setenv(buffSwapReapplyEnv, "on")
	for _, transport := range []string{"legacy", "upper"} {
		t.Run(transport, func(t *testing.T) {
			s, p, g := tagSkillStateFixture(t)
			tagPlayChallenge(t, s, p, tagtournament.Normal)
			before, _, _ := g.Settings.Load(context.Background(), buffswap.Scope("29"))
			p.conn.(*bufferConn).write.Reset()
			var handled bool
			var err error
			if transport == "legacy" {
				handled, err = currentGameplayModules.DispatchLegacy(s, p, currentBuffSwapRegistrationID, []byte{10, 0, 0, 45, 255, 255})
			} else {
				handled, err = currentGameplayModules.DispatchUpper(s, p, currentBuffSwapRegistrationID, dnfproto.DefaultChannelClassification, []byte{10, 0, 0, 45, 255, 255})
			}
			if !handled || err != nil || p.conn.(*bufferConn).write.Len() != 0 {
				t.Fatal("当前换装登记没有由比赛限制静默接管", handled, err)
			}
			after, _, _ := g.Settings.Load(context.Background(), buffswap.Scope("29"))
			if !reflect.DeepEqual(before, after) {
				t.Fatal("比赛中改写换装配置")
			}
			p.tagTournamentBattle = nil
			if handled, _ := s.rejectCurrentTagTournamentMutation(p, gameplayRequest{Opcode: currentBuffSwapRegistrationID, Classification: dnfproto.DefaultChannelClassification}); handled {
				t.Fatal("休息室仍限制登记")
			}
			p.dungeon.runtime = nil
			if _, err := s.handleCurrentBuffSwap1426Command(p, currentBuffSwapRegistrationID, []byte{10, 0, 0, 45, 255, 255}); err != nil {
				t.Fatal(err)
			}
			after, _, _ = g.Settings.Load(context.Background(), buffswap.Scope("29"))
			if reflect.DeepEqual(before, after) {
				t.Fatal("合法对照请求没有移除换装，限制测试未覆盖真实写入")
			}
		})
	}
}

func TestTagSkillStateAvatarIncludesBothNativeExtensionBlocks(t *testing.T) {
	s, p, g := tagSkillStateFixture(t)
	ctx := context.Background()
	if err := g.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: "60", Slots: map[string]repo.ItemStack{"1:50": {ItemID: 601, Count: 1}}}); err != nil {
		t.Fatal(err)
	}
	saved := buffswap.State{WireProfile: buffswap.CurrentWireProfile, Skill: 10, Slots: map[byte]buffswap.Binding{13: {List: 1, Index: 50, ItemID: 601}}}
	raw, _ := json.Marshal(saved)
	if err := g.Settings.Save(ctx, repo.SettingsRecord{Scope: buffswap.Scope("60"), Values: map[string]string{"state": string(raw)}}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.prepareCurrentTagTournamentCharacters(ctx, p, p.tagTournamentSentRosterCharactersForTest(t, g))
	if err != nil {
		t.Fatal(err)
	}
	state, err := s.prepareCurrentTagTournamentSkillState(ctx, p, rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.buffSwap) != 263 || !bytes.Equal(state.buffSwap[len(state.buffSwap)-8:], make([]byte, 8)) {
		t.Fatal("装扮扩展块截断或多写", len(state.buffSwap))
	}
	if target := os.Getenv("DNFBRIDGE_TAG_SKILL_STATE_FIXTURES"); target != "" {
		raw, _ := json.Marshal(map[string]any{"buff_swap": state.buffSwap})
		if err := os.WriteFile(target+".avatar", raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
