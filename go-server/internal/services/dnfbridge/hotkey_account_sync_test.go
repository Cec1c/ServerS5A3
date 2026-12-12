package dnfbridge

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	dnfrepomemory "longheng.io/server/internal/modules/dnf/repository/memory"
)

// The vendor client persists hotkeys per character (op198) and only carries a
// single account-scoped slot. These regressions cover the optional account-wide
// replay, the per-account policy switch and the new-character inheritance.

func hotkeyAccountSyncFixture(t *testing.T) (*Service, *gameSession, dnfrepo.Group) {
	t.Helper()
	ctx := context.Background()
	repos := dnfrepomemory.NewMemoryGroup()
	for _, record := range []dnfrepo.CharacterRecord{
		{CharacterID: "19", AccountID: "account-1", Job: "0", Level: 90},
		{CharacterID: "20", AccountID: "account-1", Job: "1", Level: 60},
		{CharacterID: "7", AccountID: "account-2", Job: "2", Level: 30},
	} {
		if err := repos.Character.Save(ctx, record); err != nil {
			t.Fatalf("save character %s: %v", record.CharacterID, err)
		}
	}
	service, session, _ := newGameplayDomainBridgeFixture(repos)
	// Mark the session as "player is in the world" so the option window guard
	// treats the save as an explicit player action, like the live client does.
	session.initialTownRouteStage = currentInitialTownRoutePlayerStateSent
	session.initialTownRouteCharacterID = session.selectedCharacterID
	return service, session, repos
}

func hotkeySettingValue(t *testing.T, repos dnfrepo.Group, scope, key string) (string, bool) {
	t.Helper()
	record, found, err := repos.Settings.Load(context.Background(), scope)
	if err != nil {
		t.Fatalf("load settings %s: %v", scope, err)
	}
	if !found {
		return "", false
	}
	value, ok := record.Values[key]
	return value, ok
}

func TestHotkeyAccountSyncEnabledEnv(t *testing.T) {
	for _, value := range []string{"on", "1", "true", "yes", " ON "} {
		t.Setenv(hotkeyAccountSyncEnv, value)
		if !hotkeyAccountSyncEnabled() {
			t.Fatalf("%q should enable account hotkey sync", value)
		}
	}
	for _, value := range []string{"", "off", "0", "false", "no", "vendor"} {
		t.Setenv(hotkeyAccountSyncEnv, value)
		if hotkeyAccountSyncEnabled() {
			t.Fatalf("%q should keep the vendor per-character layout", value)
		}
	}
}

func TestNormalizeHotkeySyncMode(t *testing.T) {
	for _, value := range []string{"single", "SINGLE", " per-character ", "character", "per_character"} {
		if got := normalizeHotkeySyncMode(value); got != hotkeySyncModeSingle {
			t.Fatalf("normalizeHotkeySyncMode(%q) = %q, want %q", value, got, hotkeySyncModeSingle)
		}
	}
	for _, value := range []string{"all", "ALL", "account"} {
		if got := normalizeHotkeySyncMode(value); got != hotkeySyncModeAll {
			t.Fatalf("normalizeHotkeySyncMode(%q) = %q, want %q", value, got, hotkeySyncModeAll)
		}
	}
}

func TestHotkeyRejectsUnknownAdminMode(t *testing.T) {
	service, _, _ := hotkeyAccountSyncFixture(t)
	ctx := context.Background()
	if _, err := service.adminAccountHotkeyMode(ctx, "account-1", "single"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.adminAccountHotkeyMode(ctx, "account-1", "unexpected"); err == nil {
		t.Fatal("management API accepted an unknown mode")
	}
	if got, err := service.adminAccountHotkeyMode(ctx, "account-1", ""); err != nil || got != "single" {
		t.Fatal("unknown mode changed the saved policy", got, err)
	}
}

func TestHotkeyAccountSyncReplaysAccountCharacters(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "on")
	service, session, repos := hotkeyAccountSyncFixture(t)
	blob := []byte("I01\t87\nI02\t65\n")

	service.syncHotkeyConfigToAccount(session, "account-1", "19", blob)

	encoded := hex.EncodeToString(blob)
	got, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope("20"), "hotkey_config_hex")
	if !found || got != encoded {
		t.Fatalf("character 20 hotkey_config_hex = %q (found=%v), want %q", got, found, encoded)
	}
	if source, _ := hotkeySettingValue(t, repos, characterHotkeyConfigScope("20"), "source"); source != "current_exe_op198_account_sync" {
		t.Fatalf("character 20 source = %q", source)
	}
	if _, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope("19"), "hotkey_config_hex"); found {
		t.Fatalf("source character must not be rewritten by the broadcast")
	}
	if _, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope("7"), "hotkey_config_hex"); found {
		t.Fatalf("other accounts must not receive the layout")
	}
	master, found := hotkeySettingValue(t, repos, accountHotkeySyncScope("account-1"), accountHotkeyMasterKey)
	if !found || master != encoded {
		t.Fatalf("account master = %q (found=%v), want %q", master, found, encoded)
	}
}

func TestHotkeyAccountSyncSkipsIdenticalLayout(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "on")
	service, session, repos := hotkeyAccountSyncFixture(t)
	blob := []byte("I01\t87\nI02\t65\n")
	encoded := hex.EncodeToString(blob)

	if err := service.saveCharacterSettingsValues(session, characterHotkeyConfigScope("20"), map[string]string{
		"hotkey_config_hex": encoded,
		"hotkey_config_len": "18",
		"source":            "current_exe_op198",
	}); err != nil {
		t.Fatalf("seed character 20: %v", err)
	}

	service.syncHotkeyConfigToAccount(session, "account-1", "19", blob)

	if source, _ := hotkeySettingValue(t, repos, characterHotkeyConfigScope("20"), "source"); source != "current_exe_op198" {
		t.Fatalf("identical layout must be left untouched, source = %q", source)
	}
}

func TestHotkeyAccountSyncHonoursSingleMode(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "on")
	service, session, repos := hotkeyAccountSyncFixture(t)
	ctx := context.Background()

	if mode, err := service.adminAccountHotkeyMode(ctx, "account-1", hotkeySyncModeSingle); err != nil || mode != hotkeySyncModeSingle {
		t.Fatalf("set single mode: mode=%q err=%v", mode, err)
	}

	service.syncHotkeyConfigToAccount(session, "account-1", "19", []byte("I01\t87\nI02\t65\n"))

	if _, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope("20"), "hotkey_config_hex"); found {
		t.Fatalf("single mode must not propagate to other characters")
	}
	if _, found := hotkeySettingValue(t, repos, accountHotkeySyncScope("account-1"), accountHotkeyMasterKey); found {
		t.Fatalf("single mode must not rewrite the account master layout")
	}
}

func TestHotkeyAdminAccountHotkeyModeRoundTrip(t *testing.T) {
	service, _, _ := hotkeyAccountSyncFixture(t)
	ctx := context.Background()

	if mode, err := service.adminAccountHotkeyMode(ctx, "account-1", ""); err != nil || mode != hotkeySyncModeAll {
		t.Fatalf("default mode = %q err=%v, want %q", mode, err, hotkeySyncModeAll)
	}
	if mode, err := service.adminAccountHotkeyMode(ctx, "account-1", "character"); err != nil || mode != hotkeySyncModeSingle {
		t.Fatalf("set per-character alias: mode=%q err=%v", mode, err)
	}
	if mode, err := service.adminAccountHotkeyMode(ctx, "account-1", ""); err != nil || mode != hotkeySyncModeSingle {
		t.Fatalf("read back mode = %q err=%v, want %q", mode, err, hotkeySyncModeSingle)
	}
	if mode, err := service.adminAccountHotkeyMode(ctx, "account-1", hotkeySyncModeAll); err != nil || mode != hotkeySyncModeAll {
		t.Fatalf("restore all mode: mode=%q err=%v", mode, err)
	}
	if _, err := service.adminAccountHotkeyMode(ctx, "  ", ""); err == nil || !strings.Contains(err.Error(), "账号") {
		t.Fatalf("missing account must be rejected, err=%v", err)
	}
}

func TestHotkeyNewCharacterInheritsAccountMaster(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "on")
	service, session, repos := hotkeyAccountSyncFixture(t)
	blob := []byte("I01\t87\nI02\t65\n")
	service.syncHotkeyConfigToAccount(session, "account-1", "19", blob)

	created := dnfrepo.CharacterRecord{CharacterID: "21", AccountID: "account-1", Job: "2", Level: 1}
	if err := repos.Character.Save(context.Background(), created); err != nil {
		t.Fatalf("save new character: %v", err)
	}
	service.seedHotkeyConfigForNewCharacter(session, created)

	encoded := hex.EncodeToString(blob)
	got, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope("21"), "hotkey_config_hex")
	if !found || got != encoded {
		t.Fatalf("new character hotkey_config_hex = %q (found=%v), want %q", got, found, encoded)
	}
	if source, _ := hotkeySettingValue(t, repos, characterHotkeyConfigScope("21"), "source"); source != "new_character_inherit_account_master" {
		t.Fatalf("new character source = %q", source)
	}
}

func TestHotkeyNewCharacterSeedDisabledByDefault(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "off")
	service, session, repos := hotkeyAccountSyncFixture(t)
	// Seed the account master directly; the seed step must stay inert when the
	// feature switch is off.
	if err := service.saveSettingsValues(session, accountHotkeySyncScope("account-1"), map[string]string{
		accountHotkeyMasterKey: hex.EncodeToString([]byte("I01\t87\nI02\t65\n")),
	}); err != nil {
		t.Fatalf("seed account master: %v", err)
	}

	created := dnfrepo.CharacterRecord{CharacterID: "22", AccountID: "account-1", Job: "3", Level: 1}
	if err := repos.Character.Save(context.Background(), created); err != nil {
		t.Fatalf("save new character: %v", err)
	}
	service.seedHotkeyConfigForNewCharacter(session, created)

	if _, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope("22"), "hotkey_config_hex"); found {
		t.Fatalf("seed must be skipped when %s is off", hotkeyAccountSyncEnv)
	}
}

func TestHotkeyNewCharacterSingleAfterAll(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "on")
	service, session, repos := hotkeyAccountSyncFixture(t)
	ctx := context.Background()
	service.syncHotkeyConfigToAccount(session, "account-1", "19", []byte("I01\t87\nI02\t65\n"))
	if _, found := hotkeySettingValue(t, repos, accountHotkeySyncScope("account-1"), accountHotkeyMasterKey); !found {
		t.Fatal("fixture did not create an account template")
	}
	if _, err := service.adminAccountHotkeyMode(ctx, "account-1", "single"); err != nil {
		t.Fatal(err)
	}
	created := dnfrepo.CharacterRecord{CharacterID: "21", AccountID: "account-1", Job: "2", Level: 1}
	if err := repos.Character.Save(ctx, created); err != nil {
		t.Fatal(err)
	}
	service.seedHotkeyConfigForNewCharacter(session, created)
	if _, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope("21"), "hotkey_config_hex"); found {
		t.Fatal("single mode inherited a stale account template")
	}
}

type hotkeyFailingSettings struct {
	dnfrepo.SettingsRepository
	loadScope string
	saveScope string
}

func (p hotkeyFailingSettings) Load(ctx context.Context, scope string) (dnfrepo.SettingsRecord, bool, error) {
	if scope == p.loadScope {
		return dnfrepo.SettingsRecord{}, false, errors.New("settings load failed")
	}
	return p.SettingsRepository.Load(ctx, scope)
}

func (p hotkeyFailingSettings) Save(ctx context.Context, record dnfrepo.SettingsRecord) error {
	if record.Scope == p.saveScope {
		return errors.New("settings save failed")
	}
	return p.SettingsRepository.Save(ctx, record)
}

func TestHotkeyAccountSyncRequiresValidPolicyAndSourceSave(t *testing.T) {
	for _, name := range []string{"successful save", "disabled", "invalid policy", "policy read error", "source save error", "no selection", "source belongs to another account"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(hotkeyAccountSyncEnv, "on")
			service, session, repos := hotkeyAccountSyncFixture(t)
			adapted := repos
			scope := accountHotkeySyncScope("account-1")
			switch name {
			case "disabled":
				t.Setenv(hotkeyAccountSyncEnv, "off")
			case "invalid policy":
				if err := repos.Settings.Save(context.Background(), dnfrepo.SettingsRecord{Scope: scope, Values: map[string]string{accountHotkeySyncModeKey: "unexpected"}}); err != nil {
					t.Fatal(err)
				}
			case "policy read error":
				adapted.Settings = hotkeyFailingSettings{SettingsRepository: repos.Settings, loadScope: scope}
			case "source save error":
				adapted.Settings = hotkeyFailingSettings{SettingsRepository: repos.Settings, saveScope: characterHotkeyConfigScope("19")}
			case "no selection":
				session.selectedCharacterID = 0
				t.Setenv(currentGameOptionEntryGuardEnv, "off")
			case "source belongs to another account":
				session.selectedCharacterID = 7
				session.initialTownRouteCharacterID = 7
			}
			service.repositoryProvider = func() (dnfrepo.Group, bool) { return adapted, true }
			blob := []byte("I01\t87\nI02\t65\n")
			if err := service.handleSaveGameOption2(session, append(binary.LittleEndian.AppendUint32(nil, uint32(len(blob))), blob...)); err != nil {
				t.Fatal(err)
			}
			wantSync := name == "successful save"
			if got, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope("20"), "hotkey_config_hex"); found != wantSync || found && got != hex.EncodeToString(blob) {
				t.Fatalf("unexpected sibling sync: %q (%v)", got, found)
			}
			if _, found := hotkeySettingValue(t, repos, scope, accountHotkeyMasterKey); found != wantSync {
				t.Fatalf("unexpected account template presence: %v", found)
			}
		})
	}
}

type hotkeyStaleCharacterList struct {
	dnfrepo.CharacterRepository
}

func (p hotkeyStaleCharacterList) ListByAccount(context.Context, string, int) ([]dnfrepo.CharacterRecord, error) {
	return []dnfrepo.CharacterRecord{
		{CharacterID: "7", AccountID: "account-2"},
		{CharacterID: "8", AccountID: "account-1"}, // already deleted from the live repository
		{CharacterID: "20", AccountID: "account-1"},
	}, nil
}

func TestHotkeyAccountSyncSkipsStaleOwnersAndUnreadableSettings(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "on")
	service, session, repos := hotkeyAccountSyncFixture(t)
	adapted := repos
	adapted.Character = hotkeyStaleCharacterList{repos.Character}
	adapted.Settings = hotkeyFailingSettings{SettingsRepository: repos.Settings, loadScope: characterHotkeyConfigScope("20")}
	service.repositoryProvider = func() (dnfrepo.Group, bool) { return adapted, true }

	service.syncHotkeyConfigToAccount(session, "account-1", "19", []byte("I01\t87\nI02\t65\n"))
	for _, id := range []string{"7", "8", "20"} {
		if _, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope(id), "hotkey_config_hex"); found {
			t.Errorf("unexpected broadcast to character %s", id)
		}
	}
}

func TestHotkeySyncRejectsUnusableNativeConfiguration(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "on")
	for _, blob := range []string{strings.Repeat("I01\t87\n", 200), "I01\t87\x00\n", "junk"} {
		service, session, repos := hotkeyAccountSyncFixture(t)
		service.syncHotkeyConfigToAccount(session, "account-1", "19", []byte(blob))
		if _, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope("20"), "hotkey_config_hex"); found {
			t.Errorf("invalid layout propagated: %d bytes", len(blob))
		}
		if _, found := hotkeySettingValue(t, repos, accountHotkeySyncScope("account-1"), accountHotkeyMasterKey); found {
			t.Errorf("invalid master: %d bytes", len(blob))
		}
		if err := service.saveSettingsValues(session, accountHotkeySyncScope("account-1"), map[string]string{accountHotkeyMasterKey: hex.EncodeToString([]byte(blob))}); err != nil {
			t.Fatal(err)
		}
		created := dnfrepo.CharacterRecord{AccountID: "account-1", CharacterID: "21", Job: "0", Level: 1}
		if err := repos.Character.Save(context.Background(), created); err != nil {
			t.Fatal(err)
		}
		service.seedHotkeyConfigForNewCharacter(session, created)
		if _, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope("21"), "hotkey_config_hex"); found {
			t.Errorf("new character inherited invalid layout: %d bytes", len(blob))
		}
	}
}

func TestHotkeySyncKeepsCreatorLayoutSeparate(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "on")
	s, p, r := hotkeyAccountSyncFixture(t)
	creator := dnfrepo.CharacterRecord{AccountID: "account-1", CharacterID: "21", Job: strconv.Itoa(int(csharpCreatorMageJob)), Level: 1}
	if err := r.Character.Save(context.Background(), creator); err != nil {
		t.Fatal(err)
	}
	s.syncHotkeyConfigToAccount(p, "account-1", "19", []byte("I01\t87\n"))
	s.seedHotkeyConfigForNewCharacter(p, creator)
	if _, found := hotkeySettingValue(t, r, characterHotkeyConfigScope("21"), "hotkey_config_hex"); found {
		t.Error("Creator inherited the normal bank")
	}
	s.syncHotkeyConfigToAccount(p, "account-1", "21", []byte("I01\t90\n"))
	if got, _ := hotkeySettingValue(t, r, characterHotkeyConfigScope("20"), "hotkey_config_hex"); got != hex.EncodeToString([]byte("I01\t87\n")) {
		t.Error("normal bank overwritten by Creator")
	}
}

func TestHotkeyAccountSyncSurvivesStaleGameOptionSave(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "on")
	service, session, repos := hotkeyAccountSyncFixture(t)
	ctx := context.Background()
	const account = "account-1"
	// A quick-chat save can read the full game-option record before op198
	// and the admin update, then replace that record after both return.
	if err := service.saveAccountGameOptionValues(session, account, map[string]string{"source": "current_exe_op197"}); err != nil {
		t.Fatal(err)
	}
	stale, found, err := repos.Settings.Load(ctx, accountGameOptionScope(account))
	if err != nil || !found {
		t.Fatal("missing initial game options", err)
	}
	blob := []byte("I01\t87\n")
	service.syncHotkeyConfigToAccount(session, account, "19", blob)
	if _, err := service.adminAccountHotkeyMode(ctx, account, "single"); err != nil {
		t.Fatal(err)
	}
	stale.Values["quickchat_bank0_hex"] = "abcd"
	if err := repos.Settings.Save(ctx, stale); err != nil {
		t.Fatal(err)
	}
	if got, err := service.adminAccountHotkeyMode(ctx, account, ""); err != nil || got != "single" {
		t.Errorf("game option save lost hotkey policy: %q, %v", got, err)
	}
	if _, err := service.adminAccountHotkeyMode(ctx, account, "all"); err != nil {
		t.Fatal(err)
	}
	created := dnfrepo.CharacterRecord{AccountID: account, CharacterID: "21", Job: "2", Level: 1}
	if err := repos.Character.Save(ctx, created); err != nil {
		t.Fatal(err)
	}
	service.seedHotkeyConfigForNewCharacter(session, created)
	if got, _ := hotkeySettingValue(t, repos, characterHotkeyConfigScope("21"), "hotkey_config_hex"); got != hex.EncodeToString(blob) {
		t.Errorf("game option save lost hotkey template: %q", got)
	}
}

func TestHotkeyAccountSyncRechecksSoftDeletedCharacter(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "on")
	service, session, repos := hotkeyAccountSyncFixture(t)
	deleted := dnfrepo.CharacterRecord{CharacterID: "20", AccountID: "account-1", Job: "1", Level: 60, Stats: map[string]int64{"delete_flag": 1}}
	if err := repos.Character.Save(context.Background(), deleted); err != nil {
		t.Fatal(err)
	}
	repos.Character = hotkeyStaleCharacterList{repos.Character}
	service.repositoryProvider = func() (dnfrepo.Group, bool) { return repos, true }
	service.syncHotkeyConfigToAccount(session, "account-1", "19", []byte("I01\t87\n"))
	if _, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope("20"), "hotkey_config_hex"); found {
		t.Fatal("stale account list caused a write to a deleted character")
	}
}
