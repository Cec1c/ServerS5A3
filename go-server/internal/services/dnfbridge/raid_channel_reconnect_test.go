package dnfbridge

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"testing"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfonlineevent "longheng.io/server/internal/modules/dnf/onlineevent"
	proto "longheng.io/server/internal/modules/dnf/protocol"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
	dnftown "longheng.io/server/internal/modules/dnf/town"
	"longheng.io/server/internal/modules/dnf/worldmap"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestManualRaidReconnectCommitsTargetAndCompletesTownRoute(t *testing.T) {
	for _, target := range []channelcatalog.Channel{
		{ID: 23, Type: dnfenum.RaidChannelType, Group: "raid", Port: 10023},
		{ID: 241, Type: dnfenum.HiddenRaidType, Group: "luke_raid", Port: 10241},
	} {
		for _, withProbe := range []bool{true, false} {
			service, session, repositories := newChannelReconnectTest(t)
			service.options.currentClientVersion = "official-24.9"
			table, err := dnftown.Load(context.Background(), initialEquipmentMemSource{
				"town/town.lst":     "19 `anton.twn`\n32 `luke.twn`\n39 `ordinary.twn`\n",
				"town/anton.twn":    "[area]\n0 `Town/BattleShip/Gate_BattleShip.map`\n`[gate]` 474 234\n[/area]\n[area]\n2 `Town/BattleShip/BattleShip_Anton.map`\n`[dungeon gate]`\n27\n[/area]\n",
				"town/luke.twn":     "[area]\n0 `Town/Jelva_raid/Gate_Jelva.map`\n`[gate]` 474 234\n[/area]\n[area]\n2 `Town/Jelva_raid/2_Jelva_Waiting.map`\n`[dungeon gate]`\n32\n[/area]\n",
				"town/ordinary.twn": "[area]\n0 `Town/ordinary.map`\n`[normal]`\n[/area]\n",
			}, dnftown.Options{})
			if err != nil {
				t.Fatal(err)
			}
			service.townCatalog = table
			service.seriaRoomDoorMapReader = func(area dnftown.Area) (worldmap.Map, bool) {
				return worldmap.Map{VirtualMovableArea: []int64{100, 200, 400, 100}}, true
			}
			before, _, err := repositories.Character.Load(context.Background(), "29")
			if err != nil {
				t.Fatal(err)
			}
			// Use one assembled aggregate instead of the old fake Character repo
			// paired with a settlement transaction over a different memory repo.
			aggregate := dnfrepomemory.NewMemoryGroup()
			if err := aggregate.Character.Save(context.Background(), before); err != nil {
				t.Fatal(err)
			}
			account, found, err := repositories.Account.Load(context.Background(), before.AccountID)
			if err != nil || !found {
				t.Fatalf("load reconnect account found=%t err=%v", found, err)
			}
			if err := aggregate.Account.Save(context.Background(), account); err != nil {
				t.Fatal(err)
			}
			repositories.Account = aggregate.Account
			repositories.Character = aggregate.Character
			repositories.CharacterSettlement = aggregate.CharacterSettlement
			repositories.Quest = aggregate.Quest
			service.initialEquipmentArchive = reconnectLukeEntryArchiveForTest(t)
			service.questCatalog = nil
			service.questCatalogLoadErr = nil
			service.spendTimeCatalogState = &currentSpendTimeRuntimeCatalog{rewardItemIDs: currentSpendTimeJoustCatalogGoldenRewards, totalStageSeconds: 10800}
			service.spendTimeCatalogState.definition.ID = "2347"
			for i, itemID := range currentSpendTimeJoustCatalogGoldenRewards {
				service.spendTimeCatalogState.definition.Stages = append(service.spendTimeCatalogState.definition.Stages, dnfonlineevent.Stage{ID: string(rune('a' + i)), RequiredSeconds: uint64(2700 * (i + 1)), Items: []dnfonlineevent.ItemReward{{ItemID: int64(itemID), Count: 1}}})
			}

			if err := repositories.Quest.Save(context.Background(), dnfrepo.QuestRecord{CharacterID: "29", States: map[int64]dnfrepo.QuestState{2903: {Status: "completed"}}}); err != nil {
				t.Fatal(err)
			}
			service.repositoryProvider = func() (dnfrepo.Group, bool) { return repositories, true }
			session.channel = target
			session.residentChannel = channelcatalog.Channel{ID: 11, Type: 11, Port: 10011}
			session.connectionTownActorOwnerChannel = byte(target.ID)
			session.townActorOwnerChannel = byte(target.ID)
			primeCurrentSelectorRosterForTest(t, service, session)
			if withProbe {
				probe, err := proto.BuildChannelPacket(uint16(dnfenum.UpperMsgCharacterRoster), make([]byte, currentChannelReconnectProbeSize), 1, proto.DefaultChannelClassification)
				if err != nil {
					t.Fatal(err)
				}
				if err = service.handleGameUpper(session, probe); err != nil {
					t.Fatal(err)
				}
			}
			body := make([]byte, 2)
			binary.LittleEndian.PutUint16(body, 0)
			frame, err := proto.BuildChannelPacket(uint16(dnfenum.UpperMsgSelectCharacter), body, 2, proto.DefaultChannelClassification)
			if err != nil {
				t.Fatal(err)
			}
			if err = service.handleGameUpper(session, frame); err != nil {
				t.Fatalf("raid target=%d probe=%v: %v", target.ID, withProbe, err)
			}
			if session.residentChannel.ID != target.ID {
				t.Fatalf("raid target replaced by ordinary landing: %+v", session.residentChannel)
			}
			packets := splitAllCurrentGameServerUpperPackets(t, session.conn.(*bufferConn).write.Bytes())
			assertImmediateChannelReconnectOrder(t, packets, byte(target.ID), false)
			readyCount := 0
			for _, packet := range packets {
				if packet.Header.MsgID == currentRaidChannelReadyMsgID {
					readyCount++
					if packet.Header.Classification != 0 || len(packet.Body) != 1 || packet.Body[0] != 0 {
						t.Fatal("raid reconnect emitted incompatible ready notice")
					}
				}
			}
			if readyCount != 1 {
				t.Fatalf("raid reconnect ready notice count=%d, want exactly one", readyCount)
			}
			wantTown := int64(19)
			if target.Type == dnfenum.HiddenRaidType {
				wantTown = 32
			}
			projected, townID, areaID, row, _, err := service.currentChannelReconnectTownTransition(context.Background(), session, 29, before)
			if err != nil || int64(townID) != wantTown || areaID != 0 || row.Value1 != 474 || row.Value2 != 234 || projected.Stats["town_id"] != wantTown {
				t.Fatalf("raid entrance town=%d area=%d row=%+v err=%v", townID, areaID, row, err)
			}
			if session.channelReconnect || !session.sceneBootstrapTailSent {
				t.Fatal("raid reconnect did not finish")
			}
			after, _, err := repositories.Character.Load(context.Background(), "29")
			if err != nil {
				t.Fatal(err)
			}
			if after.Stats["town_id"] != wantTown || after.Stats["area_id"] != 0 || after.Stats["pos_x"] != 474 || after.Stats["pos_y"] != 234 {
				t.Fatal("raid landing was not durably committed for the subsequent door request")
			}
		}
	}
}

func TestManualRaidReconnectDoesNotChangeOrdinaryLoginPolicy(t *testing.T) {
	_, session, _ := newChannelReconnectTest(t)
	session.channel = channelcatalog.Channel{ID: 23, Type: dnfenum.RaidChannelType, Port: 10023}
	session.residentChannel = channelcatalog.Channel{ID: 11, Type: 11, Port: 10011}
	session.rosterRequested = true
	if markCurrentChannelReconnect(session, currentChannelReconnectProbeSize) || markCurrentChannelReconnectOnSelection(session) {
		t.Fatal("role selection mistaken for manual switch")
	}
	if session.residentChannel.ID != 11 {
		t.Fatal("ordinary login landing changed")
	}
	session.rosterRequested = false
	session.channel = channelcatalog.Channel{ID: 508, Type: dnfenum.HiddenRaidType}
	armCurrentChannelReconnect(session)
	if session.residentChannel.ID != 11 {
		t.Fatal("oversized raid owner silently truncated")
	}
}

// Synthetic NKPI fixture, containing only these seven UTF-16 text files:
// etc/enterablespecialchannel.etc: [anton] 12829 [luke] 2903 [fiendwar] 8641
// n_quest/quest.lst: 2903 `luke.qst`
// n_quest/luke.qst: [name] `Luke entry` [grade] `[epic]` [type] `[seeking]`
// etc/dimensiongate.etc: daily default enter count=5, extra=0
// etc/dungeonetc/dimensiondungeoninfo.etc: max daily enter count=10, extra=5, hidden boss weekly=3
// etc/dungeonetc/dungeonincountinfo.etc: account dungeon incount info=0 6062 10 0
// etc/dungeoncyclesystem.etc: empty [dungeon cycle]
// The latter four supply independent town-init counter projections.
// It exercises the real archive/rule/catalog readers without a player PVF.
func reconnectLukeEntryArchiveForTest(t *testing.T) *platformpvf.Archive {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString("pS6Xw/E282RckcP1XLoSk9nuboFOCWSyNZV0xLxrCFlJBgxubTPVLAYf7pjX8ZTBAgAAADoAAAAAAAAAAAAAAFQAAAADAAAAQgAAAFYAAAAAAAAAVAAAACAAAAADAAAAZgAAAHgAAAAAAAAAdAAAAHAAAAADAAAAiAAAAKwAAAAAAAAA5AAAAIQAAAADAAAAtAAAAOYAAAAAAAAAaAEAALQAAAADAAAABAEAADIBAAAAAAAAHAIAAFYAAAADAAAAUAEAAH4BAAAAAAAAcgIAAEIAAAADAAAAAAAAAAAAAABFR3SqwwAAAKJEbPw61/1/h08hsj/x1Y1BJQBy1dXICYjGplbceS1aw5M/TLtvx/FAltHfd2koHo1wz+N3dshgAVBEaN8EPjos1jRJhSJu06ecymXdydHm6mMHHLni2yB4SXPwi0V9tcJjN87OH+V3m/hQPfCCmgIAAABIdomQgNNM6xnoMUzWG6AW7428pMBoJ4/Mhx7+53sOGoDCJMolKlJY7LRhMLqOYks7F3aA0MF+hnFkDlj2/GjvyWtrnpz/uFoyxlI3xe1IyM/SMwqu/qsKC73daQSYSLEauLe3/mAoyik88GzVQ3xagJ4ynQ3UedD+MJDni/wr2T40XQrwB1OQ1ceHF1lLyPhVlr2432oze9WB2Hn8nSvwj3AtJy/roEDBsoBujAucETXJj6C9+2Wmsr/HYd/sKDFYcgUpTpl38UQpsZ3Iy9mzYshaFeq4Rkybrgfv8hglM0sl1SenB2DY0FS5NdhM6sG6r2ctIA1hqIl5q6Yw1dW1hwoH4gmMr5mESFyjT+Z6SiFTYY5Nx01ZajqA+w==")
	if err != nil {
		t.Fatal(err)
	}
	archive, err := platformpvf.OpenBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	return archive
}

func TestManualLukeReconnectRequiresSelectedCharacterQuest(t *testing.T) {
	for _, mode := range []string{"missing", "active", "other_character", "read_error", "wrong_owner", "completed"} {
		t.Run(mode, func(t *testing.T) {
			s, p, repos := newChannelReconnectTest(t)
			s.options.currentClientVersion = "official-24.9"
			s.initialEquipmentArchive = reconnectLukeEntryArchiveForTest(t)
			s.questCatalog = nil
			s.questCatalogLoadErr = nil
			group := dnfrepomemory.NewMemoryGroup()
			repos.Quest = group.Quest
			owner, status := "29", "completed"
			if mode == "other_character" {
				owner = "30"
			}
			if mode == "active" {
				status = "active"
			}
			if mode != "missing" {
				if err := repos.Quest.Save(context.Background(), dnfrepo.QuestRecord{CharacterID: owner, States: map[int64]dnfrepo.QuestState{2903: {Status: status}}}); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "read_error" || mode == "wrong_owner" {
				repos.Quest = lukeSelectionFaultQuest{QuestRepository: repos.Quest, wrongOwner: mode == "wrong_owner"}
			}
			s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }
			p.channel = channelcatalog.Channel{ID: 241, Type: dnfenum.HiddenRaidType}
			character, found, err := repos.Character.Load(context.Background(), "29")
			if err != nil || !found {
				t.Fatalf("character found=%t err=%v", found, err)
			}
			if got := s.currentLukeChannelSelectionAllowed(context.Background(), p, character); got != (mode == "completed") {
				t.Fatalf("admission=%t mode=%s", got, mode)
			}
		})
	}
}
