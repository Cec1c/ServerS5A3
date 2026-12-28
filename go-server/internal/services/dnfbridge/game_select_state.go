package dnfbridge

import (
	"context"
	"strconv"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfequip "longheng.io/server/internal/modules/dnf/equip"
	dnfpvp "longheng.io/server/internal/modules/dnf/pvp"
)

func (s *Service) sendSelectCharacterState(session *gameSession, body []byte) error {
	if len(body) < 11 {
		s.logPacketEvent("game-select-character-body-short",
			"conn_id", session.connID,
			"body_len", len(body))
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), currentRepositorySnapshotTimeout)
	defer cancel()
	charID, _, selectedCharacter, hasCharacter, slot := s.resolveSelectedCharacter(ctx, session, body)
	if s.gmEditProtectionEnabled() && !hasCharacter {
		return nil
	}
	if s.options.currentClientVersion == "official-24.9" && hasCharacter && currentCharacterRenamePending(selectedCharacter) {
		return s.sendCharacterBootstrap(session, "pending_rename_legacy_select_retry")
	}
	if !s.currentLukeChannelSelectionAllowed(ctx, session, selectedCharacter) {
		return s.rejectCurrentLukeChannelSelection(session, selectedCharacter)
	}
	if hasCharacter && dnfpvp.IsPrivateCharacter(selectedCharacter) && !isPVPChannel(session.channel) {
		session.pendingPVPPrivateChannelSwitch = true
		return nil
	}
	s.bindGameSessionCharacter(session, charID)
	if hasCharacter && !s.currentRenameSelectionStillCurrent(ctx, session, selectedCharacter) {
		return s.handleUpperReturnSelectCharacter(session, nil)
	}
	// 与 upper 选角入口同一条口径：先补齐账号级记录再往下走（见
	// account_record_bootstrap.go）。
	s.ensureAccountRecordsForSelection(ctx, session, accountRecordBootstrapLegacySource)
	if hasCharacter {
		if _, err := s.resetCurrentLuckyFatigueOnSelect(ctx, session); err != nil {
			s.logGameEvent(session, "选角疲劳燃烧重置失败", "角色编号", charID, "原因", err)
			return err
		}
	}
	// 成功选角后记录该账号最后选中的角色（account_last_online_character.go）：
	// 好友离线时用它恢复"上次在线角色"。只认真实在线 owner，失败不打断选角。
	s.rememberLastOnlineCharacter(ctx, session, charID)
	if hasCharacter {
		s.persistCurrentSelectorAdventureInfoSlot(ctx, session, slot)
	}
	s.cleanupExpiredNameTagOnSelect(ctx, session, charID)
	s.logGameEvent(session, "game-select-character-state-selected", "slot", slot, "char_id", charID)
	// NoPack.exe 0x2FBC9B0 type=3 S2C reads u32,u8,u8,u32,u8.
	if err := s.sendGame(
		session,
		byte(dnfenum.GameCmdCommand),
		uint16(dnfenum.GameTypeSelectCharacter),
		append([]byte(nil), body[:11]...),
	); err != nil {
		return err
	}
	if hasCharacter {
		return s.sendCurrentLuckyCharacterStateForSelect(session)
	}
	return nil
}

func (s *Service) cleanupExpiredNameTagOnSelect(
	ctx context.Context,
	session *gameSession,
	characterID uint16,
) {
	if characterID == 0 {
		return
	}
	repositories, ok := s.repositoryGroup()
	if !ok {
		return
	}
	owner, err := dnfequip.NewOwner(repositories)
	if err != nil {
		s.logGameEvent(session, "game-name-tag-card-expired-cleanup-failed",
			"char_id", characterID,
			"error", err)
		return
	}
	result, err := owner.CleanupExpiredNameTag(ctx, dnfequip.CleanupExpiredNameTagCommand{
		AccountID:   s.accountIDForSession(session),
		CharacterID: strconv.FormatUint(uint64(characterID), 10),
		SlotIndex:   currentNameTagEquipmentSlot,
	})
	if err != nil {
		s.logGameEvent(session, "game-name-tag-card-expired-cleanup-failed",
			"char_id", characterID,
			"error", err)
		return
	}
	if result.Changed {
		s.logGameEvent(session, "game-name-tag-card-expired-cleaned",
			"char_id", characterID,
			"item_id", result.ItemID,
			"expired_at", result.ExpiredAt,
			"equipment_removed", result.EquipmentRemoved)
	}
}
