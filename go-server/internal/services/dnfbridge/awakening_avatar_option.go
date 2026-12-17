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

func effectiveCharacterUserStateBits(stats map[string]int64) byte {
	if stats != nil {
		if saved, exists := stats["user_state_bits"]; exists && saved >= 0 && saved <= 0xff {
			return byte(saved)
		}
	}
	return currentActorDefaultUserStateBits
}

// projectCharacterTownAreaState keeps non-zero town area_state bit 1 aligned
// with the character's persisted user_state_bits bit 1 so op23/op24 town area
// transitions (native 026A1CB0 -> 0252E6F0) never overwrite the grow-type /
// second-awakening effect toggle back to enabled. Zero area_state (e.g. Fiend
// War battlefield) is preserved untouched.
func projectCharacterTownAreaState(rawAreaState int64, stats map[string]int64) byte {
	if rawAreaState <= 0 || rawAreaState > 0xff {
		if rawAreaState < 0 {
			return 0
		}
		if rawAreaState > 0xff {
			return 0xff
		}
		return 0
	}
	bits := effectiveCharacterUserStateBits(stats)
	projected := byte(rawAreaState) &^ byte(currentGrowTypeEffectUserStateMask)
	projected |= bits & byte(currentGrowTypeEffectUserStateMask)
	return projected
}

// applyCharacterVisualOptionsToGameOptionBlob patches word 1 (control 109) and
// word 74 (control 130) on a copy of the 186-byte account option blob from the
// currently selected character's own user_state_bits so 0x00AD matches the
// character's independent visual preference instead of another character's save.
func applyCharacterVisualOptionsToGameOptionBlob(blob []byte, stats map[string]int64) []byte {
	if len(blob) != 186 {
		return blob
	}
	out := append([]byte(nil), blob...)
	bits := effectiveCharacterUserStateBits(stats)
	if bits&byte(currentGrowTypeEffectUserStateMask) != 0 {
		out[2] = 1
	} else {
		out[2] = 0
	}
	out[3] = 0
	if bits&byte(currentAwakeningAvatarUserStateMask) == 0 {
		out[148] = 1
	} else {
		out[148] = 0
	}
	out[149] = 0
	return out
}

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
) (bool, byte, bool, error) {
	if characters == nil || opts.growTypeEffect > 1 || opts.awakeningAvatar > 1 {
		return false, 0, false, fmt.Errorf("awakening option owner unavailable")
	}
	character, found, err := characters.Load(ctx, characterID)
	if err != nil {
		return false, 0, false, err
	}
	if !found || strings.TrimSpace(character.AccountID) != accountID {
		return false, 0, false, fmt.Errorf("awakening option owner mismatch")
	}
	bits := int64(3)
	if character.Stats != nil {
		if saved, exists := character.Stats["user_state_bits"]; exists {
			bits = saved
		}
	}
	if bits < 0 || bits > 0xff {
		return false, 0, false, fmt.Errorf("awakening option invalid state")
	}
	next := bits &^ (currentGrowTypeEffectUserStateMask | currentAwakeningAvatarUserStateMask)
	if opts.growTypeEffect != 0 {
		next |= currentGrowTypeEffectUserStateMask
	}
	if opts.awakeningAvatar == 0 {
		next |= currentAwakeningAvatarUserStateMask
	}
	areaChanged := false
	hasAreaState := false
	nextAreaState := byte(0)
	if character.Stats != nil {
		if savedArea, exists := character.Stats["area_state"]; exists && savedArea > 0 && savedArea <= 0xff {
			hasAreaState = true
			nextAreaState = (byte(savedArea) &^ byte(currentGrowTypeEffectUserStateMask)) | byte(next&currentGrowTypeEffectUserStateMask)
			if int64(nextAreaState) != savedArea {
				areaChanged = true
			}
		}
	}
	if next == bits && !areaChanged {
		return false, nextAreaState, hasAreaState, nil
	}
	character = repo.CloneCharacter(character)
	if character.Stats == nil {
		character.Stats = map[string]int64{}
	}
	character.Stats["user_state_bits"] = next
	if hasAreaState {
		character.Stats["area_state"] = int64(nextAreaState)
	}
	if err := repo.SaveCharacterFields(ctx, characters, character, repo.CharacterFieldStats); err != nil {
		return false, 0, false, err
	}
	return next != bits, nextAreaState, hasAreaState, nil
}

// saveCurrentAwakeningAvatarGameOption persists op197 (account-wide non-visual
// settings) and the selected character's own visual bits (word 1 -> bit 1
// grow-type effect, word 74 -> inverse bit 4 awakening avatar, plus town
// area_state bit 1) in one transaction. Visual choices remain character-scoped
// and are not propagated to other characters on the account.
func (s *Service) saveCurrentAwakeningAvatarGameOption(
	session *gameSession,
	accountID string,
	blob []byte,
	opts currentAccountVisualOptions,
) (bool, byte, bool, error) {
	if s == nil || session == nil || session.selectedCharacterID == 0 || opts.growTypeEffect > 1 || opts.awakeningAvatar > 1 {
		return false, 0, false, fmt.Errorf("awakening option owner unavailable")
	}
	characterID := session.selectedCharacterID
	generation := session.characterGeneration
	characterKey := strconv.Itoa(int(characterID))
	repos, ok := s.repositoryGroup()
	if !ok || repos.CeraShopAssets == nil || repos.Settings == nil {
		return false, 0, false, fmt.Errorf("awakening option transaction unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()

	changed := false
	areaState := byte(0)
	hasAreaState := false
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
			changed, areaState, hasAreaState, err = applyCurrentVisualOptionsToCharacter(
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
		return false, 0, false, err
	}
	return changed, areaState, hasAreaState, nil
}

// syncCurrentAwakeningAvatarOption preserves per-character visual choices
// (control 109 grow-type/awakening effect and control 130 awakening costume)
// instead of overwriting them from the shared account op197 blob on character
// selection. Each character's own dnf_characters.user_state_bits is the
// authoritative source for roster mode2, town mode0/op23/op24, and op00AD
// projection.
func (s *Service) syncCurrentAwakeningAvatarOption(session *gameSession, characterID uint16) (bool, error) {
	return false, nil
}
