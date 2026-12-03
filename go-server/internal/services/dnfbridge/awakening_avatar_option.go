package dnfbridge

import (
	"context"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

// The paired native 2254F80 sender exports exactly 0xBA bytes (93 u16 words).
// Native 0125A264/012600FB bind graphicpanel16 control 109 ("转职/觉醒特效")
// to u16 word 1 (bytes 2..3), mapped positively by 022C61B2/020072FB to
// user_state_bits bit 1 (0x02).
// Native 0125E35C/01262C81 bind graphicpanel18 control 130 ("觉醒装扮")
// to u16 word 74 (bytes 148..149), mapped inversely by 022C61D6/02007332 to
// user_state_bits bit 4 (0x10). Full-avatar visibility is the distinct bit 3.
type currentAccountVisualOptions struct {
	growTypeEffect  uint16
	awakeningAvatar uint16
}

func currentAccountVisualOptionsFromBlob(blob []byte) (currentAccountVisualOptions, bool) {
	if len(blob) != 186 ||
		blob[3] != 0 || blob[2] > 1 ||
		blob[149] != 0 || blob[148] > 1 {
		return currentAccountVisualOptions{}, false
	}
	return currentAccountVisualOptions{
		growTypeEffect:  uint16(blob[2]),
		awakeningAvatar: uint16(blob[148]),
	}, true
}

func currentAwakeningAvatarOption(blob []byte) (uint16, bool) {
	opts, ok := currentAccountVisualOptionsFromBlob(blob)
	if !ok {
		return 0, false
	}
	return opts.awakeningAvatar, true
}

const (
	currentGrowTypeEffectUserStateMask  int64 = 0x02
	currentAwakeningAvatarUserStateMask int64 = 0x10
)

func awakeningAvatarOwnerCurrent(session *gameSession, characterID uint16, generation uint64) bool {
	return session != nil &&
		session.selectedCharacterID == characterID &&
		session.characterGeneration == generation
}

func applyCurrentVisualOptionsToCharacter(
	ctx context.Context,
	characters repo.CharacterRepository,
	characterID string,
	accountID string,
	opts currentAccountVisualOptions,
) (bool, error) {
	if characters == nil || opts.growTypeEffect > 1 || opts.awakeningAvatar > 1 {
		return false, fmt.Errorf("awakening option owner unavailable")
	}
	character, found, err := characters.Load(ctx, characterID)
	if err != nil {
		return false, err
	}
	if !found || strings.TrimSpace(character.AccountID) != accountID {
		return false, fmt.Errorf("awakening option owner mismatch")
	}
	bits := int64(3)
	if character.Stats != nil {
		if saved, exists := character.Stats["user_state_bits"]; exists {
			bits = saved
		}
	}
	if bits < 0 || bits > 0xff {
		return false, fmt.Errorf("awakening option invalid state")
	}
	next := bits &^ (currentGrowTypeEffectUserStateMask | currentAwakeningAvatarUserStateMask)
	if opts.growTypeEffect != 0 {
		next |= currentGrowTypeEffectUserStateMask
	}
	if opts.awakeningAvatar == 0 {
		next |= currentAwakeningAvatarUserStateMask
	}
	if next == bits {
		return false, nil
	}
	character = repo.CloneCharacter(character)
	if character.Stats == nil {
		character.Stats = map[string]int64{}
	}
	character.Stats["user_state_bits"] = next
	if err := repo.SaveCharacterFields(ctx, characters, character, repo.CharacterFieldStats); err != nil {
		return false, err
	}
	return true, nil
}

// saveCurrentAwakeningAvatarGameOption persists op197 and its derived actor bits
// (word 1 -> bit 1 grow-type effect, word 74 -> inverse bit 4 awakening avatar)
// in one transaction. CharacterSettlement deliberately hides account settings,
// so use the existing account+character+settings boundary without invoking any
// shop operation. The caller sends op357 only after this commits.
func (s *Service) saveCurrentAwakeningAvatarGameOption(
	session *gameSession,
	accountID string,
	blob []byte,
	opts currentAccountVisualOptions,
) (bool, error) {
	if s == nil || session == nil || session.selectedCharacterID == 0 || opts.growTypeEffect > 1 || opts.awakeningAvatar > 1 {
		return false, fmt.Errorf("awakening option owner unavailable")
	}
	characterID := session.selectedCharacterID
	generation := session.characterGeneration
	characterKey := strconv.Itoa(int(characterID))
	repos, ok := s.repositoryGroup()
	if !ok || repos.CeraShopAssets == nil || repos.Settings == nil {
		return false, fmt.Errorf("awakening option transaction unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()

	changed := false
	err := repos.CeraShopAssets.WithinCeraShopAssets(
		ctx, accountID, characterKey, accountGameOptionScope(accountID),
		func(_ repo.AccountRepository, characters repo.CharacterRepository, _ repo.InventoryRepository, _ repo.EquipmentRepository, settings repo.SettingsRepository) error {
			if !awakeningAvatarOwnerCurrent(session, characterID, generation) ||
				strings.TrimSpace(s.accountIDForSession(session)) != accountID {
				return fmt.Errorf("awakening option owner changed")
			}
			if settings == nil {
				return errSettingsRepositoryUnavailable
			}
			var err error
			changed, err = applyCurrentVisualOptionsToCharacter(
				ctx, characters, characterKey, accountID, opts)
			if err != nil {
				return err
			}
			return s.saveSettingsValuesUsingRepository(
				ctx,
				settings,
				session,
				accountGameOptionScope(accountID),
				map[string]string{
					"main_game_option_hex": hex.EncodeToString(blob),
					"main_game_option_len": strconv.Itoa(len(blob)),
					"source":               "current_exe_op197",
				},
			)
		},
	)
	if err != nil {
		return false, err
	}
	return changed, nil
}

// syncCurrentAwakeningAvatarOption is independent of the one-shot account
// notice and DNFBRIDGE_GAME_OPTION_NOTI. Every selected character entry and
// switch applies the persisted account visual options before actor construction.
func (s *Service) syncCurrentAwakeningAvatarOption(session *gameSession, characterID uint16) (bool, error) {
	if s == nil || session == nil || characterID == 0 ||
		s.options.currentClientVersion != "official-24.9" ||
		session.selectedCharacterID != characterID {
		return false, nil
	}
	accountID := strings.TrimSpace(s.accountIDForSession(session))
	if accountID == "" {
		return false, nil
	}
	generation := session.characterGeneration
	characterKey := strconv.Itoa(int(characterID))
	repos, ok := s.repositoryGroup()
	if !ok || repos.CeraShopAssets == nil || repos.Settings == nil {
		return false, fmt.Errorf("awakening option transaction unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()

	changed := false
	err := repos.CeraShopAssets.WithinCeraShopAssets(
		ctx, accountID, characterKey, accountGameOptionScope(accountID),
		func(_ repo.AccountRepository, characters repo.CharacterRepository, _ repo.InventoryRepository, _ repo.EquipmentRepository, settings repo.SettingsRepository) error {
			if !awakeningAvatarOwnerCurrent(session, characterID, generation) ||
				strings.TrimSpace(s.accountIDForSession(session)) != accountID {
				return fmt.Errorf("awakening option owner changed")
			}
			if settings == nil {
				return errSettingsRepositoryUnavailable
			}
			record, found, err := settings.Load(ctx, accountGameOptionScope(accountID))
			if err != nil || !found {
				return err
			}
			opts, known := currentAccountVisualOptionsFromBlob(decodeSettingsHex(record.Values["main_game_option_hex"]))
			if !known {
				return nil
			}
			changed, err = applyCurrentVisualOptionsToCharacter(
				ctx, characters, characterKey, accountID, opts)
			return err
		},
	)
	if err != nil {
		return false, err
	}
	return changed, nil
}
