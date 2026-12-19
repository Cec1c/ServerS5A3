package dnfbridge

// Server-tail retirement only; never callback, actor or reward authorization.
// Access holds townMu. Pointer identity separates consecutive return routes.
const currentTownEnterSelectReasonCompletedReturnTailPending = "completed_dungeon_return_town_scene_tail_pending"

type currentCompletedTownSceneTailOwner struct {
	characterID   uint16
	channelID     int
	serverID      int
	ownerContext  byte
	connectionID  string
	clientSettled bool
}

func currentCompletedTownSceneTailOwnerMatchesLocked(s *gameSession, o *currentCompletedTownSceneTailOwner) bool {
	return s != nil && o != nil && s.completedTownSceneTailOwner == o && o.characterID != 0 &&
		s.selectedCharacterID == o.characterID && s.channel.ID == o.channelID &&
		s.channel.ServerID == o.serverID && s.connID == o.connectionID && currentTownActorOwnerContext(s) == o.ownerContext
}
func armCurrentCompletedTownSceneTailOwnerLocked(s *gameSession, characterID uint16) {
	if s == nil || characterID == 0 || s.selectedCharacterID != characterID ||
		s.initialTownRouteCharacterID != characterID || s.initialTownRouteStage < currentInitialTownRoutePlayerStateSent ||
		!s.sceneBootstrapTailDeferred || s.sceneBootstrapTailSent || s.initialTownLegacySceneReadyAccepted {
		return
	}
	s.completedTownSceneTailOwner = &currentCompletedTownSceneTailOwner{characterID: characterID,
		channelID: s.channel.ID, serverID: s.channel.ServerID, connectionID: s.connID, ownerContext: currentTownActorOwnerContext(s)}
}
func captureCurrentCompletedTownSceneTailOwnerLocked(s *gameSession) *currentCompletedTownSceneTailOwner {
	if s == nil {
		return nil
	}
	o := s.completedTownSceneTailOwner
	if !currentCompletedTownSceneTailOwnerMatchesLocked(s, o) || s.initialTownRouteCharacterID != o.characterID ||
		s.initialTownRouteStage < currentInitialTownRoutePlayerStateSent || !s.sceneBootstrapTailDeferred ||
		s.sceneBootstrapTailSent || s.initialTownLegacySceneReadyAccepted {
		return nil
	}
	return o
}
func finishCurrentCompletedTownSceneTailAfterAreaCommitLocked(s *gameSession, o *currentCompletedTownSceneTailOwner) {
	if !currentCompletedTownSceneTailOwnerMatchesLocked(s, o) || s.townSceneReadyCharacterID != o.characterID ||
		s.initialTownRouteCharacterID != 0 || s.initialTownRouteStage != currentInitialTownRouteIdle ||
		!s.sceneBootstrapTailDeferred || s.sceneBootstrapTailSent || s.initialTownLegacySceneReadyAccepted {
		return
	}
	s.sceneBootstrapTailDeferred = false
	resetCurrentDeferredSelectSceneTailProgress(s)
	s.completedTownSceneTailOwner = nil
}

// currentCompletedTownReturnPendingSettlementLocked reports whether a
// completed-dungeon return has emitted op24 + town actor rebuild, but the
// client has not yet proven town landing via op35, town op37, SET_USER_AREA,
// or deferred select-scene tail completion. Caller holds townMu.
func currentCompletedTownReturnPendingSettlementLocked(s *gameSession) bool {
	if s == nil {
		return false
	}
	o := s.completedTownSceneTailOwner
	return o != nil && !o.clientSettled && currentCompletedTownSceneTailOwnerMatchesLocked(s, o)
}

func currentCompletedTownReturnPendingSettlement(s *gameSession) bool {
	if s == nil {
		return false
	}
	s.townMu.Lock()
	defer s.townMu.Unlock()
	return currentCompletedTownReturnPendingSettlementLocked(s)
}

func markCurrentCompletedTownReturnSettledLocked(s *Service, session *gameSession) {
	if s == nil || session == nil {
		return
	}
	o := session.completedTownSceneTailOwner
	if o == nil || o.clientSettled || !currentCompletedTownSceneTailOwnerMatchesLocked(session, o) {
		return
	}
	o.clientSettled = true
	// 客户端以 op35/op37/SET_USER_AREA 等信号证明已真正落在城镇；回城路线在
	// op24 之前的配对 Buff 回放会被 op24 后的角色重建清空，这里补发一次已登记
	// 的 Buff 投影，让原生 Buff 窗口继续保持"已设置"。sendBuffSwapReapply 不取
	// townMu（initial_town_route_packets.go 的配对回放同样在 townMu 内调用）。
	if err := s.sendBuffSwapReapply(session, "completed_dungeon_return_town_landing_settled"); err != nil {
		s.logGameEvent(session, "game-buff-swap-completed-return-reapply-failed",
			"source", "completed_dungeon_return_town_landing_settled",
			"error", err)
	}
}

func markCurrentCompletedTownReturnSettled(s *Service, session *gameSession) {
	if s == nil || session == nil {
		return
	}
	session.townMu.Lock()
	markCurrentCompletedTownReturnSettledLocked(s, session)
	session.townMu.Unlock()
}
