package dnfbridge

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"testing"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/profession"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/skillcmd"
	"longheng.io/server/internal/modules/dnf/tagtournament"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

// Use the same two populated pages in town and in combat. A missing skill
// catalog or a locked second page must not make a rejection test pass.
func dungeonSkillScene(t *testing.T, id int64) (*Service, *gameSession, repo.Group) {
	t.Helper()
	s, p, r, skills := dojoSlotTestScene(t, 6)
	p.pvpRoom = nil
	p.townPositionSnapshot.AreaID = 0
	s.options.gameUpperClientBodyCodec = gameUpperClientBodyCodecPlain
	ctx := context.Background()
	const active = "[type]\n`[active]`\n[required level]\n1\n[maximum level]\n20\n" +
		"[skill fitness growtype]\n0\n[/skill fitness growtype]\n[purchase cost]\n10\n[/purchase cost]\n"
	source := initialEquipmentMemSource{
		profession.DefaultCharacterList: "0 `job0.chr`\n",
		"character/job0.chr":            "[initial value]\n[skill]\n46 1\n[/skill]\n[growtype 1]\n",
		"skill/skilllist.lst":           "0 `job0.lst`\n",
		"skill/job0.lst":                "46 `job0/a.skl`\n47 `job0/b.skl`\n",
		"skill/job0/a.skl":              active,
		"skill/job0/b.skl":              active,
	}
	catalog, err := buildSkillCatalogFromSource(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	s.skillCatalog = catalog
	s.professionProfiles, err = profession.LoadProfiles(ctx, source, catalog)
	if err != nil {
		t.Fatal(err)
	}
	s.initialEquipmentArchive = &platformpvf.Archive{}
	c, ok, err := r.Character.Load(ctx, "31")
	if err != nil || !ok {
		t.Fatal(err)
	}
	c.Level = 10
	c.Stats = map[string]int64{"skill_tree_index": 0, repo.CharacterGrowTypeStatKey: 0}
	if err := r.Character.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	skills.Points.SyncedLevel = c.Level
	skills.Trees.Other.Points.SyncedLevel = c.Level
	skills.Trees.Expanded = true
	if err := r.Skill.Save(ctx, skills); err != nil {
		t.Fatal(err)
	}
	if id != 0 {
		runtime := &runtimeDungeonState{}
		runtime.Dungeon.ID = id
		p.dungeon.mu.Lock()
		setSessionDungeonRuntimeLocked(p, runtime)
		p.dungeon.mu.Unlock()
	}
	return s, p, r
}

func dungeonSkillSend(t *testing.T, s *Service, p *gameSession, route string, op uint16, body []byte) []dnfproto.ChannelPacket {
	t.Helper()
	conn := p.conn.(*bufferConn)
	conn.write.Reset()
	var err error
	switch route {
	case "legacy":
		err = s.handleGameCommand(p, byte(dnfenum.GameCmdCommand), op, body)
	case "upper":
		frame, e := dnfproto.BuildChannelPacket(op, body, 0, dnfproto.DefaultChannelClassification)
		if e != nil {
			t.Fatal(e)
		}
		err = s.handleGameUpper(p, frame)
	case "aligned":
		var handled bool
		handled, err = s.handleAlignedGameCommand(p, byte(dnfenum.GameCmdCommand), op, body)
		if !handled {
			t.Fatalf("op%d not handled", op)
		}
	default:
		t.Fatal(route)
	}
	if err != nil {
		t.Fatal(err)
	}
	return splitAllCurrentGameServerUpperPackets(t, conn.write.Bytes())
}

func dungeonSkillSnapshot(t *testing.T, r repo.Group) (repo.CharacterRecord, repo.SkillRecord) {
	t.Helper()
	c, ok, err := r.Character.Load(context.Background(), "31")
	if err != nil || !ok {
		t.Fatal(err)
	}
	a, ok, err := r.Skill.Load(context.Background(), "31")
	if err != nil || !ok {
		t.Fatal(err)
	}
	return c, a
}

func checkDungeonSkillFailure(t *testing.T, packets []dnfproto.ChannelPacket, op uint16, code byte) {
	t.Helper()
	if len(packets) != 1 || packets[0].Header.Classification != 1 || packets[0].Header.MsgID != op || !bytes.Equal(packets[0].Body, []byte{0, code}) {
		for _, p := range packets {
			t.Logf("class%d/op%d body prefix %x", p.Header.Classification, p.Header.MsgID, p.Body[:min(4, len(p.Body))])
		}
		t.Fatalf("want only class1/op%d 00 %02x", op, code)
	}
}

func TestDungeonSkillTreeCombat(t *testing.T) {
	for _, id := range []int64{5097, 5098, 3570, 3571, 3572, 315, 210, 5054, 4953, 310, 316, 11008, 5115, 8500, 5000} {
		for _, route := range []string{"legacy", "upper"} {
			t.Run(fmt.Sprintf("%d/%s", id, route), func(t *testing.T) {
				s, p, r := dungeonSkillScene(t, id)
				c, a := dungeonSkillSnapshot(t, r)
				packets := dungeonSkillSend(t, s, p, route, 260, []byte{0, 0, 0, 0, 0})
				after, b := dungeonSkillSnapshot(t, r)
				if !reflect.DeepEqual(c, after) || !reflect.DeepEqual(a, b) {
					t.Errorf("persisted tree changed: active=%d index=%d", b.Trees.Active, after.Stats["skill_tree_index"])
				}
				checkDungeonSkillFailure(t, packets, 260, 19)
			})
		}
	}
}

func TestDungeonSkillRejectsBeforeRepositoryAccess(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   uint16
		body []byte
		code byte
	}{
		{"switch", 260, []byte{0, 0, 0, 0, 0}, 19},
		{"reset", 491, []byte{0, 0}, 1},
		{"refund", 29, []byte{0, 1, 47, 0, 1, 1, 0}, 1},
		{"mixed", 29, []byte{0, 2, 46, 0, 0, 1, 47, 0, 2, 1, 0}, 1},
		{"truncated", 29, []byte{0, 1, 47}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, r := dungeonSkillScene(t, 5097)
			c, a := dungeonSkillSnapshot(t, r)
			calls := 0
			s.repositoryProvider = func() (repo.Group, bool) { calls++; return r, true }
			packets := dungeonSkillSend(t, s, p, "aligned", tc.op, tc.body)
			after, b := dungeonSkillSnapshot(t, r)
			if calls != 0 || !reflect.DeepEqual(c, after) || !reflect.DeepEqual(a, b) {
				t.Errorf("blocked mutation reached repository: %d calls", calls)
			}
			checkDungeonSkillFailure(t, packets, tc.op, tc.code)
		})
	}
}

func TestDungeonSkillPermittedInCombat(t *testing.T) {
	for _, tc := range []struct {
		op   uint16
		body []byte
	}{
		{29, []byte{0, 1, 46, 0, 0, 1, 0}},
		{28, []byte{0, 7, 6, 255, 255, 255, 255, 0}},
		{331, []byte{1, 46, 0, 1, 4}},
		{332, nil},
	} {
		t.Run(fmt.Sprint(tc.op), func(t *testing.T) {
			s, p, r := dungeonSkillScene(t, 5097)
			packets := dungeonSkillSend(t, s, p, "aligned", tc.op, tc.body)
			if len(packets) != 1 || packets[0].Header.Classification != 1 || packets[0].Header.MsgID != tc.op ||
				len(packets[0].Body) == 0 || packets[0].Body[0] != 1 {
				t.Fatalf("expected single successful ACK: %+v", packets)
			}
			_, a := dungeonSkillSnapshot(t, r)
			if tc.op == 29 && a.Skills[46].Level != 2 {
				t.Fatal("upgrade not saved")
			}
			if tc.op == 28 && a.Layouts[0][198] != 46 {
				t.Fatal("slot change not saved")
			}
		})
	}
}

func TestDungeonSkillTown(t *testing.T) {
	t.Setenv("DNFBRIDGE_SKILL_REFUND_REQUIRE_WATER", "0")
	for _, tc := range []struct {
		name string
		op   uint16
		body []byte
	}{
		{"switch", 260, []byte{0, 0, 0, 0, 0}},
		{"refund", 29, []byte{0, 1, 47, 0, 1, 1, 0}},
		{"reset", 491, []byte{0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, r := dungeonSkillScene(t, 5097)
			p.dungeon.mu.Lock()
			setSessionDungeonRuntimeLocked(p, nil)
			p.dungeon.mu.Unlock()
			packets := dungeonSkillSend(t, s, p, "aligned", tc.op, tc.body)
			if len(packets) != 2 || packets[0].Header.Classification != 1 || packets[0].Header.MsgID != tc.op ||
				len(packets[0].Body) == 0 || packets[0].Body[0] != 1 ||
				packets[1].Header.Classification != 0 || packets[1].Header.MsgID != currentSkillInfoMsgID {
				t.Fatalf("town ACK/refresh: %+v", packets)
			}
			c, a := dungeonSkillSnapshot(t, r)
			switch tc.op {
			case 260:
				if !bytes.Equal(packets[0].Body, []byte{1, 1}) || a.Trees.Active != 1 || c.Stats["skill_tree_index"] != 1 {
					t.Fatal("switch not saved")
				}
				packets = dungeonSkillSend(t, s, p, "aligned", 260, []byte{1, 0, 0, 0, 0})
				c, a = dungeonSkillSnapshot(t, r)
				if len(packets) != 2 || packets[0].Header.MsgID != tc.op || !bytes.Equal(packets[0].Body, []byte{1, 0}) ||
					packets[1].Header.MsgID != currentSkillInfoMsgID || a.Trees.Active != 0 || c.Stats["skill_tree_index"] != 0 {
					t.Fatal("return switch not saved")
				}
			case 29:
				if a.Skills[47].Level != 1 {
					t.Fatal("refund not saved")
				}
			case 491:
				if a.Skills[47].Level != 0 || a.Skills[46].Level != 1 {
					t.Fatal("reset not saved")
				}
			}
		})
	}
}

func TestDungeonSkillTownDojo(t *testing.T) {
	s, p, r, _ := dojoSlotTestScene(t, 6)
	p.pvpRoom = nil
	if active, err := s.currentPVPDojoSkillsActive(p); !active || err != nil {
		t.Fatal("dojo fixture", err)
	}
	packets := dungeonSkillSend(t, s, p, "aligned", 260, []byte{0, 0, 0, 0, 0})
	a, err := skillcmd.PrepareDojoSkills(context.Background(), r, p.accountID, "31")
	if err != nil || len(packets) != 2 || !bytes.Equal(packets[0].Body, []byte{1, 1}) || packets[1].Header.MsgID != 19 || a.Trees.Active != 1 {
		t.Fatal("town dojo switch", err)
	}
}

func TestDungeonSkillTagTournament(t *testing.T) {
	for _, route := range []string{"legacy", "upper"} {
		t.Run(route, func(t *testing.T) {
			s, p, _, now := tagBattleBridgeFixture(t, tagtournament.Normal)
			tagBattleBridgeClear(t, s, p, now, false)
			checkDungeonSkillFailure(t, dungeonSkillSend(t, s, p, route, 260, []byte{0, 0, 0, 0, 0}), 260, 19)
		})
	}
}
