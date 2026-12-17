package dnfbridge

import (
	"context"
	"fmt"
	"strconv"

	dnfitemlock "longheng.io/server/internal/modules/dnf/itemlock"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// buildCurrentItemLockSnapshotForSession reads the durable lock owner after
// the selected actor's containers have been built. The client does not infer
// this state from an item row, so even an all-unlocked inventory must receive
// the explicit empty op251 list.
func (s *Service) buildCurrentItemLockSnapshotForSession(ctx context.Context, session *gameSession) ([]byte, bool) {
	return s.buildCurrentItemLockSnapshotForSessionWithSnapshot(ctx, session, nil)
}

func (s *Service) buildCurrentItemLockSnapshotForSessionWithSnapshot(
	ctx context.Context,
	session *gameSession,
	snapshot *selectInventoryBootstrapSnapshot,
) ([]byte, bool) {
	if s == nil || session == nil || session.selectedCharacterID == 0 {
		return nil, false
	}
	repositories, ok := s.repositoryGroup()
	if !ok || repositories.Inventory == nil {
		return nil, false
	}
	if snapshot != nil && snapshot.hasInventory {
		if !snapshot.found {
			return dnfitemlock.BuildLockListSnapshot(dnfrepo.InventoryRecord{}), true
		}
		return dnfitemlock.BuildLockListSnapshot(snapshot.inventory), true
	}
	characterID := strconv.Itoa(int(session.selectedCharacterID))
	record, found, err := repositories.Inventory.Load(ctx, characterID)
	if err != nil {
		s.logPacketEvent("game-upper-select-item-lock-snapshot-deferred",
			"conn_id", session.connID,
			"channel_id", session.channel.ID,
			"char_id", session.selectedCharacterID,
			"reason", "inventory_load_failed",
			"err", err)
		return nil, false
	}
	if !found {
		return dnfitemlock.BuildLockListSnapshot(record), true
	}
	return dnfitemlock.BuildLockListSnapshot(record), true
}

func (s *Service) sendCurrentSelectItemLockSnapshot(session *gameSession, source string, body []byte) error {
	if session == nil {
		return fmt.Errorf("selected item-lock snapshot requires a game session")
	}
	s.logPacketEvent("game-upper-select-item-lock-snapshot-send",
		"conn_id", session.connID,
		"channel_id", session.channel.ID,
		"source", source,
		"char_id", session.selectedCharacterID,
		"msg_id", dnfitemlock.LockListMessageID,
		"classification", 0,
		"body_len", len(body),
		"sequence", "current_exe_op13_selected_containers_then_op251_complete_lock_state")
	return s.sendGameUpperRawClass(session, dnfitemlock.LockListMessageID, body, 0)
}

func (s *Service) sendCurrentSelectedItemLockSnapshot(session *gameSession, source string) error {
	if session == nil || session.selectedCharacterID == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), currentRepositorySnapshotTimeout)
	defer cancel()
	body, ok := s.buildCurrentItemLockSnapshotForSession(ctx, session)
	if !ok {
		return fmt.Errorf("selected character %d item-lock snapshot unavailable", session.selectedCharacterID)
	}
	return s.sendCurrentSelectItemLockSnapshot(session, source, body)
}

func isItemLockSupportedListType(listType byte) bool {
	switch listType {
	case 0, 1, 2, 7:
		return true
	default:
		return false
	}
}

// sendCurrentSelectedItemLockSnapshotIfAny 在非登录的 op13 整容器重建后补发 op251 黄锁列表。
// 客户端在收到 op13 时会销毁并重建容器内所有 CItem 对象，新建对象不带黄锁（黄锁不在 0x77 行里），
// 若不补发 op251 则整理背包/仓库/时装或整表刷新后所有黄锁图标均会消失。
// 仅在角色存在至少一条有效锁定时下发（len(body) > 2），无锁时不产生多余帧。
func (s *Service) sendCurrentSelectedItemLockSnapshotIfAny(session *gameSession, source string) error {
	if session == nil || session.selectedCharacterID == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), currentRepositorySnapshotTimeout)
	defer cancel()
	body, ok := s.buildCurrentItemLockSnapshotForSession(ctx, session)
	if !ok || len(body) <= 2 {
		return nil
	}
	return s.sendCurrentSelectItemLockSnapshot(session, source, body)
}
