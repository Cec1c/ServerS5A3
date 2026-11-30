package dnfbridge

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	oe "longheng.io/server/internal/modules/dnf/onlineevent"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

type continuityProjectionOnlyCharacter struct {
	repo.CharacterRepository
	repo.CharacterExtraStatsReader
}

func (c continuityProjectionOnlyCharacter) Load(context.Context, string) (repo.CharacterRecord, bool, error) {
	return repo.CharacterRecord{}, false, fmt.Errorf("unexpected full character load")
}

type continuityUnexpectedCera struct{ repo.CeraShopAssetUnitOfWork }

func (c continuityUnexpectedCera) WithinCeraShopAssets(context.Context, string, string, string, func(repo.AccountRepository, repo.CharacterRepository, repo.InventoryRepository, repo.EquipmentRepository, repo.SettingsRepository) error) error {
	return fmt.Errorf("unexpected activation transaction after migration")
}

func TestEpicContinuityBridgeWarmProjectionAvoidsFullCharacterAndActivation(t *testing.T) {
	s, session, conn, _ := seedEpicBridge(t)
	g, _ := s.repositoryGroup()
	character, _, err := g.Character.Load(nil, "1")
	if err != nil {
		t.Fatal(err)
	}
	projection, ok := g.Character.(repo.CharacterExtraStatsReader)
	if !ok {
		t.Fatal("fixture lacks narrow projection")
	}
	g.Character = continuityProjectionOnlyCharacter{g.Character, projection}
	g.CeraShopAssets = continuityUnexpectedCera{g.CeraShopAssets}
	s.repositoryProvider = func() (repo.Group, bool) { return g, true }
	conn.write.Reset()
	if err := s.sendCurrentEpicState(session); err != nil {
		t.Fatal(err)
	}
	packet, _ := splitGameServerUpperPacket(t, conn.write.Bytes())
	if packet.Header.MsgID != 1455 || binary.LittleEndian.Uint32(packet.Body) != 18000 {
		t.Fatal(packet)
	}
	if _, err := s.currentEpicCampaignForEntry(session, &runtimeDungeonState{AccountID: character.AccountID, Character: character}); err != nil {
		t.Fatal(err)
	}
}

func TestEpicContinuityBridgeRestoresBothBarsAfterRollover(t *testing.T) {
	for _, panel := range []string{"invitations", "days"} {
		t.Run(panel, func(t *testing.T) {
			s, session, _, conn := prepareMonthlyBridge(t)
			now := time.Date(2026, 11, 26, 15, 0, 0, 0, oe.ChinaCalendar)
			clock := newFakeCurrentDungeonDeathTimerQueue()
			clock.now = now
			s.gameplayTimers = clock
			enableSemesterRoute(t, s, true)
			g, _ := s.repositoryGroup()
			start := time.Date(2026, 11, 26, 6, 0, 0, 0, oe.ChinaCalendar)
			rolled := oe.EpicCampaign{Version: 1, Starts: start, Ends: start.AddDate(0, 0, 28), CreatedAt: now.Add(-time.Hour)}
			raw, _ := json.Marshal(rolled)
			if err := g.Settings.Save(nil, repo.SettingsRecord{Scope: oe.EpicCampaignScope, Values: map[string]string{"season": string(raw)}}); err != nil {
				t.Fatal(err)
			}
			ch, _, _ := g.Character.Load(nil, "1")
			ch.Level = 90
			if ch.Stats == nil {
				ch.Stats = map[string]int64{}
			}
			ch.Stats["event_epic_road_v1:20261028T220000Z:invitations"] = 3810
			ch.Stats["event_epic_road_v1:20261028T220000Z:claimed"] = 1
			ch.Stats[rolled.Key()+":invitations"] = 90
			old := "event_new_semester_v1:20261028T220000Z"
			ch.Stats[old+":day_bitmap"] = (1 << 21) - 1
			ch.Stats[old+":qualified_days"] = 21
			ch.Stats[old+":version"] = 1
			ch.Stats[old+":claim_bitmap"] = 1
			current := oe.SemesterJournalKey(rolled)
			ch.Stats[current+":day_bitmap"] = 1
			ch.Stats[current+":qualified_days"] = 1
			ch.Stats[current+":version"] = 1
			if err := g.Character.Save(nil, ch); err != nil {
				t.Fatal(err)
			}
			identity, ok := s.boundGameSessionCharacterSnapshot(session)
			if !ok {
				t.Fatal("missing bound character")
			}
			for attempt := 0; attempt < 2; attempt++ {
				conn.write.Reset()
				if panel == "invitations" {
					if err := s.sendCurrentEpicState(session); err != nil {
						t.Fatal(err)
					}
					packet, _ := splitGameServerUpperPacket(t, conn.write.Bytes())
					if packet.Header.MsgID != 1455 || binary.LittleEndian.Uint32(packet.Body) != 3900 || binary.LittleEndian.Uint32(packet.Body[4:]) != 1 {
						t.Fatalf("old and new invitation progress not retained: %+v", packet)
					}
				} else {
					if err := s.sendCurrentSemesterCumulative(session, identity); err != nil {
						t.Fatal(err)
					}
					packet, _ := splitGameServerUpperPacket(t, conn.write.Bytes())
					if packet.Header.MsgID != 654 || packet.Body[0] != 22 || packet.Body[2] != 1 || binary.LittleEndian.Uint32(packet.Body[7:]) != 1 {
						t.Fatalf("old and new day progress not retained: %+v", packet)
					}
				}
			}
			if monthlyMailCount(t, s, "1") != 0 {
				t.Fatal("restoring progress sent a reward")
			}
		})
	}
}
