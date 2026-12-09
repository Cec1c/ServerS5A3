package dnfbridge

import (
	"context"
	"encoding/binary"
	"strconv"

	"longheng.io/server/internal/modules/dnf/dnfenum"
)

type remoteActorEquipmentProjectionContextKey struct{}

// withRemoteActorEquipmentProjection marks a context that builds actor equipment
// projection for another viewer (town co-presence, peer inspection, peer buff view).
// Such builds may pass the target actor's session, so they MUST NEVER mutate the
// actor's local pending guardian-gem or title-enchant refresh state.
func withRemoteActorEquipmentProjection(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, remoteActorEquipmentProjectionContextKey{}, true)
}

func isRemoteActorEquipmentProjection(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(remoteActorEquipmentProjectionContextKey{}).(bool)
	return v
}

func (r *csharpLegacyUserInfoReader) ownsCurrentGuardianGemProjection() bool {
	if r == nil {
		return false
	}
	if isRemoteActorEquipmentProjection(r.ctx) {
		return false
	}
	_, peerProjection := dungeonPartyPeerSkillPageTarget(r.ctx)
	return !peerProjection && r.session != nil && r.session.selectedCharacterID != 0 && r.characterID == strconv.Itoa(int(r.session.selectedCharacterID))
}

func (r *csharpLegacyUserInfoReader) resetCurrentGuardianGemRow() {
	if !r.ownsCurrentGuardianGemProjection() {
		return
	}
	r.session.guardianGemRefreshMu.Lock()
	r.session.pendingGuardianGemCharacterID = r.session.selectedCharacterID
	r.session.pendingGuardianGemRow = nil
	r.session.guardianGemRefreshMu.Unlock()
}

func (r *csharpLegacyUserInfoReader) noteCurrentGuardianGemRow(row currentItemListEntry) {
	if !r.ownsCurrentGuardianGemProjection() || binary.LittleEndian.Uint16(row.data[:2]) != uint16(currentGuildMedalActorSlot) || !currentGuardianGemRawSocketOccupied(row.data[:]) {
		return
	}
	copied := row
	r.session.guardianGemRefreshMu.Lock()
	r.session.pendingGuardianGemCharacterID = r.session.selectedCharacterID
	r.session.pendingGuardianGemRow = &copied
	r.session.guardianGemRefreshMu.Unlock()
}

// The full mode1 builder already read the durable equipment snapshot. Replay
// that exact medal row once, after creation; do not reload unrelated containers.
func (s *Service) sendSelectedActorGuardianGemRowRefresh(session *gameSession, source string) error {
	if s == nil || session == nil || session.selectedCharacterID == 0 {
		return nil
	}
	session.guardianGemRefreshMu.Lock()
	if session.pendingGuardianGemCharacterID != session.selectedCharacterID || session.pendingGuardianGemRow == nil {
		session.guardianGemRefreshMu.Unlock()
		return nil
	}
	row := *session.pendingGuardianGemRow
	session.guardianGemRefreshMu.Unlock()

	if binary.LittleEndian.Uint16(row.data[:2]) != uint16(currentGuildMedalActorSlot) || !currentGuardianGemRawSocketOccupied(row.data[:]) {
		return nil
	}
	body := buildCurrentItemUpdateBody(currentSocketListEquipment, []currentItemListEntry{row})
	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketWalkoutPartyMember), body, 0); err != nil {
		return err
	}
	session.guardianGemRefreshMu.Lock()
	if session.pendingGuardianGemCharacterID == session.selectedCharacterID {
		session.pendingGuardianGemRow = nil
	}
	session.guardianGemRefreshMu.Unlock()
	s.logGameEvent(session, "game-current-guardian-gem-actor-row-refresh", "source", source, "item_id", binary.LittleEndian.Uint32(row.data[2:6]), "actor_slot", currentGuildMedalActorSlot)
	return nil
}

// deferSelectedActorGuardianGemRowRefreshUntilFinishLoading keeps the exact
// mode1-generation medal row alive through dungeon room activation. The
// current client applies the worn-equipment object only after the
// op120/op3/op37/op30/op19/buff-swap entry sequence, so replaying list-3 op14
// earlier can be overwritten by that activation. Other full actor rebuilds
// continue to use sendSelectedActorGuardianGemRowRefresh immediately.
func (s *Service) deferSelectedActorGuardianGemRowRefreshUntilFinishLoading(session *gameSession, source string) {
	if session == nil {
		return
	}
	session.guardianGemRefreshMu.Lock()
	if session.selectedCharacterID == 0 ||
		session.pendingGuardianGemCharacterID != session.selectedCharacterID ||
		session.pendingGuardianGemRow == nil {
		session.pendingGuardianGemAwaitFinishLoading = false
		session.guardianGemRefreshMu.Unlock()
		return
	}
	row := *session.pendingGuardianGemRow
	if binary.LittleEndian.Uint16(row.data[:2]) != uint16(currentGuildMedalActorSlot) ||
		!currentGuardianGemRawSocketOccupied(row.data[:]) {
		session.pendingGuardianGemAwaitFinishLoading = false
		session.guardianGemRefreshMu.Unlock()
		return
	}
	session.pendingGuardianGemAwaitFinishLoading = true
	session.guardianGemRefreshMu.Unlock()
	if s != nil {
		s.logGameEvent(session, "game-current-guardian-gem-actor-row-refresh-deferred",
			"source", source,
			"item_id", binary.LittleEndian.Uint32(row.data[2:6]),
			"actor_slot", currentGuildMedalActorSlot,
			"deferred_until", "dungeon_finish_loading_after_op19_op120_and_buff_swap",
			"reason", "room_activation_precedes_the_current_client_equipment_apply_boundary")
	}
}

func hasDeferredSelectedActorGuardianGemRowRefresh(session *gameSession) bool {
	if session == nil {
		return false
	}
	session.guardianGemRefreshMu.Lock()
	defer session.guardianGemRefreshMu.Unlock()
	return session.pendingGuardianGemAwaitFinishLoading
}

func (s *Service) sendDeferredSelectedActorGuardianGemRowRefresh(session *gameSession, source string) error {
	if session == nil {
		return nil
	}
	session.guardianGemRefreshMu.Lock()
	await := session.pendingGuardianGemAwaitFinishLoading
	charID := session.selectedCharacterID
	hasRow := charID != 0 && session.pendingGuardianGemCharacterID == charID && session.pendingGuardianGemRow != nil
	session.guardianGemRefreshMu.Unlock()

	if !await {
		return nil
	}
	if charID == 0 {
		clearDeferredSelectedActorGuardianGemRowRefresh(session)
		return nil
	}
	if hasRow {
		if err := s.sendSelectedActorGuardianGemRowRefresh(session, source); err != nil {
			// The exact mode1-generation row and the deferred marker survive a
			// failed write so a later finish-loading retry can resend it.
			return err
		}
	} else if s != nil {
		// Defensive fallback: if the cached mode1 medal snapshot was cleared
		// before op37 arrived, authoritatively reload worn medal slot 32 from
		// Equipment repository instead of leaving guardian gems empty in dungeon.
		if err := s.sendSelectedGuardianGemWornMedalRefresh(session, source+"_fallback_load"); err != nil {
			return err
		}
	}
	clearDeferredSelectedActorGuardianGemRowRefresh(session)
	return nil
}

func clearDeferredSelectedActorGuardianGemRowRefresh(session *gameSession) {
	if session != nil {
		session.guardianGemRefreshMu.Lock()
		session.pendingGuardianGemAwaitFinishLoading = false
		session.guardianGemRefreshMu.Unlock()
	}
}
