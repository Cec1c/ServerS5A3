package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"strconv"
	"testing"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	pvp "longheng.io/server/internal/modules/dnf/pvp"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

func TestPVPForfeitSettlementAndRankPackets(t *testing.T) {
	for _, tc := range []struct {
		scenario  string
		channelID int
	}{
		{"leave", 191}, {"disconnect", 191}, {"retry", 191}, {"trap", 191}, {"manual", 191},
		{"leave", 501}, {"disconnect", 501}, {"retry", 501}, {"trap", 501}, {"manual", 501},
	} {
		scenario := tc.scenario
		t.Run(scenario+"/"+strconv.Itoa(tc.channelID), func(t *testing.T) {
			ctx := context.Background()
			s := pvpRoomTestService(t)
			s.questCatalog = buildPVPResultQuestCatalog(t)
			s.pvpDailyCatalog.MissionRewardExperience = []uint32{10000, 10000, 10000}
			s.pvpDailyCatalog.Pools[0][0].Target = 1
			queue := newFakeCurrentDungeonDeathTimerQueue()
			s.gameplayTimers = queue
			room := &currentPVPRoom{id: 1, channelID: tc.channelID, battleMode: 2, matchingToken: 1, started: true, seatState: [8]byte{1, 2}, match: &currentPVPMatch{startedAt: s.gameplayNow(), winner: 255}}
			s.pvpRooms = map[uint16]*currentPVPRoom{1: room}
			for i, id := range []uint16{29, 30} {
				g := &gameSession{conn: &bufferConn{}, accountID: "pvp-" + strconv.Itoa(int(id)), selectedCharacterID: id, channel: s.catalog.Channels()[1], pvpRoom: room}
				g.channel.ID = room.channelID
				g.channel.Type = 8
				if scenario == "manual" {
					g.channel.Type = 24
					room.matchingToken = 0
				}
				room.members[i] = &currentPVPMember{session: g, characterID: id}
			}
			winner, loser := room.members[0].session, room.members[1].session
			repos, _ := s.repositoryGroup()
			c, _, _ := repos.Character.Load(ctx, "29")
			c.Stats[pvp.GradeKey], c.Stats[pvp.ExperienceKey] = 1, 16500
			gain := uint32(11000)
			if scenario == "manual" {
				c.Stats[pvp.ExperienceKey] = 26900
				gain = 450
			}
			if err := repos.Character.Save(ctx, c); err != nil {
				t.Fatal(err)
			}
			if err := repos.Quest.Save(ctx, repo.QuestRecord{CharacterID: "29", States: map[int64]repo.QuestState{
				349: {Status: "active", ProgressValue: 1}, 6688: {Status: "active", ProgressValue: 3},
			}}); err != nil {
				t.Fatal(err)
			}
			if err := s.handleCurrentSetQuestTrigger(winner, []byte{33, 0, 93, 1, 0, 0}); err != nil {
				t.Fatal(err)
			}
			rejected := totalTestPackets(t, winner)
			if len(rejected) != 1 || rejected[0].Header.MsgID != 33 || rejected[0].Body[0] != 0 {
				t.Fatal("forged op33 did not fail", rejected)
			}
			match := room.match
			switch scenario {
			case "leave", "manual":
				if err := s.handleSetPVPSeatState(loser, []byte{1, 0xfe}, "test"); err != nil {
					t.Fatal(err)
				}
			case "trap":
				body := []byte{30, 0, 0xcd, 0xab, 0, 100, 0}
				if err := s.handleCurrentPVPDeath(loser, body); err != nil {
					t.Fatal(err)
				}
				if !match.dead[1] || match.kills[0] != 0 || !match.resultSent {
					t.Fatal("unknown killer swallowed death or gave an unproven kill")
				}
				s.closeCurrentPVPSession(loser)
			case "retry":
				catalog := s.questCatalog
				s.questCatalog = nil
				s.questCatalogLoadErr = errors.New("injected catalog failure")
				s.closeCurrentPVPSession(loser)
				if room.match != match || match.resultSent || !match.settlementPending || len(queue.tasks) != 1 {
					t.Fatal("dropped pending settlement")
				}
				ch, _, _ := repos.Character.Load(ctx, "29")
				if ch.Stats[pvp.WinsKey] != 0 || ch.Stats[pvp.GradeKey] != 1 {
					t.Fatal("partial commit")
				}
				s.questCatalog = catalog
				s.questCatalogLoadErr = nil
				retry := queue.tasks[0].callback
				retry(s.gameplayNow())
				retry(s.gameplayNow())
			default:
				s.closeCurrentPVPSession(loser)
			}
			s.closeCurrentPVPSession(loser)
			if len(s.pvpRooms) != 0 || winner.pvpRoom != nil || loser.pvpRoom != nil || !match.resultSent || match.winner != 0 {
				t.Fatal("forfeit did not settle and close")
			}
			ch, _, _ := repos.Character.Load(ctx, "29")
			lost, _, _ := repos.Character.Load(ctx, "30")
			quests, _, _ := repos.Quest.Load(ctx, "29")
			if ch.Stats[pvp.GradeKey] != 2 || quests.States[349].ProgressValue != 0 || quests.States[349].Extra["reward_state"] != "pending" {
				t.Fatalf("rank state: %+v %+v", ch.Stats, quests)
			}
			if scenario != "manual" && (ch.Stats[pvp.WinsKey] != 1 || lost.Stats[pvp.LossesKey] != 1 || ch.Stats[pvp.ExperienceKey] != 27500 || quests.States[6688].ProgressValue != 2) {
				t.Fatal("missing or duplicate ranked settlement", ch.Stats, lost.Stats, quests)
			}
			var result, after, questFrame, info, town int
			for i, packet := range totalTestPackets(t, winner) {
				b := packet.Body
				switch packet.Header.MsgID {
				case 46:
					if scenario == "trap" && !bytes.Equal(b, []byte{1, 255}) {
						t.Fatalf("trap %x", b)
					}
				case 47:
					if result != 0 || b[0] != 0 || b[5] != 2 || binary.LittleEndian.Uint32(b[6:]) != gain || binary.LittleEndian.Uint32(b[26:]) != uint32(ch.Stats[pvp.RankPointKey]) {
						t.Fatalf("result row %x", b)
					}
					result = i + 1
				case 48:
					if result != 0 && b[20] == 2 && binary.LittleEndian.Uint32(b[22:]) == 1 {
						after = i + 1
					}
				case 574:
					if bytes.Contains(b, []byte{93, 1, 0, 0, 0, 0}) {
						questFrame = i + 1
					}
				case uint16(dnfenum.CmdPacketSetUDPIPPort):
					if b[0] == 3 {
						if tc.channelID > 255 {
							t.Fatal("unexpected mode 3 on oversized channel")
						}
						if len(b) < 5 || int(b[4]) != tc.channelID {
							t.Fatalf("mode 3 owner does not match channel %d", tc.channelID)
						}
						info = i + 1
					}
				case currentSceneTransitionMsgID:
					town = i + 1
				case 506:
					t.Fatal("settled match reported matching failure")
				}
			}
			if result == 0 || after <= result || questFrame <= after || town <= questFrame {
				t.Fatalf("expected op47 op48 op574 town, got positions %d %d %d %d", result, after, questFrame, town)
			}
			if tc.channelID <= 255 && (info <= questFrame || town <= info) {
				t.Fatalf("expected op574 userinfo town, got positions %d %d %d", questFrame, info, town)
			}
		})
	}
}
