package dnfbridge

import (
	"context"
	"encoding/binary"
	"testing"
)

// The same actor is being built for a peer while its own loop still needs
// its mode1 equipment refresh. Remote construction must neither clear nor
// replace those pending rows, even though the reader names that same actor.
func TestPartyLoadingPeerProjectionPreservesLocalEquipmentRefresh(t *testing.T) {
	s := &Service{options: options{gameUpperHeader: gameUpperHeaderServer16, gameUpperBodyCodec: gameUpperBodyCodecPlain}}
	conn := &bufferConn{}
	session := &gameSession{conn: conn, selectedCharacterID: 19}
	title, medal := currentItemListEntry{}, currentItemListEntry{}
	title.patchCore(13, 400330094, 1)
	binary.LittleEndian.PutUint16(title.data[0x61:0x63], 10001)
	binary.LittleEndian.PutUint16(title.data[0x63:0x65], 37)
	medal.patchCore(32, 100380058, 1)
	binary.LittleEndian.PutUint16(medal.data[101:103], 3)
	local := &csharpLegacyUserInfoReader{session: session, characterID: "19"}
	local.noteCurrentRandomTitleEnchantRow(title)
	local.noteCurrentGuardianGemRow(medal)
	savedTitle, savedMedal := session.pendingTitleEnchantRow, session.pendingGuardianGemRow
	if savedTitle == nil || savedMedal == nil {
		t.Fatal("local snapshots missing")
	}
	peer := &csharpLegacyUserInfoReader{ctx: withDungeonPartyPeerSkillPageTarget(context.Background(), 20), session: session, characterID: "19"}
	peer.resetCurrentRandomTitleEnchantRow()
	peer.resetCurrentGuardianGemRow()
	peer.noteCurrentRandomTitleEnchantRow(title)
	peer.noteCurrentGuardianGemRow(medal)
	if session.pendingTitleEnchantRow != savedTitle || session.pendingGuardianGemRow != savedMedal {
		t.Fatal("peer construction changed the local refresh snapshots")
	}
	if err := s.sendSelectedWornTitleEnchantRowRefresh(session, "local-loading"); err != nil {
		t.Fatal(err)
	}
	if err := s.sendSelectedActorGuardianGemRowRefresh(session, "local-loading"); err != nil {
		t.Fatal(err)
	}
	if session.pendingTitleEnchantRow != nil || session.pendingGuardianGemRow != nil || conn.write.Len() == 0 {
		t.Fatal("local refresh did not consume both original snapshots")
	}
}
