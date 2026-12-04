package dnfbridge

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/profession"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	"longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

// Drives the real finish handler with the supplied PVF's class/awakening quests.
func TestRealPVFSwordGhostActualFinish(t *testing.T) {
	want := realSwordGhostExpectation(t)
	ctx := context.Background()
	s := New(nil)
	s.options.pvfPath = os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	s.options.lowMemory = true
	s.options.accountPrefix = defaultAccountPrefix
	s.options.gameUpperBodyCodec = gameUpperBodyCodecPlain
	s.packetLogDisabled.Store(true)
	for _, load := range []func(context.Context) error{s.preloadInitialEquipmentIndex, s.preloadPVFItemCatalog, s.preloadSkillCatalog, s.preloadProfessionProfiles, s.preloadQuestCatalog} {
		if err := load(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if !want {
		for _, id := range []int64{7104, 7102} {
			if _, ok := s.questCatalog.Find(id); ok {
				t.Errorf("Pack A unexpectedly has quest %d", id)
			}
		}
		if s.professionProfiles.SwordGhostEnabled() {
			t.Error("Pack A incorrectly enables sword ghost")
		}
		return
	}
	monsters, err := newPVFDungeonMonsterCatalog(s.initialEquipmentArchive)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = monsters.DropCatalog(); err != nil {
		t.Fatal(err)
	}
	s.dungeonMonsterTable = monsters
	for _, tc := range []struct {
		id            int64
		before, after byte
		kind          profession.Kind
		chain         byte
	}{{7104, 0, 5, profession.KindClassChange, 1}, {7102, 5, 0x15, profession.KindAwakening, 2}} {
		t.Run(fmt.Sprint(tc.id), func(t *testing.T) {
			r := memory.NewMemoryGroup()
			settlement := &round6RealChainSettlement{inner: r.CharacterSettlement}
			r.CharacterSettlement = settlement
			s.repositoryProvider = func() (repo.Group, bool) { return r, true }
			ch := repo.CharacterRecord{CharacterID: "19", AccountID: defaultAccountPrefix + "1", Name: "sword-test", Job: "0", Level: 90, Stats: map[string]int64{"exp": 0, "grow_type": int64(tc.before)}}
			if err := r.Character.Save(ctx, ch); err != nil {
				t.Fatal(err)
			}
			book := repo.QuestRecord{CharacterID: "19", States: map[int64]repo.QuestState{tc.id: {Status: "active", ProgressValue: 0, UpdatedAt: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)}}}
			if err := r.Quest.Save(ctx, book); err != nil {
				t.Fatal(err)
			}
			seed := repo.SkillRecord{CharacterID: "19", Skills: map[int64]repo.SkillState{46: {Level: 1, Enabled: true}}, Layouts: map[int]repo.SkillLayout{0: {0: 46}}, Points: repo.SkillPointState{TotalSP: 120, RemainingSP: 40, TotalTP: 12, RemainingTP: 4, SyncedLevel: 90}}
			if err := r.Skill.Save(ctx, seed); err != nil {
				t.Fatal(err)
			}
			if err := r.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: "19", Slots: map[string]repo.ItemStack{}}); err != nil {
				t.Fatal(err)
			}
			if err := r.Equipment.Save(ctx, repo.EquipmentRecord{CharacterID: "19"}); err != nil {
				t.Fatal(err)
			}
			d, ok := s.questCatalog.Find(tc.id)
			if !ok {
				t.Fatal("actual quest missing")
			}
			plan, err := s.questCatalog.PlanFinishReward(quest.CharacterEligibility{Level: 90, Job: 0, GrowType: int(tc.before)}, tc.id, ^uint16(0), false)
			if err != nil || !plan.HasProfession || plan.ProfessionRequest.Kind != tc.kind {
				t.Fatalf("actual reward plan: %+v %v", plan, err)
			}
			connection := &bufferConn{}
			session := &gameSession{conn: connection, connID: "sword-ghost-finish", selectedCharacterID: 19}
			body := make([]byte, quest.CurrentFinishQuestRequestBodySize)
			for offset, value := range map[int]uint16{0: uint16(dnfenum.CmdPacketFinishQuest), 2: uint16(tc.id), 4: ^uint16(0), 6: 1, 8: quest.CurrentFinishQuestObservedTailMarker} {
				binary.LittleEndian.PutUint16(body[offset:offset+2], value)
			}
			if err := s.handleCurrentFinishQuest(session, body); err != nil {
				t.Fatal(err)
			}
			if settlement.attempts != 1 || settlement.committed != 1 {
				t.Fatalf("settlement attempts=%d committed=%d", settlement.attempts, settlement.committed)
			}
			afterCh, _, _ := r.Character.Load(ctx, "19")
			afterSkill, _, _ := r.Skill.Load(ctx, "19")
			afterQuest, _, _ := r.Quest.Load(ctx, "19")
			if afterCh.Stats["grow_type"] != int64(tc.after) {
				t.Fatalf("grow=%d want=%d", afterCh.Stats["grow_type"], tc.after)
			}
			if state := afterQuest.States[tc.id]; state.Status != "completed" || state.Extra["reward_state"] != "granted" {
				t.Fatalf("quest state=%+v", state)
			}
			grants, ok := s.professionProfiles.FreeGrants(0, 5, tc.after>>4)
			if !ok {
				t.Fatal("missing actual grants")
			}
			swordCount := 0
			for _, grant := range grants {
				if afterSkill.Skills[int64(grant.SkillID)].Level < grant.Level {
					t.Errorf("missing grant=%+v", grant)
				}
			}
			for id, st := range afterSkill.Skills {
				if _, ok := s.skillCatalog.Find(0, uint16(id)); !ok {
					t.Errorf("committed skill %d has no real definition", id)
				}
				if id >= 281 && id <= 317 && st.Level > 0 {
					swordCount++
				}
			}
			if swordCount == 0 {
				t.Error("no sword ghost skills persisted")
			}
			packets := splitAllFinishBridgePackets(t, connection.write.Bytes())
			assertSwordGhostPublishedOrder(t, tc.id, packets, afterCh, afterSkill, tc.after, ch.Name)
			ack := packets[0].Body
			if len(ack) < 11 || ack[0] != 1 || binary.LittleEndian.Uint16(ack[1:3]) != uint16(tc.id) || ack[9] != tc.chain || ack[10] != plan.ProfessionRequest.GrowNumber {
				t.Fatalf("ACK mismatch: %x", ack)
			}
			if err := s.handleCurrentFinishQuest(session, body); err != nil {
				t.Fatal(err)
			}
			replayCh, _, _ := r.Character.Load(ctx, "19")
			replaySkill, _, _ := r.Skill.Load(ctx, "19")
			replayQuest, _, _ := r.Quest.Load(ctx, "19")
			if !reflect.DeepEqual(afterCh, replayCh) || !reflect.DeepEqual(afterSkill, replaySkill) || !reflect.DeepEqual(afterQuest, replayQuest) {
				t.Error("replayed finish changed persisted state")
			}
			t.Logf("quest=%d path=%s grow=%d->%d sword_skills=%d packets=%v replay_unchanged=true", tc.id, d.Path, tc.before, tc.after, swordCount, finishBridgePacketIDs(packets))
		})
	}
}

func assertSwordGhostPublishedOrder(
	t *testing.T,
	finishedQuestID int64,
	packets []dnfproto.ChannelPacket,
	committedCharacter repo.CharacterRecord,
	committedSkill repo.SkillRecord,
	newGrow byte,
	characterName string,
) {
	t.Helper()
	type anchor struct {
		label       string
		class       byte
		msgID       uint16
		mode        int
		wantExactly int
	}
	ack := round6RealChainIndex(packets, dnfproto.DefaultChannelClassification, uint16(dnfenum.CmdPacketFinishQuest))
	if ack != 0 {
		t.Fatalf("profession finish ACK index=%d want 0 (packets=%v)", ack, finishBridgePacketIDs(packets))
	}
	if count := round6RealChainCount(packets, dnfproto.DefaultChannelClassification, uint16(dnfenum.CmdPacketFinishQuest)); count != 1 {
		t.Fatalf("profession finish ACK count=%d want 1 (packets=%v)", count, finishBridgePacketIDs(packets))
	}
	order := []anchor{
		{label: "op2 mode0 identity", class: 0, msgID: uint16(dnfenum.CmdPacketSetUDPIPPort), mode: 0, wantExactly: 1},
		{label: "op37 character state", class: 0, msgID: currentDungeonCharacterStateMsgID, mode: -1, wantExactly: 1},
		{label: "op19 skill info", class: 0, msgID: currentSkillInfoMsgID, mode: -1, wantExactly: 1},
		{label: "op574 active snapshot", class: 0, msgID: currentActiveQuestSnapshotMsgID, mode: -1, wantExactly: 1},
		{label: "op356 clear/complete list", class: 0, msgID: currentClearQuestListMsgID, mode: -1, wantExactly: 1},
		{label: "op21 acceptable list", class: 0, msgID: currentAcceptableQuestListMsgID, mode: -1, wantExactly: 1},
	}
	previous := ack
	for _, item := range order {
		index := -1
		for i, packet := range packets {
			if packet.Header.Classification != item.class || packet.Header.MsgID != item.msgID {
				continue
			}
			if item.mode >= 0 && (len(packet.Body) == 0 || int(packet.Body[0]) != item.mode) {
				continue
			}
			index = i
			break
		}
		if index < 0 {
			t.Fatalf("missing %s (%d/%d) after %d: packets=%v", item.label, item.class, item.msgID, previous, finishBridgePacketIDs(packets))
		}
		if count := round6RealChainCount(packets, item.class, item.msgID); count != item.wantExactly {
			t.Fatalf("%s count=%d want %d: packets=%v", item.label, count, item.wantExactly, finishBridgePacketIDs(packets))
		}
		if index <= previous {
			t.Fatalf("%s index=%d must follow index=%d: packets=%v", item.label, index, previous, finishBridgePacketIDs(packets))
		}
		previous = index
	}

	// Personal-info carriers stay forbidden on the profession path: mode3 opens
	// the panel and mode1 rebuilds the whole actor view.
	for _, packet := range packets {
		if packet.Header.Classification != 0 ||
			packet.Header.MsgID != uint16(dnfenum.CmdPacketSetUDPIPPort) ||
			len(packet.Body) == 0 {
			continue
		}
		if packet.Body[0] == 1 || packet.Body[0] == 3 {
			t.Fatalf("profession finish emitted forbidden personal-info mode=%d: packets=%v", packet.Body[0], finishBridgePacketIDs(packets))
		}
	}

	// Mode0 identity carries the committed grow_type and owner, and the buff-swap
	// reapply may follow it; neither may re-read or fabricate the profession.
	identity := packets[round6RealChainIndex(packets, 0, uint16(dnfenum.CmdPacketSetUDPIPPort))]
	if body := identity.Body; len(body) < actorGrowByteStart(characterName)+1 ||
		body[0] != 0 ||
		binary.LittleEndian.Uint16(body[5+0x47:5+0x47+2]) != 19 ||
		body[actorGrowByteStart(characterName)] != newGrow {
		t.Fatalf("profession identity body=%x want committed owner=19 grow=%d name=%q", identity.Body, newGrow, characterName)
	}

	// op37 is the committed numeric state, not a stale projection.
	characterState := packets[round6RealChainIndex(packets, 0, currentDungeonCharacterStateMsgID)]
	if len(characterState.Body) != currentFinishLoadingCharacterStateBodySize {
		t.Fatalf("op37 body len=%d want %d", len(characterState.Body), currentFinishLoadingCharacterStateBodySize)
	}

	// op574 must no longer list the finished quest.
	active := packets[round6RealChainIndex(packets, 0, currentActiveQuestSnapshotMsgID)]
	if len(active.Body) < 4 {
		t.Fatalf("op574 body too short: %x", active.Body)
	}
	rowCount := int(binary.LittleEndian.Uint32(active.Body[:4]))
	if len(active.Body) != 4+rowCount*6 {
		t.Fatalf("op574 body len=%d count=%d body=%x", len(active.Body), rowCount, active.Body)
	}
	for offset := 4; offset < len(active.Body); offset += 6 {
		if binary.LittleEndian.Uint16(active.Body[offset:offset+2]) == uint16(finishedQuestID) {
			t.Fatalf("op574 still lists the completed quest %d: %x", finishedQuestID, active.Body)
		}
	}

	// op356 rebuilds the completed lookup for exactly the committed quest.
	clearQuest := packets[round6RealChainIndex(packets, 0, currentClearQuestListMsgID)]
	assertFinishBridgeClearQuestProjection(t, clearQuest, uint16(finishedQuestID))

	// op21 must not offer the completed quest again.
	acceptable := packets[round6RealChainIndex(packets, 0, currentAcceptableQuestListMsgID)]
	if len(acceptable.Body) < 4 || int(binary.LittleEndian.Uint32(acceptable.Body[:4])) != len(acceptable.Body)-4 {
		t.Fatalf("op21 protobuf length mismatch: %x", acceptable.Body)
	}
	_, messages := consumeCurrentSkillInfoFields(t, acceptable.Body[4:])
	if len(messages[4]) != 1 {
		t.Fatalf("op21 field4 rows=%d body=%x", len(messages[4]), acceptable.Body)
	}
	for _, questID := range consumePackedQuestIDs(t, messages[4][0]) {
		if questID == int32(finishedQuestID) {
			t.Fatalf("op21 still offers the completed quest %d", questID)
		}
	}
}
