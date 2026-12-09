package dnfbridge

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	"longheng.io/server/internal/modules/dnf/adventuregroup"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	"longheng.io/server/internal/platform/db"
)

// Keep the production distinction between the initialization presence probe
// and a full equipment read, including when the latter fails.
type selectTownEquipmentReads struct {
	*db.MemoryStore[repo.EquipmentRecord]
	loads   int
	loadErr error
}

func (r *selectTownEquipmentReads) Exists(_ context.Context, id string) (bool, error) {
	_, found := db.ProjectMemoryRecord(r.MemoryStore, id, func(repo.EquipmentRecord) bool { return true })
	return found, nil
}

func (r *selectTownEquipmentReads) Load(ctx context.Context, id string) (repo.EquipmentRecord, bool, error) {
	r.loads++
	if r.loadErr != nil {
		return repo.EquipmentRecord{}, false, r.loadErr
	}
	return r.MemoryStore.Load(ctx, id)
}

func TestSelectTownCharacterEquipmentReads(t *testing.T) {
	stale := []repo.CharacterRosterEquipSummary{{Slot: 11, ItemIDOrIcon: 800011}}
	worn := repo.EquipmentEntry{SlotIndex: 12, ItemID: 900012}
	for _, tc := range []struct {
		name    string
		entries map[string]repo.EquipmentEntry
		loadErr error
		want    []repo.CharacterRosterEquipSummary
	}{
		{name: "worn", entries: map[string]repo.EquipmentEntry{"12": worn}, want: []repo.CharacterRosterEquipSummary{{Slot: 12, ItemIDOrIcon: 900012}}},
		{name: "empty"},
		{name: "equipment_read_failure", loadErr: errors.New("equipment unavailable"), want: stale},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			g := memory.NewMemoryGroup()
			s := &Service{repositoryProvider: func() (repo.Group, bool) { return g, true }}
			prepareTestCharacterInitialization(s, 15)
			ch := repo.CharacterRecord{CharacterID: "77", AccountID: "owner", Name: "hero", Job: "15", Level: 1}
			ch.Roster.Entry.EquipSummary = stale
			if err := g.Character.Save(ctx, ch); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ensureCharacterInitializationSnapshot(ctx, g, ch); err != nil {
				t.Fatal(err)
			}
			if err := g.Equipment.Save(ctx, repo.EquipmentRecord{CharacterID: ch.CharacterID, Entries: tc.entries}); err != nil {
				t.Fatal(err)
			}
			want, found, err := g.Character.Load(ctx, ch.CharacterID)
			if err != nil || !found {
				t.Fatalf("seed character found=%t err=%v", found, err)
			}
			want.Roster.Entry.EquipSummary = tc.want
			characters := &duplicateTownReadCharacterRepository{CharacterRepository: g.Character}
			equipment := &selectTownEquipmentReads{MemoryStore: g.Equipment.(*db.MemoryStore[repo.EquipmentRecord]), loadErr: tc.loadErr}
			g.Character, g.Equipment = characters, equipment

			id, name, got, ok := s.selectedCharacterForEnter(ctx, &gameSession{selectedCharacterID: 77})
			if !ok || id != 77 || name != ch.Name || !reflect.DeepEqual(got, want) {
				t.Fatalf("selected character id=%d name=%q found=%t record=%+v, want %+v", id, name, ok, got, want)
			}
			if characters.loads != 1 || equipment.loads != 1 {
				t.Fatalf("full reads: character=%d equipment=%d, want 1 each", characters.loads, equipment.loads)
			}
		})
	}
}

func TestSelectTownExpeditionRosterReads(t *testing.T) {
	withoutView := selectTownRosterReadsThroughTransition(t, false)
	withView := selectTownRosterReadsThroughTransition(t, true)
	if withoutView == 0 || withView != withoutView {
		t.Fatalf("town ListByAccount calls: without preselection view=%d, with view=%d; want the refresh to add zero", withoutView, withView)
	}
}

func selectTownRosterReadsThroughTransition(t *testing.T, preselect bool) int {
	t.Helper()
	ctx := context.Background()
	s, session, g := newTownMoveTest(t)
	s.options.currentClientVersion = "official-24.9"
	s.options.gameUpperHeader = gameUpperHeaderServer16
	s.options.gameUpperBodyCodec = gameUpperBodyCodecPlain
	s.adventureGroupTable = loadAdventureGroupTestTables(t)
	session.accountID, session.accountFromToken, session.loginPacketSeen = "dnf:1", true, true
	session.selectedCharacterID = 0
	ch, found, err := g.Character.Load(ctx, "29")
	if err != nil || !found {
		t.Fatalf("town character found=%t err=%v", found, err)
	}
	ch.Name, ch.Job, ch.Level = "hero", "0", 90
	ch.Stats["grow_type"] = 0x21
	ch.Stats[currentDungeonTutorialCompletedKey] = currentDungeonTutorialCompleteFlag
	if err := g.Character.Save(ctx, ch); err != nil {
		t.Fatal(err)
	}
	account := repo.AccountRecord{
		AccountID: session.accountID, RepresentAccountName: "group",
		Metadata: map[string]string{adventureGroupCreatedDateMetadataKey: "2026-07-16"},
	}
	if err := g.Account.Save(ctx, account); err != nil {
		t.Fatal(err)
	}
	sendUpper := func(op uint16, body []byte) {
		t.Helper()
		packet, err := dnfproto.BuildChannelPacket(op, body, 0, dnfproto.DefaultChannelClassification)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.handleGameUpper(session, packet); err != nil {
			t.Fatal(err)
		}
	}
	sendUpper(uint16(dnfenum.UpperMsgCharacterRoster), nil)
	if preselect {
		if err := s.handleCurrentAdventureExpeditionInfo(session, []byte{0}); err != nil {
			t.Fatal(err)
		}
		if member := session.currentAdventureExpeditionView.Members[byte(ch.Slot)]; member.Name != ch.Name {
			t.Fatalf("preselection member=%+v, want %q", member, ch.Name)
		}
	}
	sendUpper(uint16(dnfenum.UpperMsgSelectCharacter), []byte{29, 0})
	// A durable change between selection and town makes a replay of the
	// preselection member map distinguishable from the town's full state.
	ch, found, err = g.Character.Load(ctx, "29")
	if err != nil || !found || session.selectedCharacterID != 29 {
		t.Fatalf("selection id=%d found=%t err=%v", session.selectedCharacterID, found, err)
	}
	ch.Name = "updated"
	if err := g.Character.Save(ctx, ch); err != nil {
		t.Fatal(err)
	}
	wantBody, wantMembers, err := buildCurrentAdventureExpeditionRosterBody(adventuregroup.RuntimeState{}, []repo.CharacterRecord{ch}, account.AccountID, s.gameplayNow(), s.adventureGroupTable.Runtime())
	if err != nil || len(wantMembers) != 1 {
		t.Fatalf("fixture members=%+v err=%v", wantMembers, err)
	}
	characters := &selectionReadsFallbackCharacterRepository{CharacterRepository: g.Character}
	g.Character = characters
	s.repositoryProvider = func() (repo.Group, bool) { return g, true }
	conn := session.conn.(*bufferConn)
	conn.write.Reset()
	if err := s.handleDungeonTutorialFlag(session, []byte{currentDungeonTutorialFinalPrefix, 36, 0, 0, 0, currentDungeonTutorialFinalCommit}); err != nil {
		t.Fatal(err)
	}
	sendUpper(uint16(dnfenum.UpperMsgCheckUserConnection), nil)

	info, refresh, commit := -1, -1, -1
	for stream, i := conn.write.Bytes(), 0; len(stream) > 0; i++ {
		wire := stream
		packet, rest := splitCurrentGameServerUpperPacketAuto(t, stream)
		stream = rest
		switch packet.Header.MsgID {
		case currentAdventureInfoPushMsgID:
			info = i
		case currentAdventureExpeditionStateMsgID:
			packet, _ = splitLongHengGameServerUpperPacket(t, wire)
			if refresh >= 0 || packet.Header.Classification != 0 || !bytes.Equal(packet.Body, append([]byte{1}, wantBody...)) {
				t.Fatalf("duplicate or changed expedition refresh: header=%+v body=%x want success flag and %x", packet.Header, packet.Body, wantBody)
			}
			refresh = i
		case currentSceneTransitionMsgID:
			commit = i
		}
	}
	if info < 0 || commit <= info || (refresh >= 0) != preselect {
		t.Fatalf("preselect=%t adventure info=%d refresh=%d town commit=%d", preselect, info, refresh, commit)
	}
	if preselect {
		view := session.currentAdventureExpeditionView
		if refresh <= info || refresh >= commit || !s.currentAdventureExpeditionViewCurrent(session, view) || !reflect.DeepEqual(view.Members, wantMembers) {
			t.Fatalf("adventure info=%d refresh=%d commit=%d view=%+v want members=%+v", info, refresh, commit, view, wantMembers)
		}
	}
	return characters.listByAccountCalls
}
