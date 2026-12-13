package dnfbridge

import (
	"context"
	"encoding/hex"
	"errors"
	"hash/maphash"
	"os"
	"strconv"
	"strings"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

const (
	hotkeyAccountSyncEnv            = "DNFBRIDGE_HOTKEY_ACCOUNT_SYNC"
	hotkeyAccountSyncCharacterLimit = 64
	accountHotkeyMasterKey          = "hotkey_master_hex"
	accountHotkeySyncModeKey        = "hotkey_sync_mode"
	hotkeySyncModeAll               = "all"
	hotkeySyncModeSingle            = "single"
)

var hotkeyAccountLockSeed = maphash.MakeSeed()

// Game options and quick chat replace the whole game-option record. Keep
// the account policy and templates out of their read-modify-write cycle.
func accountHotkeySyncScope(accountID string) string {
	return "account:" + strings.TrimSpace(accountID) + ":hotkey_sync"
}

// Serialize hotkey writes and policy changes for the same account in this service.
func (s *Service) lockAccountHotkeys(accountID string) func() {
	lock := &s.hotkeyAccountLocks[maphash.String(hotkeyAccountLockSeed, accountID)%uint64(len(s.hotkeyAccountLocks))]
	lock.Lock()
	return lock.Unlock
}

func hotkeyAccountSyncEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(hotkeyAccountSyncEnv))) {
	case "on", "1", "true", "yes":
		return true
	default:
		return false
	}
}

var errAccountHotkeyModeMissingAccount = errors.New("账号ID不能为空")
var errAccountHotkeyModeInvalid = errors.New("键位同步策略须为 all 或 single")

func normalizeHotkeySyncMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case hotkeySyncModeSingle, "character", "per_character", "per-character":
		return hotkeySyncModeSingle
	case hotkeySyncModeAll, "account":
		return hotkeySyncModeAll
	default:
		return ""
	}
}

func currentAccountHotkeySyncMode(record dnfrepo.SettingsRecord) string {
	mode, hasPolicy := record.Values[accountHotkeySyncModeKey]
	if !hasPolicy {
		return hotkeySyncModeAll
	}
	return normalizeHotkeySyncMode(mode)
}

func (s *Service) adminAccountHotkeyMode(ctx context.Context, accountID, mode string) (string, error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return "", errAccountHotkeyModeMissingAccount
	}
	defer s.lockAccountHotkeys(accountID)()
	repos, ok := s.repositoryGroup()
	if !ok || repos.Settings == nil {
		return "", errSettingsRepositoryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, createWriteTimeout)
	defer cancel()
	scope := accountHotkeySyncScope(accountID)
	if strings.TrimSpace(mode) == "" {
		record, _, err := repos.Settings.Load(ctx, scope)
		if err != nil {
			return "", err
		}
		normalized := currentAccountHotkeySyncMode(record)
		if normalized == "" {
			return "", errAccountHotkeyModeInvalid
		}
		return normalized, nil
	}
	normalized := normalizeHotkeySyncMode(mode)
	if normalized == "" {
		return "", errAccountHotkeyModeInvalid
	}
	if err := s.saveSettingsValuesUsingRepository(ctx, repos.Settings, nil, scope, map[string]string{
		accountHotkeySyncModeKey: normalized,
	}); err != nil {
		return "", err
	}
	return normalized, nil
}

// The native 454 reader has a fixed buffer including the terminator.
// Only propagate the text format used by the current client. Leave other
// op198 payloads to the existing character-local save path.
func usableAccountHotkeyLayout(blob []byte) bool {
	if len(blob) == 0 || len(blob) >= 0x578 {
		return false
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSuffix(string(blob), "\n"), "\n") {
		key, code, found := strings.Cut(strings.TrimSuffix(line, "\r"), "\t")
		if !found || !creatorConfigKeyID.MatchString(key) || seen[key] {
			return false
		}
		if _, err := strconv.ParseUint(code, 10, 16); err != nil {
			return false
		}
		seen[key] = true
	}
	return true
}

// Normal and Creator configurations use separate native key banks.
func hotkeyTemplateKey(ctx context.Context, repo dnfrepo.CharacterRepository, accountID, id string) string {
	character, found, err := dnfrepo.LoadCharacterMirrorStats(ctx, repo, id, "delete_flag")
	if err != nil || !found || character.CharacterID != id || character.AccountID != accountID || character.Stats["delete_flag"] != 0 {
		return ""
	}
	job, err := strconv.ParseUint(strings.TrimSpace(character.Job), 10, 8)
	if err != nil {
		return ""
	}
	if byte(job) == csharpCreatorMageJob {
		return "hotkey_creator_master_hex"
	}
	return accountHotkeyMasterKey
}

// The op198 handler holds the source account's hotkey lock.
func (s *Service) syncHotkeyConfigToAccount(session *gameSession, accountID, sourceCharacterID string, blob []byte) {
	if !hotkeyAccountSyncEnabled() || accountID == "" || sourceCharacterID == "" || !usableAccountHotkeyLayout(blob) {
		return
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.Character == nil || repos.Settings == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()

	scope := accountHotkeySyncScope(accountID)
	settings, _, err := repos.Settings.Load(ctx, scope)
	if err != nil || currentAccountHotkeySyncMode(settings) != hotkeySyncModeAll {
		return
	}
	key := hotkeyTemplateKey(ctx, repos.Character, accountID, sourceCharacterID)
	if key == "" {
		return
	}
	records, err := repos.Character.ListByAccount(ctx, accountID, hotkeyAccountSyncCharacterLimit)
	if err != nil {
		s.logWarn("dnfbridge hotkey account sync list failed", "account_id", accountID, "error", err)
		return
	}
	encoded := hex.EncodeToString(blob)
	if err := s.saveSettingsValuesUsingRepository(ctx, repos.Settings, session, scope, map[string]string{
		key: encoded,
	}); err != nil {
		s.logWarn("dnfbridge account hotkey template save failed", "account_id", accountID, "error", err)
		return
	}
	values := map[string]string{
		"hotkey_config_hex": encoded,
		"hotkey_config_len": strconv.Itoa(len(blob)),
		"source":            "current_exe_op198_account_sync",
	}
	for i, record := range records {
		if i == hotkeyAccountSyncCharacterLimit || ctx.Err() != nil {
			break
		}
		id := record.CharacterID
		if id == "" || id == sourceCharacterID || record.AccountID != accountID ||
			hotkeyTemplateKey(ctx, repos.Character, accountID, id) != key {
			continue
		}
		target := characterHotkeyConfigScope(id)
		current, _, err := repos.Settings.Load(ctx, target)
		if err != nil {
			s.logWarn("dnfbridge hotkey target settings read failed", "char_id", id, "error", err)
			continue
		}
		if current.Values["hotkey_config_hex"] == encoded {
			continue
		}
		if err := s.saveSettingsValuesUsingRepository(ctx, repos.Settings, session, target, values); err != nil {
			s.logWarn("dnfbridge hotkey account sync save failed", "char_id", id, "error", err)
		}
	}
}

func (s *Service) seedHotkeyConfigForNewCharacter(session *gameSession, created dnfrepo.CharacterRecord) {
	if !hotkeyAccountSyncEnabled() || created.CharacterID == "" || created.AccountID == "" {
		return
	}
	defer s.lockAccountHotkeys(created.AccountID)()
	repos, ok := s.repositoryGroup()
	if !ok || repos.Settings == nil || repos.Character == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	record, found, err := repos.Settings.Load(ctx, accountHotkeySyncScope(created.AccountID))
	if err != nil || !found || currentAccountHotkeySyncMode(record) != hotkeySyncModeAll {
		return
	}
	key := hotkeyTemplateKey(ctx, repos.Character, created.AccountID, created.CharacterID)
	if key == "" {
		return
	}
	master := record.Values[key]
	if len(master) >= 2*0x578 {
		return
	}
	blob, err := hex.DecodeString(master)
	if err != nil || !usableAccountHotkeyLayout(blob) {
		return
	}
	target := characterHotkeyConfigScope(created.CharacterID)
	current, _, err := repos.Settings.Load(ctx, target)
	if err != nil || current.Values["hotkey_config_hex"] != "" {
		return
	}
	if err := s.saveSettingsValuesUsingRepository(ctx, repos.Settings, session, target, map[string]string{
		"hotkey_config_hex": master,
		"hotkey_config_len": strconv.Itoa(len(blob)),
		"source":            "new_character_inherit_account_master",
	}); err != nil {
		s.logWarn("dnfbridge new character hotkey seed failed", "char_id", created.CharacterID, "error", err)
	}
}
