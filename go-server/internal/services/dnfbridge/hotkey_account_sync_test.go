package dnfbridge

import (
	"context"
	"encoding/hex"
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
	for _, value := range []string{"", "all", "ALL", "account", "whatever"} {
		if got := normalizeHotkeySyncMode(value); got != hotkeySyncModeAll {
			t.Fatalf("normalizeHotkeySyncMode(%q) = %q, want %q", value, got, hotkeySyncModeAll)
		}
	}
}

func TestHotkeyAccountSyncReplaysAccountCharacters(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "on")
	service, session, repos := hotkeyAccountSyncFixture(t)
	blob := []byte("I01\tK001\t0\t0\tg20\t0\t1\n")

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
	master, found := hotkeySettingValue(t, repos, accountGameOptionScope("account-1"), accountHotkeyMasterKey)
	if !found || master != encoded {
		t.Fatalf("account master = %q (found=%v), want %q", master, found, encoded)
	}
}

func TestHotkeyAccountSyncSkipsIdenticalLayout(t *testing.T) {
	t.Setenv(hotkeyAccountSyncEnv, "on")
	service, session, repos := hotkeyAccountSyncFixture(t)
	blob := []byte("I01\tK001\t0\t0\tg20\t0\t1\n")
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

	service.syncHotkeyConfigToAccount(session, "account-1", "19", []byte("I01\tK001\t0\t0\tg20\t0\t1\n"))

	if _, found := hotkeySettingValue(t, repos, characterHotkeyConfigScope("20"), "hotkey_config_hex"); found {
		t.Fatalf("single mode must not propagate to other characters")
	}
	if _, found := hotkeySettingValue(t, repos, accountGameOptionScope("account-1"), accountHotkeyMasterKey); found {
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
	blob := []byte("I01\tK001\t0\t0\tg20\t0\t1\n")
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
	if err := service.saveAccountGameOptionValues(session, "account-1", map[string]string{
		accountHotkeyMasterKey: hex.EncodeToString([]byte("I01\tK001\t0\t0\tg20\t0\t1\n")),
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
