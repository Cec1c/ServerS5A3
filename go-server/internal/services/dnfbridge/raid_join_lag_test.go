package dnfbridge

import (
	"encoding/binary"
	"fmt"
	"testing"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
)

func TestRaidJoinLagProjection(t *testing.T) {
	for route, channelType := range []byte{23, 32, 42} {
		for _, scenario := range []string{"control", "default", "same", "different", "missing", "suppressed"} {
			t.Run(fmt.Sprintf("%d/%s", channelType, scenario), func(t *testing.T) {
				switch scenario {
				case "control":
					t.Setenv("DNFBRIDGE_RAID_JOIN_DEFER_SAME_SCENE", "false")
				case "default":
					t.Setenv("DNFBRIDGE_RAID_JOIN_DEFER_SAME_SCENE", "")
				default:
					t.Setenv("DNFBRIDGE_RAID_JOIN_DEFER_SAME_SCENE", "true")
				}
				service, leader, applicant, leaderConn, applicantConn := prepareAccountFriendTest(t)
				leader.channel = channelcatalog.Channel{ID: 23, Type: channelType}
				applicant.channel = leader.channel
				leader.connectionTownActorOwnerChannel, applicant.connectionTownActorOwnerChannel = 23, 23
				if err := service.handleCurrentCreateRaid(leader, 664, currentRaidRequestFixture(byte(route), "raid", 0, 0, 0)); err != nil {
					t.Fatal(err)
				}
				state, found := service.runtimeRaidForMember(leader.selectedCharacterID)
				if !found {
					t.Fatal("missing raid")
				}
				for _, peer := range []*gameSession{leader, applicant} {
					row := &onlinePlayerInfo{Session: peer, CharacterID: peer.selectedCharacterID, TownID: 98, AreaID: 1}
					if peer == applicant {
						if scenario == "missing" {
							continue
						}
						if scenario == "different" {
							row.AreaID++
						}
						row.visualSuppressed = scenario == "suppressed"
					}
					service.onlinePlayers.EnterArea(row)
				}
				if err := service.handleGameCommand(applicant, 1, 820, currentRaidApplyFixture(leader.selectedCharacterID)); err != nil {
					t.Fatal(err)
				}
				leaderConn.write.Reset()
				applicantConn.write.Reset()
				if err := service.handleGameCommand(leader, 1, 11, currentRaidApprovalFixture(applicant.selectedCharacterID)); err != nil {
					t.Fatal(err)
				}
				delayed := scenario == "same" || scenario == "default"
				for index, conn := range []*bufferConn{leaderConn, applicantConn} {
					profiles, appearances := currentRaidProfileAndAppearanceFrameCounts(t, conn.write.Bytes())
					want := 1
					if delayed && index == 0 {
						want = 0
					}
					var sequence []string
					roster := 0
					for _, frame := range splitUpperFrames(t, conn.write.Bytes()) {
						sequence = append(sequence, fmt.Sprintf("%d:%d", frame.msgID, len(frame.body)))
						if frame.msgID == 591 && binary.LittleEndian.Uint32(frame.body[4:]) == 3 {
							roster++
						}
						if frame.msgID == 752 && len(frame.body) != 4+57*(index+1) {
							t.Fatal("wrong compact profile count")
						}
					}
					t.Logf("viewer=%d wire=%d msg:body=%v", index, conn.write.Len(), sequence)
					if roster != 1 || profiles != 1 || appearances != want {
						t.Fatalf("profiles=%d appearances=%d want=%d roster=%d", profiles, appearances, want, roster)
					}
				}
				request := []byte{2, 0, 0, 0, 0}
				binary.LittleEndian.PutUint32(request[1:], state.RaidKey)
				for attempt := 0; attempt < 2; attempt++ {
					leaderConn.write.Reset()
					if err := service.handleOnlineRequestRaidInfo(leader, request); err != nil {
						t.Fatal(err)
					}
					// Opening the raid roster UI must never burst full mode8 appearances;
					// compact NOTI 752 is already cached and inspections load mode8 on demand.
					profiles, appearances := currentRaidProfileAndAppearanceFrameCounts(t, leaderConn.write.Bytes())
					if profiles != 0 || appearances != 0 {
						t.Fatalf("query %d: profiles=%d appearances=%d want=0/0", attempt, profiles, appearances)
					}
				}
			})
		}
	}
}
