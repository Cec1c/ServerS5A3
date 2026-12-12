package dnfbridge

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"longheng.io/server/internal/modules/dnf/dungeon"
	"longheng.io/server/internal/modules/dnf/onlineevent"
	"longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	"longheng.io/server/internal/modules/dnf/town"
	"longheng.io/server/internal/platform/config"
	platformpvf "longheng.io/server/internal/platform/pvf"
)

func TestBuildCurrentActivityEventInfoBodyBastetOrdeal2471(t *testing.T) {
	without, err := buildCurrentActivityEventInfoBodyWithRuntimeActivitiesPortedAndBattlePass(
		[]uint32{1001},
		3600,
		false, false, false, false, true,
		0,
		false, false, false, false, false,
		nil,
		false, false, false, false,
		currentPortedCatalog{},
		false,
		false,
		false,
	)
	if err != nil {
		t.Fatalf("build without bastet: %v", err)
	}
	with, err := buildCurrentActivityEventInfoBodyWithRuntimeActivitiesPortedAndBattlePass(
		[]uint32{1001},
		3600,
		false, false, false, false, true,
		0,
		false, false, false, false, false,
		nil,
		false, false, false, false,
		currentPortedCatalog{},
		false,
		false,
		true,
	)
	if err != nil {
		t.Fatalf("build with bastet: %v", err)
	}

	baseWithout := binary.LittleEndian.Uint16(without[:2])
	baseWith := binary.LittleEndian.Uint16(with[:2])
	if baseWith != baseWithout+1 {
		t.Fatalf("expected base_catalog_count +1: without=%d with=%d", baseWithout, baseWith)
	}

	// Verify the trailing active row carries event 2471 + 12 zero params (2 + 48 = 50 bytes).
	if len(with) < 50 {
		t.Fatalf("unexpected short body len=%d", len(with))
	}
	lastActive := with[len(with)-50:]
	if gotID := binary.LittleEndian.Uint16(lastActive[:2]); gotID != currentBastetOrdealEventID {
		t.Fatalf("expected trailing active event id %d, got %d", currentBastetOrdealEventID, gotID)
	}
	for i := 2; i < 50; i++ {
		if lastActive[i] != 0 {
			t.Fatalf("expected zero active param byte at offset %d, got %d", i, lastActive[i])
		}
	}
}

func TestValidateCurrentBastetOrdealActivityRealPVFs(t *testing.T) {
	patchedPath := os.Getenv("DNFBRIDGE_BASTET_PATCHED_PVF")
	if patchedPath == "" {
		t.Skip("set DNFBRIDGE_BASTET_PATCHED_PVF to validate against patched Script.bastet-stageA.pvf")
	}
	patched, err := platformpvf.Open(patchedPath)
	if err != nil {
		t.Fatalf("open patched PVF %s: %v", patchedPath, err)
	}
	if err := validateCurrentBastetOrdealActivity(patched); err != nil {
		t.Fatalf("validateCurrentBastetOrdealActivity on patched PVF failed: %v", err)
	}

	t.Setenv("DNFBRIDGE_CURRENT_CLIENT_VERSION", "official-24.9")
	for _, mode := range []string{"", "off", "on"} {
		t.Setenv("DNFBRIDGE_BASTET_ORDEAL_ENABLED", mode)
		s := &Service{options: optionsFromConfig(config.ServiceConfig{}), initialEquipmentArchive: patched}
		if s.currentBastetOrdealActivityAvailable() != (mode == "on") {
			t.Fatalf("patched PVF with setting %q", mode)
		}
	}
	for _, missing := range []string{"8918", "worldmap/20180918_bastetordeal.wdm", "n_quest/gcontents/180917_bastetordeal/bastetordeal_tuto_07.qst"} {
		if err := validateCurrentBastetOrdealActivity(partialBastetSource{patched, missing}); err == nil {
			t.Errorf("activity enabled without %s", missing)
		}
	}
	if origPath := os.Getenv("DNFBRIDGE_BASTET_ORIG_PVF"); origPath != "" {
		orig, err := platformpvf.Open(origPath)
		if err != nil {
			t.Fatalf("open orig PVF %s: %v", origPath, err)
		}
		t.Setenv("DNFBRIDGE_BASTET_ORDEAL_ENABLED", "on")
		if (&Service{options: optionsFromConfig(config.ServiceConfig{}), initialEquipmentArchive: orig}).currentBastetOrdealActivityAvailable() {
			t.Fatal("enabled without patched resources")
		}
		if err := validateCurrentBastetOrdealActivity(orig); err == nil {
			t.Fatalf("expected validateCurrentBastetOrdealActivity to reject unpatched original PVF")
		}
	}
}

func TestBastetOrdealOptIn(t *testing.T) {
	ctx := context.Background()
	t.Setenv("DNFBRIDGE_CURRENT_CLIENT_VERSION", "official-24.9")
	t.Setenv("DNFBRIDGE_BASTET_UNLOCK_ALL", "1")
	for _, tc := range []struct {
		setting string
		want    bool
	}{{"", false}, {"off", false}, {"invalid", false}, {"on", true}} {
		t.Run("setting="+tc.setting, func(t *testing.T) {
			t.Setenv("DNFBRIDGE_BASTET_ORDEAL_ENABLED", tc.setting)
			g := memory.NewMemoryGroup()
			svc := &Service{options: optionsFromConfig(config.ServiceConfig{}), repositoryProvider: func() (repository.Group, bool) { return g, true }}
			svc.bastetOrdealValidationOnce.Do(func() { svc.bastetOrdealValidationOK = true })
			if svc.currentBastetOrdealActivityAvailable() != tc.want {
				t.Error("wrong availability without activity store")
			}
			if err := svc.initializeActivityControls(ctx); err != nil {
				t.Fatal(err)
			}
			if svc.currentBastetOrdealActivityAvailable() != tc.want || svc.activityControls.Enabled(currentBastetOrdealEventID) != tc.want {
				t.Error("wrong effective selection with complete resources")
			}
			if !tc.want {
				if err := svc.currentBastetOrdealRetryRefusal(nil, 4979); !errors.Is(err, dungeon.ErrBastetOrdealEntryLocked) {
					t.Fatalf("retry while disabled: %v", err)
				}
			}
			if err := svc.currentBastetOrdealRetryRefusal(nil, 3); err != nil {
				t.Fatal("unrelated dungeon rejected", err)
			}
		})
	}
}

func TestBastetOrdealRestartPreservesAdminPolicy(t *testing.T) {
	ctx := context.Background()
	g := memory.NewMemoryGroup()
	start := func(setting string, resources bool) *Service {
		t.Helper()
		t.Setenv("DNFBRIDGE_CURRENT_CLIENT_VERSION", "official-24.9")
		t.Setenv("DNFBRIDGE_BASTET_ORDEAL_ENABLED", setting)
		svc := &Service{options: optionsFromConfig(config.ServiceConfig{}), repositoryProvider: func() (repository.Group, bool) { return g, true }}
		svc.bastetOrdealValidationOnce.Do(func() { svc.bastetOrdealValidationOK = resources })
		if err := svc.initializeActivityControls(ctx); err != nil {
			t.Fatal(err)
		}
		return svc
	}
	save := func(s *Service, id uint16, enabled bool) {
		t.Helper()
		c := s.activityControls
		if _, err := c.Save(ctx, c.Snapshot().Revision, []onlineevent.ControlChange{{ID: id, Enabled: enabled}}); err != nil {
			t.Fatal(err)
		}
	}
	s := start("on", true)
	save(s, currentBastetOrdealEventID, true)
	for _, tc := range []struct {
		setting   string
		resources bool
	}{{"off", true}, {"on", false}} {
		disabled := start(tc.setting, tc.resources)
		c := disabled.activityControls
		if disabled.currentBastetOrdealActivityAvailable() || c.Enabled(currentBastetOrdealEventID) {
			t.Error("saved setting bypassed launch switch or PVF check")
		}
		if _, err := c.Save(ctx, c.Snapshot().Revision, []onlineevent.ControlChange{{ID: currentBastetOrdealEventID, Enabled: true}}); !errors.Is(err, onlineevent.ErrControlUnsupported) {
			t.Fatalf("unavailable activity can be edited: %v", err)
		}
	}
	s = start("on", true)
	save(s, currentBastetOrdealEventID, false)
	if !s.currentBastetOrdealActivityAvailable() {
		t.Fatal("save changed active policy before restart")
	}
	save(start("off", true), 2520, false)
	if start("on", true).currentBastetOrdealActivityAvailable() {
		t.Fatal("admin opt-out lost after restart")
	}
}

func TestCurrentBastetOrdealActivityAvailableNilAndUnpatchedGuard(t *testing.T) {
	var nilSvc *Service
	if nilSvc.currentBastetOrdealActivityAvailable() {
		t.Fatal("nil service must not report bastet ordeal available")
	}
	svc := &Service{options: options{currentClientVersion: "legacy"}}
	if svc.currentBastetOrdealActivityAvailable() {
		t.Fatal("non official-24.9 service must not report bastet ordeal available")
	}
}

type partialBastetSource struct {
	*platformpvf.Archive
	missing string
}

func (s partialBastetSource) ReadText(path string) (string, error) {
	if path == s.missing {
		return "", os.ErrNotExist
	}
	text, err := s.Archive.ReadText(path)
	if path == "n_quest/quest.lst" && s.missing == "8918" {
		text = strings.ReplaceAll(text, "8918", "9918")
	}
	return text, err
}

func TestBastetOrdealTownAndShopRequireEnabledActivity(t *testing.T) {
	path := os.Getenv("DNFBRIDGE_BASTET_PATCHED_PVF")
	if path == "" {
		t.Skip("requires paired Bastet PVF")
	}
	archive, err := platformpvf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	table, err := town.Load(ctx, archive, town.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(townNPCEnterTownEnv, "on")
	shop, err := newCurrentNPCShopCatalog(archive)
	if err != nil {
		t.Fatal(err)
	}
	buy := currentNPCShopBuyRequest{ShopContext: 400000033, ItemID: 490009483, Count: 1}
	if int64(shop.shopNPCs[buy.ShopContext]) != currentBastetOrdealShopNPCID || validateCurrentNPCShopBuyShelf(shop, buy) != nil {
		t.Fatal("missing Bastet shelf or product")
	}
	prepare := func(s *Service, repos repository.Group, peers []*gameSession, enabled, complete bool) {
		t.Helper()
		s.options.currentClientVersion = "official-24.9"
		s.options.bastetOrdealEnabled = enabled
		s.initialEquipmentArchive = archive
		s.townCatalog = table
		// Keep the town and NPC route while simulating a failed tutorial resource check.
		if !complete {
			s.bastetOrdealValidationOnce.Do(func() { s.bastetOrdealValidationOK = false })
		}
		for _, peer := range peers {
			id := strconv.Itoa(int(peer.selectedCharacterID))
			ch, found, err := repos.Character.Load(ctx, id)
			if err != nil || !found {
				t.Fatalf("character: found=%t err=%v", found, err)
			}
			ch.Level = 90
			if err := repos.Character.Save(ctx, ch); err != nil {
				t.Fatal(err)
			}
			if err := repos.Quest.Save(ctx, repository.QuestRecord{CharacterID: id, States: map[int64]repository.QuestState{8914: {Status: "completed"}}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name              string
		enabled, complete bool
	}{
		{"disabled", false, true}, {"incomplete", true, false}, {"disabled-incomplete", false, false}, {"enabled", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, session, repos := newTownMoveTest(t)
			prepare(s, repos, []*gameSession{session}, tc.enabled, tc.complete)
			body := buildTownMoveRequest(112, 0, 1028, 312, 5)
			binary.LittleEndian.PutUint16(body[7:9], 38)
			binary.LittleEndian.PutUint16(body[9:11], 1)
			binary.LittleEndian.PutUint32(body[11:15], 20466)
			if err := s.handleTownSetUserArea(session, body); err != nil {
				t.Fatal(err)
			}
			got, found, err := repos.Character.Load(ctx, "29")
			if err != nil || !found {
				t.Fatalf("after move: found=%t err=%v", found, err)
			}
			allowed := tc.enabled && tc.complete
			want := int64(38)
			if allowed {
				want = currentBastetOrdealTownID
			}
			if got.Stats["town_id"] != want {
				t.Errorf("town=%d want=%d", got.Stats["town_id"], want)
			}
			// Guild travel commits positions before the ordinary scene transition.
			guildService, peers, group := guildTeleportFixture(t, 2)
			prepare(guildService, group, peers, tc.enabled, tc.complete)
			sendGuildTeleport(t, guildService, peers[0], 434, 10, teleportRequestBody(112, 0))
			ack := guildReply(t, peers[0], 434)
			if len(ack) == 0 || (ack[0] == 1) != allowed || (peers[1].guild.teleport != nil) != allowed {
				t.Errorf("guild teleport allowed=%t ack=%x", allowed, ack)
			}
			for _, actor := range []uint32{0, uint32(currentBastetOrdealShopNPCID)} {
				q := buy
				q.ActorContext = actor
				if _, err := s.resolveCurrentNPCShopBuyContext(session, shop, q); (err == nil) != allowed {
					t.Errorf("shop actor=%d allowed=%t err=%v", actor, allowed, err)
				}
			}
		})
	}
}
