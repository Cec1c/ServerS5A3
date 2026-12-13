package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/progression"
	"longheng.io/server/internal/modules/dnf/protocol"
	"longheng.io/server/internal/modules/dnf/pvf"
	"longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func storyBookFixture(t *testing.T, count int64) (*Service, *gameSession, repo.Group) {
	t.Helper()
	ctx := t.Context()
	r := finishBridgeSeed(t)
	ch, _, err := r.Character.Load(ctx, "19")
	if err != nil {
		t.Fatal(err)
	}
	ch.Name = "故事"
	if err := r.Character.Save(ctx, ch); err != nil {
		t.Fatal(err)
	}
	if err := r.Account.Save(ctx, repo.AccountRecord{AccountID: ch.AccountID}); err != nil {
		t.Fatal(err)
	}
	if err := r.Quest.Save(ctx, repo.QuestRecord{CharacterID: "19"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: "19", Slots: map[string]repo.ItemStack{
		"0:87": {ItemID: 10149045, Count: count, ExpireAt: time.Now().Add(time.Hour), Extra: map[string]string{"item_kind": "stackable", "stackable_type": "[waste]", "pvf_path": "stackable/book.stk"}},
	}}); err != nil {
		t.Fatal(err)
	}
	const book = "[grade] `[side]`\n[type] `[play only]`\n[account quest] 1\n[level] 1 99\n[job] `[all]`\n[difficulty] `N`\n[reward type] `[item]`\n[reward int data] 0 0\n"
	source := dungeonDropCatalogTestSource{
		"monster/monster.lst": "", "equipment/equipment.lst": "",
		"stackable/stackable.lst": "10149045 `book.stk`\n10149046 `other.stk`\n10149047 `high.stk`\n",
		"stackable/book.stk":      "[stackable type] `[waste]` 1\n[minimum level] 1\n[action type] `[story book]` 3105\n[/action type]\n",
		"stackable/other.stk":     "[stackable type] `[waste]` 1\n[action type] `[item story book]` 3105\n[/action type]\n",
		"stackable/high.stk":      "[stackable type] `[waste]` 1\n[minimum level] 2\n[action type] `[story book]` 3105\n[/action type]\n",
		quest.DefaultList:         "3105 `book.qst`\n3106 `book2.qst`\n",
		quest.StoryBookList:       "[story book unit]\n[sequence] 3105 3106\n[/sequence]\n[/story book unit]\n",
		"n_quest/book.qst":        book, "n_quest/book2.qst": book,
	}
	idx, err := pvf.Build(ctx, source, pvf.BuildOptions{Lists: []string{quest.DefaultList}, Paths: []string{quest.StoryBookList}})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := quest.Load(ctx, idx)
	if err != nil {
		t.Fatal(err)
	}
	items, err := newPVFDungeonDropCatalog(source)
	if err != nil {
		t.Fatal(err)
	}
	session := &gameSession{conn: &bufferConn{}, connID: "story-book", accountID: ch.AccountID, selectedCharacterID: 19, characterGeneration: 1, townSceneReadyCharacterID: 19}
	s := &Service{
		options:            options{gameUpperBodyCodec: gameUpperBodyCodecPlain, channelServerID: 7},
		repositoryProvider: func() (repo.Group, bool) { return r, true },
		gameSessions:       map[uint16]*gameSession{19: session}, questCatalog: catalog, pvfItemCatalog: items,
		questFinishResourceLoader: func(context.Context) (*progression.Tables, *pvfDungeonDropCatalog, error) {
			return finishBridgeProgression(t), items, nil
		},
	}
	return s, session, r
}

func storyBookRequest() []byte {
	body := testQuestClearCouponRequestBody(87, 138)
	binary.LittleEndian.PutUint32(body[11:], 3105)
	return body
}

func storyBookPackets(t *testing.T, session *gameSession) []protocol.ChannelPacket {
	t.Helper()
	conn := session.conn.(*bufferConn)
	packets := splitAllFinishBridgePackets(t, bytes.Clone(conn.write.Bytes()))
	conn.write.Reset()
	return packets
}

func assertStoryBookUse(t *testing.T, s *Service, session *gameSession, r repo.Group, remaining int64) []byte {
	t.Helper()
	if handled, err := s.handleAlignedGameCommand(session, 1, 515, storyBookRequest()); err != nil || !handled {
		t.Fatalf("handled=%t err=%v", handled, err)
	}
	packets := storyBookPackets(t, session)
	if ops := finishBridgePacketIDs(packets); !slices.Equal(ops, []string{"0/703", "1/515", "0/14"}) {
		t.Fatalf("use packets=%v", ops)
	}
	want := make([]byte, 52)
	copy(want, []byte{1, 0, 0, 0, 0, 0, 0, 0, 0x21, 0x0c, 0, 0, 7, 0, 0, 0, 19, 0, 0, 0, 0xb9, 0xca, 0xca, 0xc2})
	if !bytes.Equal(packets[0].Body, want) || !bytes.Equal(packets[1].Body, []byte{1, 87, 0, 0, 138, 0, 0, 0}) {
		t.Fatalf("703=%x ack=%x", packets[0].Body, packets[1].Body)
	}
	slot := packets[2].Body
	item := uint32(10149045)
	if remaining == 0 {
		item = 0xffffffff
	}
	if len(slot) < 13 || !bytes.Equal(slot[:5], []byte{0, 1, 0, 87, 0}) || binary.LittleEndian.Uint32(slot[5:]) != item || binary.LittleEndian.Uint32(slot[9:]) != uint32(remaining) {
		t.Fatalf("op14=%x", slot)
	}
	inv, _, err := r.Inventory.Load(t.Context(), "19")
	stack, exists := inv.Slots["0:87"]
	if err != nil || stack.Count != remaining || exists != (remaining > 0) {
		t.Fatalf("remaining=%v err=%v", inv, err)
	}
	books, err := quest.LoadStoryBooks(t.Context(), r.Account, session.accountID)
	if err != nil || len(books) != 1 || !bytes.Equal(buildCurrentStoryBookInfo(books), want) {
		t.Fatalf("books=%v err=%v", books, err)
	}
	return want
}

func TestStoryBookInfoNameBoundary(t *testing.T) {
	data := buildCurrentStoryBookInfo(quest.StoryBooks{{QuestID: 3105, CharacterName: strings.Repeat("故", 16)}, {QuestID: 3106, Cleared: true, CharacterName: strings.Repeat("x", 32)}})
	if len(data) != 100 || binary.LittleEndian.Uint32(data) != 2 || !bytes.Equal(data[20:50], bytes.Repeat([]byte{0xb9, 0xca}, 15)) || data[50] != 0 || data[51] != 0 || data[52] != 1 || data[98] != 'x' || data[99] != 0 {
		t.Fatalf("703=%x", data)
	}
}

func TestStoryBookEmptyLoginClearsPreviousCollection(t *testing.T) {
	s, session, _ := storyBookFixture(t, 1)
	if err := s.sendCurrentInitialTownQuestSnapshotsLocked(session, "empty-story-book"); err != nil {
		t.Fatal(err)
	}
	packets := storyBookPackets(t, session)
	if len(packets) == 0 || packets[len(packets)-1].Header.MsgID != 703 || !bytes.Equal(packets[len(packets)-1].Body, []byte{0, 0, 0, 0}) {
		t.Fatalf("missing empty collection: %v", finishBridgePacketIDs(packets))
	}
}

func TestStoryBookUseAndPlayOnly(t *testing.T) {
	s, session, r := storyBookFixture(t, 1)
	runStoryBookLifecycle(t, s, session, r)
}

func runStoryBookLifecycle(t *testing.T, s *Service, session *gameSession, r repo.Group) {
	t.Helper()
	ctx := t.Context()
	accept := []byte{31, 0, 0x21, 0x0c}
	if err := s.handleCurrentAcceptQuest(session, accept); err != nil {
		t.Fatal(err)
	}
	before, _, err := r.Quest.Load(ctx, "19")
	if err != nil || before.States[3105].Status != "" {
		t.Fatalf("accepted locked quest: %+v %v", before, err)
	}
	storyBookPackets(t, session)
	want := assertStoryBookUse(t, s, session, r, 0)
	list, ok := s.buildCurrentAcceptableQuestListBodyForSession(ctx, session)
	if !ok {
		t.Fatal("op21 unavailable")
	}
	_, fields := consumeCurrentSkillInfoFields(t, list[4:])
	if len(fields[4]) != 1 || !slices.Contains(consumePackedQuestIDs(t, fields[4][0]), 3105) {
		t.Fatal("unlocked quest absent from op21")
	}
	if err := s.handleCurrentAcceptQuest(session, accept); err != nil {
		t.Fatal(err)
	}
	packets := storyBookPackets(t, session)
	if len(packets) < 2 || packets[0].Header.MsgID != 31 || !bytes.Equal(packets[0].Body, []byte{1, 0x21, 0x0c, 1, 0, 0, 0, 0}) {
		t.Fatalf("accept=%v", finishBridgePacketIDs(packets))
	}
	finish := []byte{34, 0, 0x21, 0x0c, 255, 255, 1, 0, 255, 255}
	if err := s.handleCurrentFinishQuest(session, finish); err != nil {
		t.Fatal(err)
	}
	packets = storyBookPackets(t, session)
	if len(packets) != 1 || packets[0].Header.MsgID != 34 || !bytes.Equal(packets[0].Body, []byte{0, 22}) {
		t.Fatalf("premature finish=%v", finishBridgePacketIDs(packets))
	}
	if err := s.handleCurrentSetQuestTrigger(session, []byte{33, 0, 0x21, 0x0c, 0x27, 0}); err != nil {
		t.Fatal(err)
	}
	packets = storyBookPackets(t, session)
	if len(packets) != 1 || packets[0].Header.MsgID != 33 || !bytes.Equal(packets[0].Body, []byte{0, 22}) {
		t.Fatalf("accepted local event as trigger: %v", finishBridgePacketIDs(packets))
	}
	if err := s.handleCurrentSetQuestTrigger(session, []byte{33, 0, 0x21, 0x0c, 0, 0}); err != nil {
		t.Fatal(err)
	}
	packets = storyBookPackets(t, session)
	if len(packets) < 1 || packets[0].Header.MsgID != 33 || !bytes.Equal(packets[0].Body, []byte{1, 0x21, 0x0c, 0, 0, 0, 0}) {
		t.Fatalf("trigger=%v", finishBridgePacketIDs(packets))
	}
	if err := s.handleCurrentFinishQuest(session, finish); err != nil {
		t.Fatal(err)
	}
	packets = storyBookPackets(t, session)
	want[4] = 1
	if len(packets) < 2 || packets[0].Header.MsgID != 34 || len(packets[0].Body) != 11 || !bytes.Equal(packets[0].Body[:4], []byte{1, 0x21, 0x0c, 0}) || packets[1].Header.MsgID != 703 || !bytes.Equal(packets[1].Body, want) {
		t.Fatalf("finish=%v", finishBridgePacketIDs(packets))
	}
	record, _, err := r.Quest.Load(ctx, "19")
	if err != nil || record.States[3105].Status != "completed" {
		t.Fatalf("record=%+v err=%v", record, err)
	}
	other := &gameSession{conn: &bufferConn{}, connID: "relogin", selectedCharacterID: 20, accountID: session.accountID}
	if err := r.Character.Save(ctx, repo.CharacterRecord{CharacterID: "20", AccountID: session.accountID, Level: 1, Job: "2"}); err != nil {
		t.Fatal(err)
	}
	if err := s.sendCurrentInitialTownQuestSnapshotsLocked(other, "story-book-test"); err != nil {
		t.Fatal(err)
	}
	packets = storyBookPackets(t, other)
	if len(packets) == 0 || packets[len(packets)-1].Header.MsgID != 703 || !bytes.Equal(packets[len(packets)-1].Body, want) {
		t.Fatalf("relogin=%v", finishBridgePacketIDs(packets))
	}
	for _, packet := range packets {
		if packet.Header.MsgID == 21 {
			_, fields := consumeCurrentSkillInfoFields(t, packet.Body[4:])
			for _, packed := range fields[4] {
				if slices.Contains(consumePackedQuestIDs(t, packed), 3105) {
					t.Fatal("cleared book offered on second character")
				}
			}
		}
	}
}

func TestStoryBookUseFailure(t *testing.T) {
	for _, tc := range []string{"duplicate", "level", "expired", "unrelated", "mismatch", "reserved0", "reserved2", "short", "unbound", "wrong-list"} {
		t.Run(tc, func(t *testing.T) {
			s, session, r := storyBookFixture(t, 2)
			req := storyBookRequest()
			if tc == "duplicate" {
				assertStoryBookUse(t, s, session, r, 1)
			}
			inv, _, err := r.Inventory.Load(t.Context(), "19")
			if err != nil {
				t.Fatal(err)
			}
			stack := inv.Slots["0:87"]
			switch tc {
			case "level":
				stack.ItemID = 10149047
			case "expired":
				stack.ExpireAt = time.Unix(1, 0)
			case "unrelated":
				stack.ItemID = 10149046
			case "mismatch":
				req[11]++
			case "reserved0":
				req[3] = 1
			case "reserved2":
				req[15] = 1
			case "short":
				req = req[:18]
			case "unbound":
				session.characterGeneration = 0
			case "wrong-list":
				req[2] = 1
			}
			inv.Slots["0:87"] = stack
			if err := r.Inventory.Save(t.Context(), inv); err != nil {
				t.Fatal(err)
			}
			if handled, err := s.handleAlignedGameCommand(session, 1, 515, req); err != nil || !handled {
				t.Fatalf("handled=%t err=%v", handled, err)
			}
			packets := storyBookPackets(t, session)
			if len(packets) != 1 || packets[0].Header.MsgID != 515 || packets[0].Header.Classification != 1 || !bytes.Equal(packets[0].Body, []byte{0, 1, 87, 0, req[2], 138}) {
				t.Fatalf("rejection=%v", finishBridgePacketIDs(packets))
			}
			after, _, err := r.Inventory.Load(t.Context(), "19")
			if err != nil || after.Slots["0:87"].Count != stack.Count {
				t.Fatalf("spent on rejection: %+v err=%v", after, err)
			}
			books, err := quest.LoadStoryBooks(t.Context(), r.Account, session.accountID)
			if err != nil || tc == "duplicate" && len(books) != 1 || tc != "duplicate" && len(books) != 0 {
				t.Fatalf("books=%v err=%v", books, err)
			}
		})
	}
}

func TestRealPVFStoryBook(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_REAL_PVF_SMOKE")
	if path == "" {
		t.Skip("requires DNFBRIDGE_REAL_PVF_SMOKE")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s, session, r := storyBookFixture(t, 1)
	s.initialEquipmentArchive = archive
	s.questCatalog = nil
	s.pvfItemCatalog = nil
	s.questFinishResourceLoader = nil
	logPath := filepath.Join(t.TempDir(), "story-book.log")
	logger, err := openPacketLogger(logPath)
	if err != nil {
		t.Fatal(err)
	}
	s.packetLog = logger
	t.Cleanup(func() {
		logger.Close()
		if t.Failed() {
			data, _ := os.ReadFile(logPath)
			for _, line := range strings.Split(string(data), "\n") {
				if strings.Contains(line, "reject") || strings.Contains(line, "blocked") || strings.Contains(line, "failed") {
					t.Log(line)
				}
			}
		}
	})
	// The service preloads both catalogs at startup before accepting game packets.
	start := time.Now()
	if err := s.preloadPVFItemCatalog(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Logf("item catalog load=%s", time.Since(start))
	catalog, err := s.loadQuestCatalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]int{}
	for id := int64(1); id <= 65535; id++ {
		if catalog.IsStoryBookQuest(id) {
			def, _ := catalog.Find(id)
			types[def.Type]++
		}
	}
	if types["[play only]"] != 46 || types["[meet npc]"] != 2 || len(types) != 2 {
		t.Fatalf("story book types=%v", types)
	}
	t.Logf("story book types=%v", types)
	ids := map[int64]bool{}
	for _, span := range [][2]uint32{{10149044, 10149088}, {10160467, 10160469}} {
		for id := span[0]; id <= span[1]; id++ {
			item, err := s.pvfItemCatalog.ResolveItem(id)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := parseDungeonCardPVFDocument(archive, item.PVFPath)
			if err != nil {
				t.Fatal(err)
			}
			values := doc.Ints("action type")
			if item.ActionType != "[story book]" || len(values) != 1 || !catalog.IsStoryBookQuest(values[0]) || ids[values[0]] {
				t.Fatalf("item=%d action=%s params=%v", id, item.ActionType, values)
			}
			ids[values[0]] = true
		}
	}
	t.Logf("distinct book item bindings=%d", len(ids))
	runStoryBookLifecycle(t, s, session, r)
}
