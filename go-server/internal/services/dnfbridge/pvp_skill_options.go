package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strconv"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

const (
	optionBytes = 2 * currentCharacterOptionWordCount
	cdStart     = 2 * currentCharacterOptionCDListFirstIndex
	cdBytes     = 2 * 2 * currentCharacterOptionCDListTreeEntries
	lockStart   = 2 * currentCharacterOptionLockFirstIndex
	lockBytes   = 2 * 2 * currentCharacterOptionLockBankEntries
)

func pvpSkillOptionScope(id string) string { return "character:" + id + ":pvp_skill_option_v1" }

// 紧凑存档按 CD 双页、锁定双页顺序保存，不包含通用选项。
func skillOptionBytes(blob []byte) []byte {
	data := make([]byte, 0, cdBytes+lockBytes)
	data = append(data, blob[cdStart:cdStart+cdBytes]...)
	return append(data, blob[lockStart:lockStart+lockBytes]...)
}

func overlaySkillOptions(blob, data []byte) {
	if len(data) != cdBytes+lockBytes {
		data = bytes.Repeat([]byte{0xff}, cdBytes+lockBytes)
	}
	copy(blob[cdStart:cdStart+cdBytes], data[:cdBytes])
	copy(blob[lockStart:lockStart+lockBytes], data[cdBytes:])
}

// 原生 390 固定读取 512 字节。无存档时按厂商模板写入 word 0，空槽为 0xffff。
func nativeCharacterOptionFrame(frame []byte) []byte {
	if blob, ok := characterOptionPayload(frame); ok {
		return frame[:4+len(blob)]
	}
	out := bytes.Repeat([]byte{0xff}, 4+optionBytes)
	binary.LittleEndian.PutUint32(out, optionBytes)
	binary.LittleEndian.PutUint16(out[4:], 1)
	return out
}

func characterOptionValues(frame []byte) map[string]string {
	return map[string]string{
		"character_option_body_hex": hex.EncodeToString(frame),
		"character_option_hex":      hex.EncodeToString(frame[4:]),
		"character_option_len":      strconv.Itoa(len(frame) - 4),
		"source":                    "current_exe_op447",
	}
}

func (s *Service) savePVPSkillOptions(session *gameSession, id string, frame []byte) ([]byte, error) {
	repos, ok := s.repositoryGroup()
	if !ok || repos.CharacterSettlement == nil {
		return nil, errSettingsRepositoryUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	var previous []byte
	err := repos.CharacterSettlement.WithinCharacterSettlement(ctx, id, func(tx repo.Group) error {
		if tx.Settings == nil {
			return errSettingsRepositoryUnavailable
		}
		character, found, err := tx.Character.Load(ctx, id)
		if err != nil {
			return err
		}
		if !found || character.AccountID != s.accountIDForSession(session) {
			return fmt.Errorf("PVP skill option owner mismatch")
		}
		ordinary, _, err := tx.Settings.Load(ctx, characterOptionScope(id))
		if err != nil {
			return err
		}
		oldFrame, _ := characterOptionNoticeFrame(ordinary.Values)
		if len(oldFrame) > 0 {
			if _, valid := characterOptionPayload(oldFrame); !valid {
				return fmt.Errorf("invalid saved character option frame")
			}
		}
		old := nativeCharacterOptionFrame(oldFrame)[4:]
		pvp, found, err := tx.Settings.Load(ctx, pvpSkillOptionScope(id))
		if err != nil {
			return err
		}
		if found {
			previous = bytes.Clone(old)
			overlaySkillOptions(previous, decodeSettingsHex(pvp.Values["skill_words_hex"]))
		}
		// 同一事务内将通用部分合回普通帧，保留普通频道的锁和 CD。
		shared := bytes.Clone(frame)
		overlaySkillOptions(shared[4:], skillOptionBytes(old))
		if err := s.saveSettingsValuesUsingRepository(ctx, tx.Settings, session, characterOptionScope(id), characterOptionValues(shared)); err != nil {
			return err
		}
		return s.saveSettingsValuesUsingRepository(ctx, tx.Settings, session, pvpSkillOptionScope(id), map[string]string{
			"skill_words_hex": hex.EncodeToString(skillOptionBytes(frame[4:])),
			"source":          "current_exe_op447",
		})
	})
	return previous, err
}
