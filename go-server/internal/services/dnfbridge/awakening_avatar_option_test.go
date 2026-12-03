package dnfbridge

import (
	"context"
	"encoding/hex"
	"errors"
	"testing"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// A real GUI save on the paired current EXE changed only word 74 of the
// 186-byte account image options. A persisted checkbox alone leaves the live
// actor using its previously attached appearance components.
func TestAwakeningAvatarOptionSaveUpdatesOnlyNativeAwakeningBit(t *testing.T) {
	s, session, c, repos := testGameOptionFixture(t)
	s.options.currentClientVersion = "official-24.9"
	ch, _, err := repos.Character.Load(context.Background(), "19")
	if err != nil {
		t.Fatal(err)
	}
	ch.Stats = map[string]int64{"user_state_bits": 0x0b}
	if err = repos.Character.Save(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	previous := make([]byte, 186)
	previous[2] = 1
	previous[148] = 1
	if err = s.saveAccountGameOptionValues(session, "account-1", map[string]string{"main_game_option_hex": hex.EncodeToString(previous)}); err != nil {
		t.Fatal(err)
	}
	current := append([]byte(nil), previous...)
	current[148] = 0
	if err = s.handleSaveGameOption1(session, testLengthPrefixedBlob(current)); err != nil {
		t.Fatal(err)
	}
	packets := drainUpperPackets(t, c)
	if len(packets) != 1 || packets[0].msgID != 357 || hex.EncodeToString(packets[0].body) != "13001b" {
		t.Fatalf("disable did not apply bit4: %+v", packets)
	}
	saved, _, err := repos.Character.Load(context.Background(), "19")
	if err != nil || saved.Stats["user_state_bits"] != 0x1b {
		t.Fatalf("visibility flags were changed: %+v %v", saved.Stats, err)
	}
	if err = s.handleSaveGameOption1(session, testLengthPrefixedBlob(current)); err != nil {
		t.Fatal(err)
	}
	if c.write.Len() != 0 {
		t.Fatal("identical save redrew actor")
	}
	current[148] = 1
	if err = s.handleSaveGameOption1(session, testLengthPrefixedBlob(current)); err != nil {
		t.Fatal(err)
	}
	if packets = drainUpperPackets(t, c); len(packets) != 1 || packets[0].msgID != 357 || hex.EncodeToString(packets[0].body) != "13000b" {
		t.Fatalf("enable did not clear bit4: %+v", packets)
	}
	saved, _, err = repos.Character.Load(context.Background(), "19")
	if err != nil || saved.Stats["user_state_bits"] != 0x0b {
		t.Fatalf("enable saved bits=%v err=%v", saved.Stats, err)
	}
	// Toggle control 109 (word 1: grow-type / awakening effect) independently.
	current[2] = 0
	if err = s.handleSaveGameOption1(session, testLengthPrefixedBlob(current)); err != nil {
		t.Fatal(err)
	}
	if packets = drainUpperPackets(t, c); len(packets) != 1 || packets[0].msgID != 357 || hex.EncodeToString(packets[0].body) != "130009" {
		t.Fatalf("disable control 109 did not clear bit1 only: %+v", packets)
	}
	saved, _, err = repos.Character.Load(context.Background(), "19")
	if err != nil || saved.Stats["user_state_bits"] != 0x09 {
		t.Fatalf("disable control 109 saved bits=%v err=%v", saved.Stats, err)
	}
	current[2] = 1
	if err = s.handleSaveGameOption1(session, testLengthPrefixedBlob(current)); err != nil {
		t.Fatal(err)
	}
	if packets = drainUpperPackets(t, c); len(packets) != 1 || packets[0].msgID != 357 || hex.EncodeToString(packets[0].body) != "13000b" {
		t.Fatalf("enable control 109 did not restore bit1: %+v", packets)
	}
}

func TestAwakeningAvatarOptionFirstSaveSetsBit4AndPreservesBit3(t *testing.T) {
	s, session, c, repos := testGameOptionFixture(t)
	s.options.currentClientVersion = "official-24.9"
	ctx := context.Background()
	ch, _, err := repos.Character.Load(ctx, "19")
	if err != nil {
		t.Fatal(err)
	}
	ch.Stats = map[string]int64{"user_state_bits": 0x0b}
	if err = repos.Character.Save(ctx, ch); err != nil {
		t.Fatal(err)
	}

	blob := make([]byte, 186)
	blob[2] = 1
	if err = s.handleSaveGameOption1(session, testLengthPrefixedBlob(blob)); err != nil {
		t.Fatal(err)
	}
	packets := drainUpperPackets(t, c)
	if len(packets) != 1 || packets[0].msgID != 357 || hex.EncodeToString(packets[0].body) != "13001b" {
		t.Fatalf("first save did not apply only bit4: %+v", packets)
	}
	saved, _, err := repos.Character.Load(ctx, "19")
	if err != nil || saved.Stats["user_state_bits"] != 0x1b {
		t.Fatalf("first save bits=%v err=%v", saved.Stats, err)
	}
	record, found, err := repos.Settings.Load(ctx, accountGameOptionScope("account-1"))
	if err != nil || !found || record.Values["main_game_option_hex"] != hex.EncodeToString(blob) {
		t.Fatalf("first save option found=%t record=%+v err=%v", found, record, err)
	}
}

type awakeningFailCharacterStore struct {
	dnfrepo.CharacterRepository
	err error
}

func (s awakeningFailCharacterStore) Save(context.Context, dnfrepo.CharacterRecord) error {
	return s.err
}

func (s awakeningFailCharacterStore) SaveFields(context.Context, dnfrepo.CharacterRecord, ...dnfrepo.CharacterField) error {
	return s.err
}

type awakeningFailCharacterCeraShop struct {
	dnfrepo.CeraShopAssetUnitOfWork
	err error
}

func (u awakeningFailCharacterCeraShop) WithinCeraShopAssets(
	ctx context.Context,
	accountID string,
	characterID string,
	settingsScope string,
	apply func(dnfrepo.AccountRepository, dnfrepo.CharacterRepository, dnfrepo.InventoryRepository, dnfrepo.EquipmentRepository, dnfrepo.SettingsRepository) error,
) error {
	return u.CeraShopAssetUnitOfWork.WithinCeraShopAssets(
		ctx, accountID, characterID, settingsScope,
		func(accounts dnfrepo.AccountRepository, characters dnfrepo.CharacterRepository, inventories dnfrepo.InventoryRepository, equipment dnfrepo.EquipmentRepository, settings dnfrepo.SettingsRepository) error {
			return apply(
				accounts,
				awakeningFailCharacterStore{CharacterRepository: characters, err: u.err},
				inventories,
				equipment,
				settings,
			)
		},
	)
}

type awakeningEntryTestCeraShop struct {
	characters dnfrepo.CharacterRepository
	settings   dnfrepo.SettingsRepository
}

func (u awakeningEntryTestCeraShop) WithinCeraShopAssets(
	ctx context.Context,
	_ string,
	_ string,
	_ string,
	apply func(dnfrepo.AccountRepository, dnfrepo.CharacterRepository, dnfrepo.InventoryRepository, dnfrepo.EquipmentRepository, dnfrepo.SettingsRepository) error,
) error {
	return apply(nil, u.characters, nil, nil, u.settings)
}

func TestAwakeningAvatarOptionFirstSaveRollsBackOnCharacterWriteFault(t *testing.T) {
	s, session, c, repos := testGameOptionFixture(t)
	s.options.currentClientVersion = "official-24.9"
	ctx := context.Background()
	ch, _, err := repos.Character.Load(ctx, "19")
	if err != nil {
		t.Fatal(err)
	}
	ch.Stats = map[string]int64{"user_state_bits": 0x0b}
	if err = repos.Character.Save(ctx, ch); err != nil {
		t.Fatal(err)
	}
	repos.CeraShopAssets = awakeningFailCharacterCeraShop{
		CeraShopAssetUnitOfWork: repos.CeraShopAssets,
		err:                     errors.New("injected character bit write failure"),
	}
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }

	blob := make([]byte, 186)
	if err = s.handleSaveGameOption1(session, testLengthPrefixedBlob(blob)); err != nil {
		t.Fatal(err)
	}
	if c.write.Len() != 0 {
		t.Fatalf("failed first save emitted packets: %x", c.write.Bytes())
	}
	if _, found, err := repos.Settings.Load(ctx, accountGameOptionScope("account-1")); err != nil || found {
		t.Fatalf("failed first save retained option found=%t err=%v", found, err)
	}
	saved, _, err := repos.Character.Load(ctx, "19")
	if err != nil || saved.Stats["user_state_bits"] != 0x0b {
		t.Fatalf("failed first save changed bits=%v err=%v", saved.Stats, err)
	}
}

func TestAwakeningAvatarOptionEntrySyncsWithoutAccountNotice(t *testing.T) {
	for _, tc := range []struct {
		name          string
		noticeEnv     string
		noticeAlready bool
	}{
		{name: "notice_already_sent", noticeEnv: "1", noticeAlready: true},
		{name: "account_notice_disabled", noticeEnv: "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(currentGameOptionNoticeEnv, tc.noticeEnv)
			service, session := creatorTutorialEntryFixture(t, creatorDefaultGuardRealPVF(t), "10")
			repos, ok := service.repositoryGroup()
			if !ok {
				t.Fatal("repository group unavailable")
			}
			ctx := context.Background()
			character, found, err := repos.Character.Load(ctx, "1")
			if err != nil || !found {
				t.Fatalf("load selected character found=%t err=%v", found, err)
			}
			character.Stats = map[string]int64{"user_state_bits": 0x0b}
			if err = repos.Character.Save(ctx, character); err != nil {
				t.Fatal(err)
			}
			repos.CeraShopAssets = awakeningEntryTestCeraShop{
				characters: repos.Character,
				settings:   repos.Settings,
			}
			service.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }
			blob := make([]byte, 186)
			blob[2] = 0
			blob[148] = 0
			if err = service.saveAccountGameOptionValues(session, character.AccountID, map[string]string{
				"main_game_option_hex": hex.EncodeToString(blob),
			}); err != nil {
				t.Fatal(err)
			}
			session.gameOptionNoticeSent = tc.noticeAlready
			if err = service.sendUpperCSharpSelectInit(session, selectFirstSlotRequest()); err != nil {
				t.Fatal(err)
			}
			saved, _, err := repos.Character.Load(ctx, "1")
			if err != nil || saved.Stats["user_state_bits"] != 0x19 {
				t.Fatalf("entry did not sync bit1=0 and bit4=1: bits=%v err=%v", saved.Stats, err)
			}
		})
	}
}

func TestAwakeningAvatarOptionIgnoresEntryAndUnprovenFrames(t *testing.T) {
	for _, tc := range []struct {
		name   string
		size   int
		word1  byte
		word74 byte
		entry  bool
	}{
		{"old_blob", 178, 0, 0, false},
		{"invalid_word74", 186, 1, 2, false},
		{"invalid_word1", 186, 2, 1, false},
		{"entry_template", 186, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, session, c, _ := testGameOptionFixture(t)
			s.options.currentClientVersion = "official-24.9"
			if tc.entry {
				session.initialTownRouteStage = 0
				session.townSceneReadyCharacterID = 0
			}
			blob := make([]byte, tc.size)
			if tc.size >= 4 {
				blob[2] = tc.word1
			}
			if tc.size >= 150 {
				blob[148] = tc.word74
			}
			if e := s.handleSaveGameOption1(session, testLengthPrefixedBlob(blob)); e != nil {
				t.Fatal(e)
			}
			if c.write.Len() != 0 {
				t.Fatal("unproven or bootstrap frame redrew actor")
			}
		})
	}
}

func TestAwakeningAvatarEquipmentRebuildPreservesOption(t *testing.T) {
	s, session, conn, _ := testGameOptionFixture(t)
	s.options.currentClientVersion = "official-24.9"
	blob := make([]byte, 186)
	for _, tc := range []struct {
		word1  byte
		word74 byte
		want   byte
	}{
		{0, 0, 0x14},
		{0, 1, 0x04},
		{1, 0, 0x16},
		{1, 1, 0x06},
		{0, 1, 0x04},
	} {
		blob[2] = tc.word1
		blob[148] = tc.word74
		if err := s.handleSaveGameOption1(session, testLengthPrefixedBlob(blob)); err != nil {
			t.Fatal(err)
		}
		conn.write.Reset()
		if err := s.sendSelectedActorMode0AppearanceRefresh(session, "wear_in_town", "test"); err != nil {
			t.Fatal(err)
		}
		packet, _ := splitGameServerUpperPacket(t, conn.write.Bytes())
		flags, ok := currentSceneObjectTailVisualStateForLog(packet.Body)
		if packet.Header.MsgID != 2 || !ok || flags != tc.want {
			t.Fatalf("saved word1=%d word74=%d, equipment mode0 visual flags=%#x, want %#x", tc.word1, tc.word74, flags, tc.want)
		}
	}
}

func TestAwakeningAvatarTownReselectionUsesAccountChoiceInFirstActor(t *testing.T) {
	s, session, repos := r62TownHotkeyFixture(t)
	// The town fixture replaces the character store. Bind the option
	// transaction to that same store, as in the tutorial-entry fixture.
	repos.CeraShopAssets = awakeningEntryTestCeraShop{characters: repos.Character, settings: repos.Settings}
	s.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }
	ctx := context.Background()
	ch, found, err := repos.Character.Load(ctx, "29")
	if err != nil || !found {
		t.Fatalf("load character: found=%v err=%v", found, err)
	}
	// Both control 109 (word 1 = 0) and control 130 (word 74 = 0) disabled -> mode0 byte 0x14.
	if err := s.saveAccountGameOptionValues(session, ch.AccountID, map[string]string{
		"main_game_option_hex": hex.EncodeToString(make([]byte, 186)),
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint16{29, 30} {
		if id == 30 {
			scope44Upper(t, s, session, 7, nil)
			scope44Upper(t, s, session, 8, nil)
		}
		session.conn.(*bufferConn).write.Reset()
		scope44Select(t, s, session, id)
		r62DriveTownActorRoute(t, s, session, id)
		actors := 0
		for _, packet := range scope44Frames(t, session, "awakening-town-reload") {
			if packet.Header.Classification != 0 || packet.Header.MsgID != 2 || len(packet.Body) == 0 || packet.Body[0] != 0 {
				continue
			}
			actors++
			flags, ok := currentSceneObjectTailVisualStateForLog(packet.Body)
			if !ok || flags != 0x14 {
				t.Fatalf("character %d actor %d visual flags=%#x, want 0x14", id, actors, flags)
			}
		}
		if actors == 0 {
			t.Fatalf("no town actor for character %d", id)
		}
	}
}
