package dnfbridge

import (
	"encoding/binary"
	"testing"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

func TestPVPPrivateCharacterSelectionRejectsNonPVPChannel(t *testing.T) {
	service, repos := newAccountRecordBootstrapFixture(t)
	service.options.currentClientVersion = "official-24.9"
	service.gameSessions = make(map[uint16]*gameSession)
	character, found, err := repos.Character.Load(t.Context(), "10")
	if err != nil || !found {
		t.Fatalf("load fixture character found=%t err=%v", found, err)
	}
	character.Stats[dnfrepo.PVPPrivateCharacterKey] = 1
	if err := repos.Character.Save(t.Context(), character); err != nil {
		t.Fatal(err)
	}
	session := newAccountRecordBootstrapSession()
	session.channel = channelcatalog.Channel{ServerID: 1, ID: 10, Type: 8, Group: "normal", Port: 10010}
	session.residentChannel = session.channel
	request := make([]byte, 11)
	binary.LittleEndian.PutUint32(request, 10)
	request[4] = 0
	request[10] = 0
	if err := service.sendSelectCharacterState(session, request); err != nil {
		t.Fatal(err)
	}
	if session.selectedCharacterID != 0 {
		t.Fatalf("private character selected on non-PVP channel: %d", session.selectedCharacterID)
	}
}
