package dnfbridge

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestPrivateFeatureCombatInspectionUsesTargetAndDoesNotExposePresets(t *testing.T) {
	s, a, b, ac, _, _ := partyDungeonSyncFixture(t)
	q := make([]byte, 24)
	copy(q, "CFQ1")
	binary.LittleEndian.PutUint16(q[4:], 2)
	q[6] = 6
	binary.LittleEndian.PutUint16(q[16:], b.selectedCharacterID)
	if err := s.handlePrivateCombatInspection(a, 1, q); err != nil {
		t.Fatal(err)
	}
	frames := splitUpperFrames(t, ac.frames())
	if len(frames) != 1 || frames[0].msgID != privateClientFeaturesOpcode {
		t.Fatalf("inspection response missing: %d frames", len(frames))
	}
	body := frames[0].body
	if len(body) != 512 || body[6] != 6 || binary.LittleEndian.Uint32(body[16:]) != uint32(b.selectedCharacterID) {
		t.Fatal("inspection returned wrong identity")
	}
	if _, _, _, _, ok := ParseCharacterFameFromCFR1(body); !ok {
		t.Fatal("peer inspection missing FAM1 snapshot")
	}
	for i, v := range body[256:416] {
		if v != 0 {
			t.Fatalf("private presets or inventory leaked at %d", i+256)
		}
	}
	if binary.LittleEndian.Uint16(body[20:]) != 0 {
		t.Fatal("合法查看被拒")
	}
	copy(q[8:16], []byte("seqepoch"))
	other := &gameSession{selectedCharacterID: 101, channel: a.channel}
	s.bindGameSessionCharacter(other, 101)
	b.channel.ID++
	for _, id := range []uint16{0, a.selectedCharacterID, 65535, 101, b.selectedCharacterID} {
		binary.LittleEndian.PutUint16(q[16:], id)
		if err := s.handlePrivateCombatInspection(a, 1, q); err != nil {
			t.Fatal(err)
		}
		frames = splitUpperFrames(t, ac.frames())
		last := frames[len(frames)-1]
		want := make([]byte, 512)
		copy(want, "CFR1")
		copy(want[4:16], q[4:16])
		binary.LittleEndian.PutUint32(want[16:], uint32(id))
		want[20] = 2
		if last.msgID != privateClientFeaturesOpcode || !bytes.Equal(last.body, want) {
			t.Fatalf("目标%d未返回无快照的拒绝应答", id)
		}
	}
	before := len(ac.frames())
	binary.LittleEndian.PutUint16(q[16:], b.selectedCharacterID)
	q[18] = 1
	if err := s.handlePrivateCombatInspection(a, 1, q); err != nil {
		t.Fatal(err)
	}
	if len(ac.frames()) != before {
		t.Fatal("malformed target request accepted")
	}
}
