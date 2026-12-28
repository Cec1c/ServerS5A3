package dnfbridge

import (
	"bytes"
	"context"
	"encoding/hex"
	alignedcmd "longheng.io/server/internal/modules/dnf/alignedcmd"
	pvp "longheng.io/server/internal/modules/dnf/pvp"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/skillcmd"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPVPDojoResetPublishesLiveSkillWindowWithoutOverwritingOrdinaryPages(t *testing.T) {
	s := pvpRoomTestService(t)
	g := &gameSession{conn: &bufferConn{}, accountID: "pvp-29", selectedCharacterID: 29, channel: s.catalog.Channels()[1]}
	g.townPositionSnapshot = currentTownPositionSnapshot{CharacterID: 29, TownID: 10, AreaID: 4, PositionValid: true}
	g.townSceneReadyCharacterID = 29
	ctx := context.Background()
	r, _ := s.repositoryGroup()
	before, _, err := r.Skill.Load(ctx, "29")
	if err != nil {
		t.Fatal(err)
	}
	dojo, err := skillcmd.PrepareDojoSkills(ctx, r, g.accountID, "29")
	if err != nil {
		t.Fatal(err)
	}
	dojo.Skills = map[int64]repo.SkillState{46: {Level: 1, Enabled: true}}
	dojo.Points = repo.SkillPointState{TotalSP: 300, RemainingSP: 300}
	dojo.Layouts = map[int]repo.SkillLayout{0: {198: 46}, 1: {198: 46}}
	dojo.Trees.Other = repo.SkillProfile{Skills: map[int64]repo.SkillState{46: {Level: 2, Enabled: true}}, Points: repo.SkillPointState{TotalSP: 400, RemainingSP: 400}}
	if err := skillcmd.DojoRepositories(r, g.accountID, "29").CharacterSkills.WithinCharacterSkill(ctx, "29", func(store repo.SkillRepository) error {
		return store.Save(ctx, dojo)
	}); err != nil {
		t.Fatal(err)
	}
	result := alignedcmd.Result{Operation: "skill_init"}
	if err := s.sendAlignedPostAction(g, result, alignedcmd.PostActionRefreshSelectedActorSkills); err != nil {
		t.Fatal(err)
	}
	packet, rest := splitCurrentGameServerUpperPacketAuto(t, g.conn.(*bufferConn).write.Bytes())
	want, _, err := buildCurrentSceneSkillInfoBody(dojo, dojo.Layouts[0], nil)
	if err != nil || packet.Header.MsgID != currentSkillInfoMsgID || !bytes.Equal(packet.Body, want) || len(rest) != 0 {
		t.Fatalf("未使用道场数据刷新实际技能窗口: id=%d, rest=%d, err=%v", packet.Header.MsgID, len(rest), err)
	}
	after, _, err := r.Skill.Load(ctx, "29")
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatal("道场刷新改写普通技能")
	}
}

func TestPVPDojoSkillsWireUsesCurrentTwoPagesAndTwelveQuickSlots(t *testing.T) {
	record := repo.SkillRecord{Skills: map[int64]repo.SkillState{46: {Level: 2, Enabled: true}},
		Points:  repo.SkillPointState{RemainingSP: 91, RemainingTP: 9},
		Trees:   repo.SkillTreeState{Expanded: true, Other: repo.SkillProfile{Skills: map[int64]repo.SkillState{48: {Level: 1, Enabled: true}}, Points: repo.SkillPointState{RemainingSP: 92, RemainingTP: 10}}},
		Layouts: map[int]repo.SkillLayout{0: {198: 46}, 1: {150: 48}}}
	body, err := buildCurrentPVPDojoSkills(record)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := hex.DecodeString("01062e0002019c3000015b005c0009000a00")
	if !bytes.Equal(body, want) {
		t.Fatalf("现用道场技能布局: %x，期望 %x", body, want)
	}
	if dir := os.Getenv("DNF_PVP_DOJO_EXPORT"); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "道场技能1230.bin"), body, 0644); err != nil {
			t.Fatal(err)
		}
	}
	record.Layouts[0][204] = 46
	if _, err := buildCurrentPVPDojoSkills(record); err == nil {
		t.Fatal("允许超过204槽位")
	}
	delete(record.Layouts[0], 204)
	record.Points.RemainingSP = 65536
	if _, err := buildCurrentPVPDojoSkills(record); err == nil {
		t.Fatal("技能点发生u16截断")
	}
}

func TestPVPDojoModeRequiresOwnedCompletedScene(t *testing.T) {
	s, g, r, _ := dojoSlotTestScene(t, 6)
	if err := r.Quest.Save(context.Background(), completedWindbellQuestRecord("31")); err != nil {
		t.Fatal(err)
	}
	g.pvpRoom = nil
	g.channel.Group = "pvp"
	g.townPositionSnapshot = currentTownPositionSnapshot{}
	if err := s.handleCurrentPVPDojoSkillMode(g, []byte{1}); err != nil {
		t.Fatal(err)
	}
	if g.conn.(*bufferConn).write.Len() != 0 {
		t.Fatal("普通场景接受道场模式")
	}
	g.townPositionSnapshot = currentTownPositionSnapshot{CharacterID: 31, TownID: 10, AreaID: 4, PositionValid: true}
	g.townSceneReadyCharacterID = 31
	if err := s.handleCurrentPVPDojoSkillMode(g, []byte{1}); err != nil {
		t.Fatal(err)
	}
	packet, rest := splitCurrentGameServerUpperPacketAuto(t, g.conn.(*bufferConn).write.Bytes())
	if packet.Header.MsgID != 1229 || !bytes.Equal(packet.Body, []byte{1}) {
		t.Fatal("道场模式未持久化后通知")
	}
	skills, trailing := splitCurrentGameServerUpperPacketAuto(t, rest)
	if len(trailing) != 0 || skills.Header.MsgID != 19 || currentSkillInfoFirstTreeSlots(t, skills.Body)[6] != 47 {
		t.Fatal("复制后未保持PK技能页")
	}
	active, err := s.currentPVPDojoSkillsActive(g)
	if err != nil || active {
		t.Fatal("已退出临时加点仍写道场技能")
	}
}

func completedWindbellQuestRecord(id string) repo.QuestRecord {
	q := repo.QuestRecord{CharacterID: id, States: map[int64]repo.QuestState{}}
	for n := int64(2670); n <= 2674; n++ {
		q.States[n] = repo.QuestState{Status: "completed"}
	}
	return q
}

func TestPVPDojoReopensIncompleteOrdinaryTrainingWithLegacyChoice(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []int64{1, 2} {
		for _, activeID := range []int64{2672, 2674} {
			s, g, r, _ := dojoSlotTestScene(t, 6)
			g.pvpRoom = nil
			c, _, _ := r.Character.Load(ctx, "31")
			c.Stats = map[string]int64{pvp.DojoSkillModeKey: mode}
			if err := r.Character.Save(ctx, c); err != nil {
				t.Fatal(err)
			}
			q := completedWindbellQuestRecord("31")
			for n := activeID + 1; n <= 2674; n++ {
				delete(q.States, n)
			}
			q.States[activeID] = repo.QuestState{Status: "active", ProgressValue: 262657}
			for n := int64(2675); n <= 2678; n++ {
				q.States[n] = repo.QuestState{Status: "completed"}
			}
			if err := r.Quest.Save(ctx, q); err != nil {
				t.Fatal(err)
			}
			if err := s.sendCurrentPVPDojoSkillMode(g); err != nil {
				t.Fatal(err)
			}
			packet, rest := splitCurrentGameServerUpperPacketAuto(t, g.conn.(*bufferConn).write.Bytes())
			active, err := s.currentPVPDojoSkillsActive(g)
			saved, _, _ := r.Character.Load(ctx, "31")
			if err != nil || !active || packet.Header.MsgID != 1229 || !bytes.Equal(packet.Body, []byte{0}) || len(rest) != 0 || saved.Stats[pvp.DojoSkillModeKey] != mode {
				t.Fatalf("mode=%d quest=%d active=%v body=%x err=%v", mode, activeID, active, packet.Body, err)
			}
		}
	}
}
