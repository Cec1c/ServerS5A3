package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"longheng.io/server/internal/modules/dnf/creaturestate"
	"longheng.io/server/internal/modules/dnf/town"
	"longheng.io/server/internal/platform/eventloop"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTownVisibilityTransitionSelfLast(t *testing.T) {
	s, p, _ := newTownMoveTest(t)
	s.onlinePlayers = newOnlinePlayerManager()
	t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_CAP", "2")
	for i := uint16(1); i <= 5; i++ {
		s.onlinePlayers.EnterArea(&onlinePlayerInfo{CharacterID: i, TownID: 38, ChannelID: p.channel.ID, PositionX: 900 + i*10, PositionY: 250})
	}
	if err := s.handleTownSetUserArea(p, buildTownMoveRequest(38, 0, 900, 250, 5)); err != nil {
		t.Fatal(err)
	}
	packet, _ := splitTownAreaTransitionSequence(t, p.conn.(*bufferConn).write.Bytes(), 29, 38, 0, 900, 250, 5, 3)
	want, err := buildCurrentSceneTransitionBody(38, 0, []currentSceneTransitionRow{
		{ObjectOrResourceKey: 1, Value1: 910, Value2: 250}, {ObjectOrResourceKey: 2, Value1: 920, Value2: 250},
		{ObjectOrResourceKey: 29, Value1: 900, Value2: 250, Value3: 5, Value4: 3},
	})
	if err != nil || !bytes.Equal(packet.Body, want) {
		t.Fatalf("op24 %x want %x err=%v", packet.Body, want, err)
	}
}

func TestTownVisibilityDirectedAndReplay(t *testing.T) {
	s, p := townVisibilityFixture(t, 4)
	t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_CAP", "1")
	m := s.onlinePlayers
	m.updateVisualPosition(p[2].CharacterID, p[2].Session, 11, 0, 0, 100)
	for _, v := range p {
		if err := s.reconcileTownViewer(v, nil); err != nil {
			t.Fatal(err)
		}
	}
	v, a := p[0], p[1]
	ver, ok := m.installedVisualVersion(v.CharacterID, a.CharacterID)
	if !ok {
		t.Fatal("missing forward edge")
	}
	if _, ok := m.installedVisualVersion(a.CharacterID, v.CharacterID); ok {
		t.Fatal("incorrect reverse edge")
	}
	conn := v.Session.conn.(*bufferConn)
	conn.write.Reset()
	s.resendTownCopresencePeerActorsAfterFinishLoading(v.Session, "test")
	wire := townDisplayFrames(t, conn.write.Bytes())
	requireTownPartyActorHPFrameIDs(t, wire, 2, 9, 23)
	if binary.LittleEndian.Uint16(wire[2].body) != a.CharacterID || m.visualCurrent(v.CharacterID, a.CharacterID, ver, true) {
		t.Fatal("wrong actor or old edge still current")
	}
	conn.write.Reset()
	s.resendTownCopresencePeerActorsAfterFinishLoading(v.Session, "test")
	if conn.write.Len() != 0 {
		t.Fatal("repeated finish loading resent actors")
	}
	s.resendTownCopresenceAfterTownPostTransition(v.Session, "test")
	requireTownPartyActorHPFrameIDs(t, townDisplayFrames(t, conn.write.Bytes()), 2, 9, 23)
}

func TestTownVisibilityHotFile(t *testing.T) {
	s, p := townVisibilityFixture(t, 5)
	path := filepath.Join(t.TempDir(), "visibility.json")
	t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_CONFIG_FILE", path)
	q := newFakeCurrentDungeonDeathTimerQueue()
	s.gameplayTimers = q
	v := p[0]
	startTownPeerTest(t, s, v.Session, nil)
	update := func(text string, want int) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		s.visualConfig.next = time.Time{}
		s.scheduleTownVisualRefresh(v)
		q.fire(q.task(t, len(q.tasks)-1), false)
		drainTownPeerTest(t, s, v.Session)
		if got := len(s.onlinePlayers.visualPeers(v.CharacterID, false, true)); got != want {
			t.Fatalf("hot file %q -> %d want %d", text, got, want)
		}
	}
	update(`{"cap":2}`, 2)
	update(`{`, 2)
	update(`{"mode":"off"}`, 4)
	update(`{"mode":"enforce","cap":1}`, 1)
}
func TestTownVisibilitySpecialAreas(t *testing.T) {
	s, p := townVisibilityFixture(t, 4)
	t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_CAP", "1")
	v := p[0]
	for _, tc := range []struct {
		name       string
		town, area byte
		instance   uint32
		battle     string
	}{
		{"private", 38, 2, 1, ""}, {"battle", 38, 2, 0, "r"}, {"anton", 19, 2, 0, ""}, {"luke", 32, 4, 0, ""}, {"fiendwar", 98, 2, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v.TownID, v.AreaID, v.Instance, v.RaidBattleInstance = tc.town, tc.area, tc.instance, tc.battle
			if len(s.townProjectionRoster(v, p)) != len(p) {
				t.Fatal("special roster clipped")
			}
		})
	}
}

func TestTownVisibilityQueuedDeltasAfterPrune(t *testing.T) {
	s, p := townVisibilityFixture(t, 3)
	t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_CAP", "1")
	v, a := p[0], p[1]
	startTownPeerTest(t, s, v.Session, nil)
	ctx := context.Background()
	repo, _ := s.repositoryGroup()
	c, _, err := repo.Character.Load(ctx, "1002")
	if err != nil {
		t.Fatal(err)
	}
	c.Stats = map[string]int64{creaturestate.AppearanceOpenedKey: 1}
	if err := repo.Character.Save(ctx, c); err != nil {
		t.Fatal(err)
	}
	binding, _ := s.boundGameSessionCharacterSnapshot(v.Session)
	v.Session.petPeerObserver.Store(&petPeerObserver{bound: binding, epoch: 9})
	if err := s.reconcileTownViewer(v, nil); err != nil {
		t.Fatal(err)
	}
	actor, _ := s.boundGameSessionCharacterSnapshot(a.Session)
	deltas := func() {
		t.Helper()
		move, watchers, count := s.onlinePlayers.updateVisualPosition(a.CharacterID, a.Session, 12, 1, 0, 100)
		s.broadcastTownPlayerMove(&move, watchers, count)
		if err := s.refreshCurrentEmotionActors(ctx, actor); err != nil {
			t.Fatal(err)
		}
		s.refreshPetToScenePeers(a.Session, false)
		s.refreshPetToScenePeers(a.Session, true)
	}
	conn := v.Session.conn.(*bufferConn)
	conn.write.Reset()
	deltas()
	drainTownPeerTest(t, s, v.Session)
	frames := townDisplayFrames(t, conn.write.Bytes())
	sawMove, sawAppearance, sawPet := false, false, false
	for _, f := range frames {
		sawMove = sawMove || f.msgID == 22
		sawAppearance = sawAppearance || f.msgID == 2
		sawPet = sawPet || bytes.HasPrefix(f.body, []byte("PVR1"))
	}
	if !sawMove || !sawAppearance || !sawPet {
		t.Fatalf("missing live control frames %v", frameIDs(frames))
	}
	conn.write.Reset()
	entered, release := make(chan struct{}), make(chan struct{})
	if err := v.Session.events.loop.Submit(eventloop.Event{Type: "block", Data: gameSessionEventTask{source: "block", run: func() error { close(entered); <-release; return nil }}}); err != nil {
		t.Fatal(err)
	}
	waitTestSignal(t, entered, "loop not blocked")
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	s.pinTownSpeaker(p[2].Session)
	s.queueTownVisualRefresh(v)
	deltas()
	close(release)
	released = true
	drainTownPeerTest(t, s, v.Session)
	frames = townDisplayFrames(t, conn.write.Bytes())
	requireTownPartyActorHPFrameIDs(t, frames, 6, 2, 9, 23)
	if binary.LittleEndian.Uint16(frames[0].body) != a.CharacterID || binary.LittleEndian.Uint16(frames[3].body) != p[2].CharacterID {
		t.Fatal("unexpected replacement actors")
	}
}

func TestTownVisibilityChatInstallsBeforeNotice(t *testing.T) {
	s, p := townVisibilityFixture(t, 3)
	t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_CAP", "1")
	v, speaker := p[0], p[2]
	startTownPeerTest(t, s, v.Session, nil)
	if err := s.reconcileTownViewer(v, nil); err != nil {
		t.Fatal(err)
	}
	conn := v.Session.conn.(*bufferConn)
	conn.write.Reset()
	if err := s.handleCurrentAreaChat(speaker.Session, 17, currentPeerChatRequest{MessageType: 3, Message: []byte("hello")}); err != nil {
		t.Fatal(err)
	}
	drainTownPeerTest(t, s, v.Session)
	frames := townDisplayFrames(t, conn.write.Bytes())
	requireTownPartyActorHPFrameIDs(t, frames, 6, 2, 9, 23, 12)
	if binary.LittleEndian.Uint16(frames[3].body) != speaker.CharacterID {
		t.Fatal("chat sent before speaker installed")
	}
}

func TestTownVisibilityExcludedMapsAndChannels(t *testing.T) {
	s, p := townVisibilityFixture(t, 4)
	t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_CAP", "1")
	v := p[0]
	for _, path := range []string{"GuildAgit/hall.map", "Church/Church.map", "Cataclysm/Town/Elvengard/new_seria_room.map"} {
		table, err := town.Load(context.Background(), townMoveTestSource{"town/town.lst": "38 `town.twn`", "town/town.twn": "[area]\n2 `" + path + "` `[normal]`\n[/area]"}, town.Options{})
		if err != nil {
			t.Fatal(err)
		}
		original := s.townCatalog
		s.townCatalog = table
		if s.ordinaryVisualTown(v) {
			t.Fatalf("included %s", path)
		}
		s.townCatalog = original
	}
	v.Session.channel.Group = "pvp"
	if s.ordinaryVisualTown(v) {
		t.Fatal("PVP area included")
	}
	v.Session.channel.Group = ""
	v.Session.dungeon.runtime = &runtimeDungeonState{}
	if s.ordinaryVisualTown(v) {
		t.Fatal("dungeon included")
	}
}

func TestTownVisibilityItemLinkInstallsBeforeNotice(t *testing.T) {
	s, p := townVisibilityFixture(t, 3)
	t.Setenv("DNFBRIDGE_TOWN_VISIBILITY_CAP", "1")
	v, speaker := p[0], p[2]
	startTownPeerTest(t, s, v.Session, nil)
	if err := s.reconcileTownViewer(v, nil); err != nil {
		t.Fatal(err)
	}
	conn := v.Session.conn.(*bufferConn)
	conn.write.Reset()
	if err := s.handleCurrentItemHyperlinkMessage(speaker.Session, 424, mustCurrentHyperlinkCapture(t, currentHyperlinkCaptureTwoBody)); err != nil {
		t.Fatal(err)
	}
	drainTownPeerTest(t, s, v.Session)
	frames := townDisplayFrames(t, conn.write.Bytes())
	requireTownPartyActorHPFrameIDs(t, frames, 6, 2, 9, 23, 370)
	if binary.LittleEndian.Uint16(frames[3].body) != speaker.CharacterID {
		t.Fatal("item link actor missing")
	}
}
