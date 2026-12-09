package dnfbridge

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"strconv"
	"strings"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// hotkeyAccountSyncEnv enables the optional account-wide hotkey synchronisation.
// The vendor protocol persists the key layout per character and only carries a
// single account-scoped slot; with this switch on, every explicit in-game save
// from the option window is replayed onto the other characters of the account
// and remembered as the account master layout so freshly created characters
// start from it instead of the PVF default.
const hotkeyAccountSyncEnv = "DNFBRIDGE_HOTKEY_ACCOUNT_SYNC"

// hotkeyAccountSyncCharacterLimit bounds the per-account replay. The vendor slot
// limit is 32; the extra room keeps future slot expansions covered.
const hotkeyAccountSyncCharacterLimit = 64

// accountHotkeyMasterKey is stored in the account game_option scope and holds
// the most recent explicit layout, reused as the seed for new characters.
const accountHotkeyMasterKey = "hotkey_master_hex"

func hotkeyAccountSyncEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(hotkeyAccountSyncEnv))) {
	case "on", "1", "true", "yes":
		return true
	default:
		return false
	}
}

var errAccountHotkeyModeMissingAccount = errors.New("账号ID不能为空")

const (
	hotkeySyncModeAll    = "all"
	hotkeySyncModeSingle = "single"
)

// accountHotkeySyncModeKey selects whether a save propagates to every character
// of the account ("all", the default) or only to the character being played.
const accountHotkeySyncModeKey = "hotkey_sync_mode"

func normalizeHotkeySyncMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case hotkeySyncModeSingle, "character", "per_character", "per-character":
		return hotkeySyncModeSingle
	default:
		return hotkeySyncModeAll
	}
}

// adminAccountHotkeyMode reads (empty mode) or writes the per-account policy.
func (s *Service) adminAccountHotkeyMode(ctx context.Context, accountID, mode string) (string, error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return "", errAccountHotkeyModeMissingAccount
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.Settings == nil {
		return "", errSettingsRepositoryUnavailable
	}
	if strings.TrimSpace(mode) == "" {
		record, found, err := repos.Settings.Load(ctx, accountGameOptionScope(accountID))
		if err != nil {
			return "", err
		}
		if !found {
			return hotkeySyncModeAll, nil
		}
		return normalizeHotkeySyncMode(record.Values[accountHotkeySyncModeKey]), nil
	}
	normalized := normalizeHotkeySyncMode(mode)
	if err := s.saveSettingsValuesUsingRepository(ctx, repos.Settings, nil, accountGameOptionScope(accountID), map[string]string{
		accountHotkeySyncModeKey: normalized,
	}); err != nil {
		return "", err
	}
	return normalized, nil
}

func (s *Service) currentAccountHotkeySyncMode(ctx context.Context, accountID string) string {
	repos, ok := s.repositoryGroup()
	if !ok || repos.Settings == nil {
		return hotkeySyncModeAll
	}
	record, found, err := repos.Settings.Load(ctx, accountGameOptionScope(accountID))
	if err != nil || !found {
		return hotkeySyncModeAll
	}
	return normalizeHotkeySyncMode(record.Values[accountHotkeySyncModeKey])
}

// syncHotkeyConfigToAccount replays one saved hotkey layout onto the other
// characters of the account and records it as the account master layout.
// Identical layouts are skipped, and failures are logged only: the original
// per-character save must never fail because of the optional broadcast.
func (s *Service) syncHotkeyConfigToAccount(session *gameSession, accountID, sourceCharacterID string, blob []byte) {
	if s == nil || strings.TrimSpace(accountID) == "" || len(blob) == 0 {
		return
	}
	if s.currentAccountHotkeySyncMode(context.Background(), accountID) == hotkeySyncModeSingle {
		s.logGameEvent(session, "game-account-hotkey-sync-skipped",
			"account_id", accountID,
			"reason", "per_character_mode")
		return
	}
	encoded := hex.EncodeToString(blob)
	if err := s.saveAccountGameOptionValues(session, accountID, map[string]string{
		accountHotkeyMasterKey: encoded,
		"source":               "current_exe_op198_account_master",
	}); err != nil {
		s.logWarn("dnfbridge account hotkey master save failed",
			"account_id", accountID,
			"error", err)
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.Character == nil || repos.Settings == nil {
		s.logWarn("dnfbridge hotkey account sync skipped",
			"account_id", accountID,
			"reason", "repository_unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	records, err := repos.Character.ListByAccount(ctx, accountID, hotkeyAccountSyncCharacterLimit)
	if err != nil {
		s.logWarn("dnfbridge hotkey account sync list failed",
			"account_id", accountID,
			"error", err)
		return
	}
	synced := 0
	unchanged := 0
	for _, record := range records {
		characterID := strings.TrimSpace(record.CharacterID)
		if characterID == "" || characterID == sourceCharacterID {
			continue
		}
		scope := characterHotkeyConfigScope(characterID)
		if current, found, loadErr := repos.Settings.Load(ctx, scope); loadErr == nil && found {
			if current.Values["hotkey_config_hex"] == encoded {
				unchanged++
				continue
			}
		}
		if saveErr := s.saveCharacterSettingsValues(session, scope, map[string]string{
			"hotkey_config_hex": encoded,
			"hotkey_config_len": strconv.Itoa(len(blob)),
			"source":            "current_exe_op198_account_sync",
		}); saveErr != nil {
			s.logWarn("dnfbridge hotkey account sync save failed",
				"account_id", accountID,
				"char_id", characterID,
				"error", saveErr)
			continue
		}
		synced++
	}
	if synced > 0 || unchanged > 0 {
		s.logGameEvent(session, "game-account-hotkey-config-synced",
			"account_id", accountID,
			"source_char_id", sourceCharacterID,
			"blob_len", len(blob),
			"characters", len(records),
			"synced", synced,
			"unchanged", unchanged)
	}
}

// seedHotkeyConfigForNewCharacter copies the account master layout onto a
// character that was just created, so the client's first option push carries
// the account layout instead of the PVF default.
func (s *Service) seedHotkeyConfigForNewCharacter(session *gameSession, created dnfrepo.CharacterRecord) {
	if s == nil || !hotkeyAccountSyncEnabled() {
		return
	}
	characterID := strings.TrimSpace(created.CharacterID)
	accountID := strings.TrimSpace(created.AccountID)
	if characterID == "" || accountID == "" {
		return
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.Settings == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	record, found, err := repos.Settings.Load(ctx, accountGameOptionScope(accountID))
	if err != nil || !found {
		return
	}
	master := strings.TrimSpace(record.Values[accountHotkeyMasterKey])
	if master == "" {
		return
	}
	blob, decodeErr := hex.DecodeString(master)
	if decodeErr != nil || len(blob) == 0 {
		return
	}
	if err := s.saveCharacterSettingsValues(session, characterHotkeyConfigScope(characterID), map[string]string{
		"hotkey_config_hex": master,
		"hotkey_config_len": strconv.Itoa(len(blob)),
		"source":            "new_character_inherit_account_master",
	}); err != nil {
		s.logWarn("dnfbridge new character hotkey seed failed",
			"account_id", accountID,
			"char_id", characterID,
			"error", err)
		return
	}
	s.logGameEvent(session, "game-new-character-hotkey-seeded",
		"account_id", accountID,
		"char_id", characterID,
		"blob_len", len(blob))
}
