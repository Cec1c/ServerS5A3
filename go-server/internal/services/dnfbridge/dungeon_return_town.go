package dnfbridge

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

type currentDungeonTownTransition struct {
	TownID         byte
	AreaID         byte
	ActorObjectKey uint16
	PositionX      int16
	PositionY      int16
	Direction      byte
	AreaState      byte
	PositionSource string
	Body           []byte
}

func (s *Service) handleDungeonBackToVillage(session *gameSession, body []byte) error {
	if session == nil {
		return nil
	}
	// 「返回城镇」在现场只看到"没反应"，所以收到请求就先记一条：能区分
	// "客户端根本没发" / "发了但被门禁拒绝" / "发了且已处理"。
	s.logGameEvent(session, "game-dungeon-back-to-village-request-received",
		"char_id", session.selectedCharacterID,
		"body_len", len(body),
		"has_runtime", session.dungeon.runtime != nil,
		"enter_select_sent", session.enterSelectDungeonSent,
		"enter_select_ack_sent", session.enterSelectDungeonAckSent,
		"enter_select_context_sent", session.enterSelectDungeonContextSent,
		"party_id", runtimePartyStateSnapshot(session).PartyID)
	if len(body) != 0 {
		s.logGameEvent(session, "game-dungeon-back-to-village-blocked",
			"body_len", len(body),
			"reason", "current_exe_op132_body_must_be_empty")
		return nil
	}
	if session.selectedCharacterID == 0 {
		s.logGameEvent(session, "game-dungeon-back-to-village-blocked",
			"body_len", len(body),
			"reason", "selected_character_missing")
		return nil
	}
	selectedCharacterID := session.selectedCharacterID
	session.dungeon.mu.Lock()
	completedOrdinary := currentOrdinaryCompletedTownExitOwner(session, session.dungeon.runtime)
	closedLukeEnergy := s.currentLukeClosedEnergyExitReady(session, session.dungeon.runtime)
	session.dungeon.mu.Unlock()
	if completedOrdinary || closedLukeEnergy {
		// 通关结算界面与42共用奖励屏障及完整城镇重建。
		return s.handleCurrentDungeonTownExitRequest(session, body, uint16(dnfenum.CmdPacketBack2Village))
	}

	if s.isCurrentTagTournamentChannel(session) && session.tagTournamentBattle != nil {
		if err := s.closeCurrentTagTournamentForReturn(session); err != nil {
			s.logGameEvent(session, "帝国竞技场返回休息室等待结算重试", "error", err)
			return nil
		}
	}

	if _, err := s.persistCurrentActiveTutorialExit(
		session,
		selectedCharacterID,
		"confirmed_mid_tutorial_bodyless_op132_back_to_village",
	); err != nil {
		s.logGameEvent(session, "game-dungeon-back-to-village-blocked",
			"char_id", selectedCharacterID,
			"reason", "confirmed_tutorial_abandonment_persistence_failed",
			"error", err)
		return nil
	}

	// The current client uses the same bodyless op132 from two distinct owners:
	// an active dungeon run and the town-side dungeon-selection page.  The
	// latter has no dungeon runtime by design, so require the request-driven
	// op15/op27 selector context before allowing that branch.
	session.dungeon.mu.Lock()
	hasDungeonRuntime := session.dungeon.runtime != nil && session.dungeon.runtime.Session != nil
	session.dungeon.mu.Unlock()
	selectorReady := false
	selectorReason := "active_dungeon_runtime_changed_before_return"
	if !hasDungeonRuntime {
		selectorReady, selectorReason = currentDungeonSelectTownReturnReady(session)
		if !selectorReady {
			s.logGameEvent(session, "game-dungeon-back-to-village-blocked",
				"char_id", selectedCharacterID,
				"body_len", len(body),
				"reason", selectorReason)
			return nil
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	transition, err := s.prepareCurrentDungeonTownTransitionForSession(ctx, session, selectedCharacterID)
	if err != nil {
		s.logGameEvent(session, "game-dungeon-back-to-village-blocked",
			"char_id", session.selectedCharacterID,
			"body_len", len(body),
			"reason", "persisted_town_transition_unavailable",
			"error", err)
		return nil
	}

	session.dungeon.mu.Lock()
	runtime := session.dungeon.runtime
	if runtime == nil || runtime.Session == nil {
		if session.selectedCharacterID != selectedCharacterID {
			selectorReady = false
			selectorReason = "selected_character_changed_before_dungeon_select_return"
		} else if !session.enterSelectDungeonSent || !session.enterSelectDungeonAckSent || !session.enterSelectDungeonContextSent {
			selectorReady = false
			selectorReason = "confirmed_dungeon_select_context_cleared_before_return"
		}
		if !selectorReady {
			s.logGameEvent(session, "game-dungeon-back-to-village-blocked",
				"char_id", selectedCharacterID,
				"town_id", transition.TownID,
				"area_id", transition.AreaID,
				"reason", selectorReason)
			session.dungeon.mu.Unlock()
			return nil
		}
		s.logGameEvent(session, "game-dungeon-select-back-to-village-op24-send",
			"char_id", session.selectedCharacterID,
			"request_msg_id", uint16(dnfenum.CmdPacketBack2Village),
			"response_msg_id", currentSceneTransitionMsgID,
			"classification", 0,
			"town_id", transition.TownID,
			"area_id", transition.AreaID,
			"row_count", 1,
			"actor_object_key", transition.ActorObjectKey,
			"position_x", transition.PositionX,
			"position_y", transition.PositionY,
			"direction", transition.Direction,
			"area_state", transition.AreaState,
			"position_source", transition.PositionSource,
			"body_len", len(transition.Body),
			"source", "current_exe_bodyless_op132_from_confirmed_dungeon_select_context",
			"body_source", "current_exe_sub_1D901D0_typed")
		if err := s.sendGameUpperRawClass(session, currentSceneTransitionMsgID, transition.Body, 0); err != nil {
			session.dungeon.mu.Unlock()
			return err
		}
		clearCurrentDungeonSelectContext(session)
		resetDungeonReturnSceneGates(session)
		session.returnTownFinishLoadingAckOnly = true
		session.confirmedDungeonReturnStatePending = true
		session.selectorReturnPresence = s.captureCurrentSelectorReturnPresence(session, transition)
		markBackToVillageEnterSelectPending(session)
		s.logGameEvent(session, "game-dungeon-select-back-to-village-committed",
			"char_id", session.selectedCharacterID,
			"town_id", transition.TownID,
			"area_id", transition.AreaID,
			"selector_context_cleared", true,
			"finish_loading_state_rearmed", true,
			"reason", "typed_op24_written_for_confirmed_town_side_dungeon_select_context")
		session.dungeon.mu.Unlock()
		clearCurrentTownSelectorOrigin(session)
		// ── 第 3 条：队长在选择页直接回城，队员**必须一起回城** ──────────────────
		//
		// 这条分支原来只管请求者本人（上面那一段），队员于是卡在选图页直到
		// 24.095 秒后自己发 op132（现场 `:239204` → `:239276`）。修法与证据见
		// `party_select_return_fanout.go` 文件头。**锁外调用**：任何时刻只持有
		// 一个 `member.dungeon.mu`。
		s.fanOutDungeonSelectReturnToPartyMembers(
			session,
			"dungeon_select_back_to_village_fanout",
		)
		return nil
	}
	if isPartyDungeonInitialEntryLoadingPendingLocked(session, runtime) {
		partyID := runtime.partyInstance.key.PartyID
		instanceID := runtime.partyInstance.id
		dungeonID := runtime.Dungeon.ID
		session.dungeon.mu.Unlock()
		setLauncherDiagnosticReasonCode(session, "stale_back_to_village_during_initial_party_loading")
		s.logGameEvent(session, "game-dungeon-back-to-village-blocked",
			"char_id", session.selectedCharacterID,
			"dungeon_id", dungeonID,
			"party_id", partyID,
			"instance_id", instanceID,
			"request_msg_id", uint16(dnfenum.CmdPacketBack2Village),
			"reason", "stale_back_to_village_during_initial_party_loading")
		return nil
	}
	defer session.dungeon.mu.Unlock()
	if runtime.townReturnPending {
		if b := session.tagTournamentBattle; b != nil && !b.returnRosterSent && runtime.townReturnOp24Sent {
			return s.queueCurrentTagTournamentReturnRoster(session, runtime)
		}
		session.confirmedDungeonReturnStatePending = false
		resetCurrentDungeonReturnAttempt(runtime)
		s.logGameEvent(session, "game-dungeon-back-to-village-retry",
			"char_id", session.selectedCharacterID,
			"request_msg_id", uint16(dnfenum.CmdPacketBack2Village),
			"reason", "explicit_current_exe_op132_retries_unconfirmed_transition")
	}
	return s.sendCurrentDungeonReturnToTownLocked(
		session,
		runtime,
		transition,
		uint16(dnfenum.CmdPacketBack2Village),
		"current_exe_bodyless_op132",
	)
}

// persistCurrentActiveTutorialExit records the player's explicit decision to
// leave an unfinished tutorial before any town transition packet is built.
// Both the in-dungeon give-up confirmation (op42) and the system-menu
// back-to-village confirmation (op132) use this boundary. Holding dungeon.mu
// keeps an immediate character switch from discarding the runtime before the
// durable character-stat update finishes.
func (s *Service) persistCurrentActiveTutorialExit(
	session *gameSession,
	characterID uint16,
	source string,
) (bool, error) {
	if session == nil || characterID == 0 {
		return false, nil
	}
	session.dungeon.mu.Lock()
	defer session.dungeon.mu.Unlock()

	runtime := session.dungeon.runtime
	if runtime == nil || runtime.Session == nil ||
		session.selectedCharacterID != characterID ||
		!dungeonRuntimeOwnsCharacter(runtime, characterID) ||
		runtime.Session.Snapshot().Run.Status != worldmap.DungeonRunActive ||
		!isPVFTutorialDungeon(runtime) {
		return false, nil
	}
	if runtime.tutorialCompletionPersisted {
		return true, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	previousFlag, err := s.persistCurrentDungeonTutorialCompletion(ctx, characterID)
	cancel()
	if err != nil {
		return false, err
	}
	runtime.tutorialCompletionPersisted = true
	applyCurrentDungeonTutorialCompletionStats(&runtime.Character)
	s.logGameEvent(session, "game-dungeon-tutorial-completion-persisted",
		"char_id", characterID,
		"dungeon_id", runtime.Dungeon.ID,
		"previous_tutorial_completed", previousFlag,
		"tutorial_completed", currentDungeonTutorialCompleteFlag,
		"town_id", newCharacterInitialTownID,
		"area_id", newCharacterInitialAreaID,
		"source", source)
	return true, nil
}

func currentDungeonSelectTownReturnReady(session *gameSession) (bool, string) {
	if session == nil || session.selectedCharacterID == 0 {
		return false, "selected_character_missing"
	}
	if !session.enterSelectDungeonSent || !session.enterSelectDungeonAckSent || !session.enterSelectDungeonContextSent {
		return false, "confirmed_dungeon_select_context_missing"
	}
	session.townMu.Lock()
	readyCharacterID := session.townSceneReadyCharacterID
	originBound := session.townSelectorOriginBound
	origin := session.townSelectorOriginSnapshot
	session.townMu.Unlock()
	if readyCharacterID == 0 || readyCharacterID != session.selectedCharacterID {
		return false, "dungeon_select_context_character_not_town_ready"
	}
	if !originBound || origin.CharacterID != session.selectedCharacterID {
		return false, "dungeon_select_context_town_origin_not_bound"
	}
	if !origin.PositionValid {
		return false, "dungeon_select_context_town_origin_position_missing"
	}
	return true, "current_town_dungeon_select_context_confirmed"
}

func clearCurrentDungeonSelectContext(session *gameSession) {
	if session == nil {
		return
	}
	session.enterSelectDungeonSent = false
	session.enterSelectDungeonAckSent = false
	session.enterSelectDungeonContextSent = false
	session.backToVillageEnterSelectPending = false
	// 离开选图世界：深渊派对准入那份 blocked 槽位缓存也必须一起清掉，否则下一次
	// 开选择页会把上一个区域/上一支队伍的槽位带出去。见 dungeon_hell_blocked_slots.go。
	clearHellBlockedSlots(session)
}

// markBackToVillageEnterSelectPending records the one scene-finalizer op15
// emitted by the current client after the typed op24 sent for system-menu
// op132. It is not a player request to reopen the dungeon selector.
// The arming instant is recorded as well: the suppression must only cover the
// op15 that follows the op24 immediately (the scene finalizer); a much later
// op15 is the player's own selector intent and must be answered.
func markBackToVillageEnterSelectPending(session *gameSession) {
	if session == nil {
		return
	}
	session.backToVillageEnterSelectPending = true
	session.backToVillageEnterSelectArmedAt = time.Now()
}

func (s *Service) prepareCurrentDungeonTownTransition(
	ctx context.Context,
	characterID uint16,
	sessions ...*gameSession,
) (currentDungeonTownTransition, error) {
	character, err := s.dungeonCharacter(ctx, characterID, sessions...)
	if err != nil {
		return currentDungeonTownTransition{}, err
	}
	townID, areaID, err := currentSceneTransitionLocation(character, true)
	if err != nil {
		return currentDungeonTownTransition{}, err
	}
	row, positionX, positionY, direction, areaState, err := currentDungeonTownTransitionRow(characterID, character.Stats)
	if err != nil {
		return currentDungeonTownTransition{}, err
	}
	body, err := buildCurrentSceneTransitionBody(townID, areaID, []currentSceneTransitionRow{row})
	if err != nil {
		return currentDungeonTownTransition{}, err
	}
	return currentDungeonTownTransition{
		TownID:         townID,
		AreaID:         areaID,
		ActorObjectKey: row.ObjectOrResourceKey,
		PositionX:      positionX,
		PositionY:      positionY,
		Direction:      direction,
		AreaState:      areaState,
		PositionSource: "character_repository_stats",
		Body:           body,
	}, nil
}

func (s *Service) prepareCurrentDungeonTownTransitionForSession(
	ctx context.Context,
	session *gameSession,
	characterID uint16,
) (currentDungeonTownTransition, error) {
	if isCurrentFiendWarChannel(session) {
		session.dungeon.mu.Lock()
		r := session.dungeon.runtime
		session.dungeon.mu.Unlock()
		if r != nil && r.raidEntry != nil {
			return s.prepareCurrentFiendWarReturn(session, r)
		}
	}
	transition, err := s.prepareCurrentDungeonTownTransition(ctx, characterID, session)
	if err != nil {
		return currentDungeonTownTransition{}, err
	}
	session.dungeon.mu.Lock()
	runtime := session.dungeon.runtime
	session.dungeon.mu.Unlock()
	if runtime != nil && runtime.Session != nil {
		if !dungeonRuntimeOwnsCharacter(runtime, characterID) {
			return currentDungeonTownTransition{}, fmt.Errorf(
				"%w: active runtime character owner mismatch",
				errCurrentDungeonTownReturnOriginUnavailable,
			)
		}
		if isPVFTutorialDungeon(runtime) {
			return transition, nil
		}
		return applyCurrentTownPositionSnapshotToTransition(
			transition,
			runtime.townReturnOrigin,
			characterID,
			"current_exe_op35_runtime_origin_snapshot",
		)
	}
	transition, _, err = s.applyCurrentTownPositionToTransition(session, characterID, transition)
	if err != nil {
		return currentDungeonTownTransition{}, err
	}
	if transition.PositionSource == "character_repository_stats" {
		return currentDungeonTownTransition{}, fmt.Errorf(
			"%w: selector return has no matching frozen op35 origin",
			errCurrentDungeonTownReturnOriginUnavailable,
		)
	}
	return transition, nil
}

func currentDungeonTownTransitionRow(
	characterID uint16,
	characterStats map[string]int64,
) (currentSceneTransitionRow, int16, int16, byte, byte, error) {
	if characterID == 0 {
		return currentSceneTransitionRow{}, 0, 0, 0, 0, fmt.Errorf("selected character id is zero")
	}
	if characterStats == nil {
		return currentSceneTransitionRow{}, 0, 0, 0, 0, fmt.Errorf("selected character stats not loaded")
	}
	positionX, hasPositionX := characterStats["pos_x"]
	if !hasPositionX {
		return currentSceneTransitionRow{}, 0, 0, 0, 0, fmt.Errorf("selected character pos_x not loaded")
	}
	positionY, hasPositionY := characterStats["pos_y"]
	if !hasPositionY {
		return currentSceneTransitionRow{}, 0, 0, 0, 0, fmt.Errorf("selected character pos_y not loaded")
	}
	direction, hasDirection := characterStats["direction"]
	if !hasDirection {
		return currentSceneTransitionRow{}, 0, 0, 0, 0, fmt.Errorf("selected character direction not loaded")
	}
	areaState, hasAreaState := characterStats["area_state"]
	if !hasAreaState {
		return currentSceneTransitionRow{}, 0, 0, 0, 0, fmt.Errorf("selected character area_state not loaded")
	}
	if positionX < -1<<15 || positionX > 1<<15-1 {
		return currentSceneTransitionRow{}, 0, 0, 0, 0, fmt.Errorf("selected character pos_x %d is outside i16", positionX)
	}
	if positionY < -1<<15 || positionY > 1<<15-1 {
		return currentSceneTransitionRow{}, 0, 0, 0, 0, fmt.Errorf("selected character pos_y %d is outside i16", positionY)
	}
	if direction < 0 || direction > int64(^byte(0)) {
		return currentSceneTransitionRow{}, 0, 0, 0, 0, fmt.Errorf("selected character direction %d is outside u8", direction)
	}
	if areaState < 0 || areaState > int64(^byte(0)) {
		return currentSceneTransitionRow{}, 0, 0, 0, 0, fmt.Errorf("selected character area_state %d is outside u8", areaState)
	}
	projectedAreaState := projectCharacterTownAreaState(areaState, characterStats)
	positionX16 := int16(positionX)
	positionY16 := int16(positionY)
	return currentSceneTransitionRow{
		ObjectOrResourceKey: currentSceneActorObjectKey(characterID),
		Value1:              uint16(positionX16),
		Value2:              uint16(positionY16),
		Value3:              byte(direction),
		Value4:              projectedAreaState,
	}, positionX16, positionY16, byte(direction), projectedAreaState, nil
}

// sendCurrentDungeonReturnToTownLocked starts the typed current-EXE town
// transition. A successful socket write is not a scene acknowledgement, so the
// dungeon runtime remains authoritative until a later town-side client request
// proves that the page transition completed. The caller must hold
// session.dungeon.mu so final completion, death reports, and op132 cannot race.
func (s *Service) sendCurrentDungeonReturnToTownLocked(
	session *gameSession,
	runtime *runtimeDungeonState,
	transition currentDungeonTownTransition,
	requestMsgID uint16,
	source string,
) error {
	if session == nil || runtime == nil || runtime.Session == nil || session.dungeon.runtime != runtime {
		return nil
	}
	snapshot := runtime.Session.Snapshot()
	if snapshot.Run.Status != worldmap.DungeonRunActive && snapshot.Run.Status != worldmap.DungeonRunCompleted {
		s.logGameEvent(session, "game-dungeon-back-to-village-blocked",
			"char_id", session.selectedCharacterID,
			"dungeon_id", snapshot.Run.DungeonID,
			"maze_index", snapshot.Run.MazeIndex,
			"run_status", snapshot.Run.Status,
			"reason", "dungeon_run_not_active")
		return nil
	}
	if err := s.recordCurrentActivityAbyss(session, runtime, snapshot.Scene, false); err != nil {
		return err
	}
	if runtime.raidEntry != nil && runtime.raidEntry.ChannelType == 42 {
		if err := s.restoreCurrentFiendWarCompletedLifeLocked(session, runtime, false); err != nil {
			return err
		}
	}
	s.cancelCurrentDungeonDeathReturnLocked(session, runtime, "town_return_transition_started")
	if !runtime.townReturnPending {
		runtime.townReturnPending = true
		setCurrentAikenSupportTitleProjection(session, nil)
		runtime.townReturnRequestMsgID = requestMsgID
		runtime.townReturnSource = source
		runtime.townReturnTransition = cloneCurrentDungeonTownTransition(transition)
	}
	transition = runtime.townReturnTransition

	if !runtime.townReturnOp24Sent {
		if err := s.clearCurrentEpicShopAppearanceLocked(session, runtime); err != nil {
			return err
		}
		if err := s.clearCurrentSecretShopLocked(session, runtime); err != nil {
			return err
		}
		s.logGameEvent(session, "game-dungeon-back-to-village-op24-send",
			"char_id", session.selectedCharacterID,
			"request_msg_id", requestMsgID,
			"response_msg_id", currentSceneTransitionMsgID,
			"classification", 0,
			"dungeon_id", snapshot.Run.DungeonID,
			"maze_index", snapshot.Run.MazeIndex,
			"room", snapshot.Run.Current.String(),
			"town_id", transition.TownID,
			"area_id", transition.AreaID,
			"row_count", 1,
			"actor_object_key", transition.ActorObjectKey,
			"position_x", transition.PositionX,
			"position_y", transition.PositionY,
			"direction", transition.Direction,
			"area_state", transition.AreaState,
			"position_source", transition.PositionSource,
			"body_len", len(transition.Body),
			"source", source,
			"body_source", "current_exe_sub_1D901D0_typed")
		if err := s.sendGameUpperRawClass(session, currentSceneTransitionMsgID, transition.Body, 0); err != nil {
			return err
		}
		runtime.townReturnOp24Sent = true
		if b := session.tagTournamentBattle; b != nil && b.prepared != nil && b.prepared.runtime == runtime {
			b.returnRosterSent = false
		}
		session.confirmedDungeonReturnStatePending = true
		session.selectorReturnPresence = nil
		markBackToVillageEnterSelectPending(session)
	}
	if err := s.queueCurrentTagTournamentReturnRoster(session, runtime); err != nil {
		return err
	}
	s.logGameEvent(session, "game-dungeon-back-to-village-pending",
		"char_id", session.selectedCharacterID,
		"dungeon_id", snapshot.Run.DungeonID,
		"maze_index", snapshot.Run.MazeIndex,
		"room", snapshot.Run.Current.String(),
		"run_status", snapshot.Run.Status,
		"town_id", transition.TownID,
		"area_id", transition.AreaID,
		"position_source", transition.PositionSource,
		"op24_sent", runtime.townReturnOp24Sent,
		"actor_state_sent", false,
		"runtime_retained", session.dungeon.runtime == runtime,
		"reason", "socket_write_is_not_client_scene_commit_and_mode0_is_not_safe_without_town_confirmation")
	return nil
}

// sendCurrentCompletedDungeonReturnToTown reconstructs the selected town actor
// before the typed op24 transition. Live current-EXE evidence shows that op24
// alone is parsed but does not leave the settlement page; the accepted town
// route is action-table -> mode0 object -> equipment-bearing mode1 actor
// state -> typed op24.
// The packet bodies come from the same current character/PVF builders used by
// completed character login. A later real client callback owns the deferred
// full player-state tail.
func (s *Service) sendCurrentCompletedDungeonReturnToTown(
	session *gameSession,
	runtime *runtimeDungeonState,
	transition currentDungeonTownTransition,
	requestMsgID uint16,
	source string,
) error {
	if session == nil || runtime == nil || runtime.Session == nil {
		return nil
	}

	session.dungeon.mu.Lock()
	if session.dungeon.runtime != runtime ||
		runtime.Session.Snapshot().Run.Status != worldmap.DungeonRunCompleted {
		session.dungeon.mu.Unlock()
		return nil
	}
	firstAttempt := !runtime.townReturnPending
	if firstAttempt {
		// A deferred ordinary-card request already owns the return intent.
		// Keep that owner even if a later op72 town click finishes a failed
		// free-reward transaction; otherwise the original op42 loses its ACK.
		if currentOrdinaryCompletedTownExitOwner(session, runtime) &&
			(runtime.settlementTownReturnRequestMsgID == uint16(dnfenum.CmdPacketGiveupGame) ||
				runtime.settlementTownReturnRequestMsgID == uint16(dnfenum.CmdPacketLeaveParty) ||
				runtime.settlementTownReturnRequestMsgID == uint16(dnfenum.CmdPacketBack2Village)) {
			requestMsgID = runtime.settlementTownReturnRequestMsgID
		}
		s.cancelCurrentDungeonDeathReturnLocked(session, runtime, "completed_town_actor_route_started")
		runtime.townReturnPending = true
		setCurrentAikenSupportTitleProjection(session, nil)
		runtime.townReturnRequestMsgID = requestMsgID
		runtime.townReturnSource = source
		runtime.townReturnTransition = cloneCurrentDungeonTownTransition(transition)
	}
	routeOutputCommitted := runtime.townReturnOp24Sent
	transition = cloneCurrentDungeonTownTransition(runtime.townReturnTransition)
	session.dungeon.mu.Unlock()

	if firstAttempt {
		resetDungeonEntrySceneGates(session)
		session.townMu.Lock()
		session.townActorOwnerChannel = currentConnectionTownActorOwnerContext(session)
		session.townMu.Unlock()
		clearCurrentDungeonSelectContext(session)
		clearCurrentTownSelectorOrigin(session)
		s.armCurrentTownActorRoute(session, session.selectedCharacterID, true)
		session.sceneBootstrapTailDeferred = true
	}

	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	characterID, characterName, character, hasCharacter := s.selectedCharacterForEnter(ctx, session)
	if characterID == 0 || characterID != session.selectedCharacterID || !hasCharacter {
		return fmt.Errorf(
			"completed dungeon town route character mismatch: selected=%d loaded=%d found=%t",
			session.selectedCharacterID,
			characterID,
			hasCharacter,
		)
	}
	ownerChannel := currentTownActorOwnerContext(session)
	objectBody := s.buildCurrentSceneObjectListBodyForSessionInContext(
		ctx,
		session,
		characterID,
		characterName,
		character,
		hasCharacter,
		ownerChannel,
	)
	adventureSummary := s.currentAccountAdventureGroupSummaryForPacket(ctx, session, character, hasCharacter)
	mode1Body := s.buildCurrentActorBindingMode1BodyForSelectedWithEquipmentInContext(
		ctx,
		session,
		character,
		hasCharacter,
		characterID,
		uint32(adventureSummary.ManageLevel),
		ownerChannel,
		true,
	)

	s.logGameEvent(session, "game-dungeon-completed-town-route-send",
		"char_id", characterID,
		"request_msg_id", requestMsgID,
		"dungeon_id", runtime.Dungeon.ID,
		"town_id", transition.TownID,
		"area_id", transition.AreaID,
		"position_x", transition.PositionX,
		"position_y", transition.PositionY,
		"position_source", transition.PositionSource,
		"source", source,
		"sequence", "op376_then_msg2_mode0_then_equipment_bearing_mode1_then_op21_op574_then_typed_op24_then_op21_op574_actor_ready_refresh",
		"body_source", "current_exe_completed_login_builders_and_persisted_town_transition")

	session.townMu.Lock()
	err := s.sendCurrentTownActorRoutePacketsLocked(
		session,
		characterID,
		transition.TownID,
		transition.AreaID,
		currentSceneTransitionRow{
			ObjectOrResourceKey: transition.ActorObjectKey,
			Value1:              uint16(transition.PositionX),
			Value2:              uint16(transition.PositionY),
			Value3:              transition.Direction,
			Value4:              transition.AreaState,
		},
		objectBody,
		mode1Body,
		transition.Body,
	)
	routeStage := session.initialTownRouteStage
	questSnapshotsSeeded := session.initialTownQuestSnapshotsSent
	session.townMu.Unlock()
	if err != nil {
		return err
	}
	if routeStage < currentInitialTownRouteTransitionSent {
		return nil
	}
	if err := s.sendSelectedActorGuardianGemRowRefresh(session, source+"_after_completed_town_mode1"); err != nil {
		return err
	}
	// Match the current 90CN actor-ready boundary: the pre-op24 pair seeds the
	// task manual, and this second repository/PVF pair refreshes visible NPC
	// task markers after the town transition has been committed by the route.
	// This is a state snapshot only; it never accepts or completes a quest.
	if questSnapshotsSeeded && !routeOutputCommitted {
		if err := s.sendCurrentAcceptableQuestListForSession(
			session,
			source+"_post_op24_actor_ready_refresh",
		); err != nil {
			return err
		}
	}

	session.dungeon.mu.Lock()
	leaderExitInstance := (*dungeonPartyInstance)(nil)
	var solo *dungeonSoloAfterExit
	petClockRetired := false
	if session.dungeon.runtime == runtime {
		runtime.townReturnOp24Sent = true
		if err := s.queueCurrentTagTournamentReturnRoster(session, runtime); err != nil {
			session.dungeon.mu.Unlock()
			return err
		}
		if err := s.acknowledgeCurrentDungeonGiveupReturnLocked(session, runtime); err != nil {
			session.dungeon.mu.Unlock()
			return err
		}
		s.cancelCurrentDungeonDeathReturnLocked(session, runtime, "completed_town_actor_route_committed")
		s.cancelCurrentCrystalContractTimerLocked(session, runtime, "completed_town_actor_route_committed")
		s.cancelCurrentDungeonCardAutoFlipLocked(session, runtime, "completed_town_actor_route_committed")
		// 通关回城：先留下共享实例指针，release 会把它置空；队伍处置见
		// dungeon_party_completion_return.go（默认档：**保留队伍**，队员由自己的
		// completed_town_route 回城，最后一个成员到位后重建城镇同屏）。
		leaderExitInstance = runtime.partyInstance
		solo = s.completedSoloReturnLocked(session, runtime)
		captureCurrentDungeonPartyRetirementLocked(session, runtime)
		setSessionDungeonRuntimeLocked(session, nil)
		setCurrentAikenSupportTitleProjection(session, nil)
		s.releaseCurrentTagTournamentAfterTownCommit(session, runtime)
		if runtime.guildPractice != nil {
			releaseCurrentGuildPracticeProjection(session)
		}
		s.releasePartyDungeonInstance(runtime, characterID, "completed_town_route")
		if err := queueCurrentPetGrowthClockTransition(session, currentPetGrowthClockTown, s.gameplayNow(), source+"_after_completed_town_route"); err != nil {
			s.logGameEvent(session, "game-pet-growth-clock-transition-rejected", "source", source+"_after_completed_town_route", "error", err)
		}
		petClockRetired = true
	}
	detached := session.dungeon.runtime != runtime
	session.dungeon.mu.Unlock()
	if petClockRetired {
		s.flushCurrentPetGrowthClockTransitions(session, source+"_after_completed_town_route")
	}
	if detached {
		if runtime.guildPractice != nil {
			s.projectOptionalGuildEssenceSnapshot(session)
		}
		session.townMu.Lock()
		armCurrentCompletedTownSceneTailOwnerLocked(session, characterID)
		session.townMu.Unlock()
		// 锁外执行（要读实例注册表 / 可能要发帧，不能持有 session.dungeon.mu）。
		// 本函数（`:493` 的闸门）只在 run_status=completed 时才会走到 ⇒ 这里就是
		// **通关回城**这条路径，不走 dungeon_party_leader_exit.go 的解散。
		if !s.retireCurrentFiendWarEncounterParty(session, runtime) {
			// Completion does not turn ESC give-up (42) into the result-page
			// team return (72). Both explicit personal exits retain survivors.
			if s.options.currentClientVersion == "official-24.9" &&
				(runtime.townReturnRequestMsgID == uint16(dnfenum.CmdPacketLeaveParty) ||
					runtime.townReturnRequestMsgID == uint16(dnfenum.CmdPacketGiveupGame)) {
				if err := s.leaveRuntimePartyOnMemberGiveup(session, leaderExitInstance); err != nil {
					return err
				}
			} else if !s.retireCompletedDungeonSolo(session, leaderExitInstance, solo) {
				s.settleRuntimePartyOnDungeonCompletionReturn(session, leaderExitInstance, characterID, "completed_town_route")
			}
		}
		// 通关回城**不走 SET_USER_AREA**，而待决回城那条提交点（:761-767）已经为这件事
		// 收过口：没有这一步，本会话永远不会满足 `currentPartyTownReturnSceneReady`
		// （party_town_return.go:92），"最后一个成员到位后重建同屏"永远是 no-op，
		// 两个人回城后互相看不见。默认档登记城镇同屏 + 作废本会话的副本运行键；
		// 回退档一个字段都不改。见 dungeon_party_completion_return_town_presence.go。
		// The presence rebind already sends op153 then op9, including retained
		// single-member parties. Rebuilding again would replace that fresh record.
		s.publishCompletedDungeonReturnTownPresence(session, transition, "completed_town_route")
	}

	s.logGameEvent(session, "game-dungeon-completed-town-route-committed",
		"char_id", characterID,
		"request_msg_id", requestMsgID,
		"dungeon_id", runtime.Dungeon.ID,
		"town_id", transition.TownID,
		"area_id", transition.AreaID,
		"route_stage", routeStage,
		"runtime_detached", detached,
		"scene_tail_deferred", session.sceneBootstrapTailDeferred,
		"next_owner", "real_client_scene_callback_then_deferred_town_player_state")
	// 通关回城后客户端会在 op24 之后重建城镇角色，op24 之前的配对 Buff 回放
	// 会被这次重建清空；路线提交后补发一次已登记的 Buff 投影，让原生 Buff
	// 窗口继续保持"已设置"（幂等，仅多一组 1367 帧）。
	if err := s.sendBuffSwapReapply(session, "completed_dungeon_return_town_route_committed"); err != nil {
		s.logGameEvent(session, "game-buff-swap-completed-return-reapply-failed",
			"source", "completed_dungeon_return_town_route_committed",
			"error", err)
	}
	return nil
}

func cloneCurrentDungeonTownTransition(transition currentDungeonTownTransition) currentDungeonTownTransition {
	transition.Body = append([]byte(nil), transition.Body...)
	return transition
}

// isPartyDungeonInitialEntryLoadingPendingLocked reports whether session is
// still behind the initial shared party loading barrier for a freshly committed
// active dungeon runtime (before any room transition or loading release).
// Caller holds session.dungeon.mu.
func isPartyDungeonInitialEntryLoadingPendingLocked(session *gameSession, runtime *runtimeDungeonState) bool {
	if session == nil || runtime == nil || runtime.Session == nil || runtime.partyInstance == nil {
		return false
	}
	if runtime.Session.Snapshot().Run.Status != worldmap.DungeonRunActive || runtime.loadingRoomVisit != 0 {
		return false
	}
	gates := session.finishLoadingGateSnapshot()
	if gates.State || gates.PostFinish {
		return false
	}
	session.pendingPostStartMapMu.Lock()
	pending := session.pendingPostStartMapPlacement
	session.pendingPostStartMapMu.Unlock()
	return pending != nil && pending.Runtime == runtime
}

func resetCurrentDungeonReturnAttempt(runtime *runtimeDungeonState) {
	if runtime == nil {
		return
	}
	runtime.townReturnPending = false
	runtime.townReturnOp24Sent = false
	runtime.townReturnRequestMsgID = 0
	runtime.townReturnAckSent = false
	runtime.townReturnSource = ""
	runtime.townReturnTransition = currentDungeonTownTransition{}
	runtime.raidTablePartyReturn = nil
}

// acknowledgeCurrentDungeonGiveupReturnLocked holds dungeon.mu. The saved
// request owns this ACK: completed routes call after all actor/op24 output;
// active routes call after positive town evidence. A failed write retains the
// owner and a retry sends only the unfinished acknowledgement.
func (s *Service) acknowledgeCurrentDungeonGiveupReturnLocked(session *gameSession, runtime *runtimeDungeonState) error {
	if session == nil || runtime == nil || session.dungeon.runtime != runtime ||
		!runtime.townReturnPending || !runtime.townReturnOp24Sent ||
		(runtime.townReturnRequestMsgID != uint16(dnfenum.CmdPacketGiveupGame) && runtime.townReturnRequestMsgID != uint16(dnfenum.CmdPacketLeaveParty)) || runtime.townReturnAckSent {
		return nil
	}
	if err := s.sendGameUpperSuccess(session, runtime.townReturnRequestMsgID, nil); err != nil {
		return err
	}
	runtime.townReturnAckSent = true
	return nil
}

// cancelCurrentDungeonReturnAfterDungeonEvidenceLocked cancels an unconfirmed
// return when a valid dungeon-only request proves that the client never left
// the dungeon. An unrelated death or move request must not trigger another
// unsolicited op24. The caller must hold session.dungeon.mu.
func (s *Service) cancelCurrentDungeonReturnAfterDungeonEvidenceLocked(
	session *gameSession,
	runtime *runtimeDungeonState,
	evidence string,
) {
	if session == nil || runtime == nil || session.dungeon.runtime != runtime || !runtime.townReturnPending {
		return
	}
	requestMsgID := runtime.townReturnRequestMsgID
	source := runtime.townReturnSource
	transition := runtime.townReturnTransition
	resetCurrentDungeonReturnAttempt(runtime)
	s.requestCurrentCrystalContractTimerRefresh(session)
	session.confirmedDungeonReturnStatePending = false
	s.logGameEvent(session, "game-dungeon-back-to-village-cancelled",
		"char_id", session.selectedCharacterID,
		"request_msg_id", requestMsgID,
		"town_id", transition.TownID,
		"area_id", transition.AreaID,
		"source", source,
		"evidence", evidence,
		"runtime_retained", session.dungeon.runtime == runtime,
		"reason", "accepted_dungeon_request_proves_transition_uncommitted_no_unsolicited_retry")
}

// commitPendingDungeonReturnForSceneRequest clears the old dungeon owner only
// after the client sends a town-side dungeon-selection request. Until that
// positive scene evidence exists, op39/op45 must continue to use the retained
// runtime so real deaths and room state are not lost.
func (s *Service) commitPendingDungeonReturnForSceneRequest(session *gameSession, source string) error {
	return s.commitPendingDungeonReturnForExpectedSceneRequest(session, source, nil)
}

func (s *Service) commitPendingDungeonReturnForExpectedSceneRequest(session *gameSession, source string, expectedRuntime *runtimeDungeonState) error {
	if session == nil {
		return nil
	}
	session.dungeon.mu.Lock()
	runtime := session.dungeon.runtime
	if expectedRuntime != nil && runtime != expectedRuntime {
		session.dungeon.mu.Unlock()
		return fmt.Errorf("回城确认所属副本已改变")
	}
	if runtime == nil || runtime.Session == nil || !runtime.townReturnPending {
		session.dungeon.mu.Unlock()
		return s.ensureCurrentConfirmedDungeonReturnPlayerState(
			session,
			source+"_resume_confirmed_return",
		)
	}
	if (runtime.townReturnSource == currentRaidTableReturnSource || runtime.townReturnSource == currentRaidTablePartyReturnSource) && !s.currentRaidTableActiveReturnReady(session, runtime) {
		session.dungeon.mu.Unlock()
		return fmt.Errorf("raid table return owner changed before town confirmation")
	}
	if runtime.raidTablePartyReturn != nil && !s.currentRaidTablePartyReturnMatches(session, runtime, runtime.raidTablePartyReturn) {
		session.dungeon.mu.Unlock()
		return fmt.Errorf("raid table party changed before town confirmation")
	}
	snapshot := runtime.Session.Snapshot()
	deadlineOwner := runtime.raidDeadlineReturn
	closedMapOwner := runtime.raidClosedMapReturn
	wasDeadline := deadlineOwner != nil
	if deadlineOwner == nil && closedMapOwner == nil && runtime.townReturnRequestMsgID != uint16(dnfenum.CmdPacketLeaveParty) &&
		isPartyDungeonInitialEntryLoadingPendingLocked(session, runtime) {
		partyID := runtime.partyInstance.key.PartyID
		instanceID := runtime.partyInstance.id
		dungeonID := runtime.Dungeon.ID
		reqMsgID := runtime.townReturnRequestMsgID
		resetCurrentDungeonReturnAttempt(runtime)
		session.dungeon.mu.Unlock()
		setLauncherDiagnosticReasonCode(session, "stale_town_confirmation_during_initial_party_loading")
		s.logGameEvent(session, "game-dungeon-back-to-village-blocked",
			"char_id", session.selectedCharacterID,
			"dungeon_id", dungeonID,
			"party_id", partyID,
			"instance_id", instanceID,
			"request_msg_id", reqMsgID,
			"source", source,
			"reason", "stale_town_confirmation_during_initial_party_loading")
		return nil
	}
	if deadlineOwner != nil {
		if snapshot.Run.Status == worldmap.DungeonRunCompleted {
			if !s.currentRaidCompletedMapTownReturnReady(session, runtime) {
				session.dungeon.mu.Unlock()
				return fmt.Errorf("raid deadline completed return awaits normal accepted result barriers")
			}
			// Preserve pending/sent op24. Normal accepted-completed authority,
			// rather than the active timeout token, now owns scene confirmation.
			runtime.raidDeadlineReturn = nil
			deadlineOwner = nil
		} else if err := s.validateCurrentRaidDeadlineSceneCommit(session, runtime); err != nil {
			session.dungeon.mu.Unlock()
			return err
		}
	}
	if closedMapOwner != nil {
		if snapshot.Run.Status == worldmap.DungeonRunCompleted {
			if !s.currentRaidCompletedMapTownReturnReady(session, runtime) {
				session.dungeon.mu.Unlock()
				return fmt.Errorf("raid closed-map completed return awaits normal accepted result barriers")
			}
			runtime.raidClosedMapReturn = nil
			closedMapOwner = nil
		} else if err := s.validateCurrentRaidClosedMapSceneCommit(session, runtime); err != nil {
			session.dungeon.mu.Unlock()
			return err
		}
	}
	if err := s.commitCurrentFiendWarReturnLocked(session, runtime); err != nil {
		session.dungeon.mu.Unlock()
		return err
	}
	// 完成回城可能在op24写出后才查询/构造1388恢复资料。op35/op15是该回合
	// 唯一共同的城镇确认入口：登记失败时保留原runtime、挑战和未ACK状态，
	// 让下一条确认重试；登记成功后才允许ACK、Abandon并释放运行态。
	if err := s.queueCurrentTagTournamentReturnRoster(session, runtime); err != nil {
		session.dungeon.mu.Unlock()
		return err
	}
	if err := s.acknowledgeCurrentDungeonGiveupReturnLocked(session, runtime); err != nil {
		session.dungeon.mu.Unlock()
		return err
	}
	committedStatus := snapshot.Run.Status
	returnCharacterID := session.selectedCharacterID
	returnOwnerChannel := currentConnectionTownActorOwnerContext(session)
	// 仅规范单人体验的已确认42/op24返回省略op30；请求形状、账号、角色及
	// 原实例在同一副本锁内冻结，普通副本、完成回城和其它体验形状保持原链。
	omitSceneActivation := snapshot.Run.Status == worldmap.DungeonRunActive &&
		snapshot.Run.DungeonID == 7142 && runtime.Dungeon.ID == 7142 &&
		runtime.Request.DungeonID == 7142 && runtime.Request.Difficulty == 0 &&
		runtime.Request.EntryOption == 0 && runtime.Request.SelectionMode == 0 &&
		runtime.Request.RuntimeState == 1 && runtime.Request.RuntimeToken == 0xffff &&
		runtime.Request.Reserved == 0 && runtime.Request.PartyState == 0 && runtime.Request.LeaderObjectKey == 0 &&
		runtime.Request.SpecialMode == 0 && len(runtime.Request.OpaqueTail) == 0 && runtime.partyInstance == nil &&
		runtime.Character.CharacterID == strconv.Itoa(int(returnCharacterID)) && runtime.AccountID == s.accountIDForSession(session) &&
		runtime.townReturnOp24Sent && runtime.townReturnRequestMsgID == uint16(dnfenum.CmdPacketGiveupGame) &&
		runtime.townReturnTransition.ActorObjectKey == returnCharacterID
	if snapshot.Run.Status == worldmap.DungeonRunActive {
		// The matched v141 sender arms actor+0x8EE; the item-use gate reads
		// it and command42 callback VA 0x1FA5400 clears it through 0x2961A90.
		// Active give-up still waits for positive town evidence before ACK.
		if err := runtime.Session.Abandon(); err != nil {
			session.dungeon.mu.Unlock()
			return err
		}
		committedStatus = worldmap.DungeonRunAbandoned
		if state, changed, err := s.reduceCurrentLukeSceneLocked(session, runtime, "giveup", time.Now()); err != nil {
			s.logGameEvent(session, "game-luke-giveup-event-rejected", "error", err)
		} else if changed {
			s.queueCurrentRaidDungeonProgress(state)
		}
	}
	s.cancelCurrentDungeonDeathReturnLocked(session, runtime, "town_scene_transition_committed")
	s.cancelCurrentCrystalContractTimerLocked(session, runtime, "town_scene_transition_committed")
	s.cancelCurrentDungeonCardAutoFlipLocked(session, runtime, "town_scene_transition_committed")
	// 队长退出副本（回城）提交：先留下共享实例指针，release 会把它置空。
	leaderExitInstance := runtime.partyInstance
	leaderExitCharacterID := session.selectedCharacterID
	var solo *dungeonSoloAfterExit
	if !wasDeadline && committedStatus == worldmap.DungeonRunCompleted {
		solo = s.completedSoloReturnLocked(session, runtime)
	}
	captureCurrentDungeonPartyRetirementLocked(session, runtime)
	if leaderExitInstance != nil {
		session.dungeon.partyRetirement.abandoned = !wasDeadline && committedStatus == worldmap.DungeonRunAbandoned
	}
	setSessionDungeonRuntimeLocked(session, nil)
	setCurrentAikenSupportTitleProjection(session, nil)
	s.releaseCurrentTagTournamentAfterTownCommit(session, runtime)
	if runtime.guildPractice != nil {
		releaseCurrentGuildPracticeProjection(session)
	}
	if err := queueCurrentPetGrowthClockTransition(session, currentPetGrowthClockTown, s.gameplayNow(), source+"_confirmed_town_scene"); err != nil {
		s.logGameEvent(session, "game-pet-growth-clock-transition-rejected", "source", source+"_confirmed_town_scene", "error", err)
	}
	s.releasePartyDungeonInstance(runtime, session.selectedCharacterID, "back_to_village_committed")
	resetDungeonReturnSceneGates(session)
	session.returnTownFinishLoadingAckOnly = true
	session.confirmedDungeonReturnStatePending = true
	session.selectorReturnPresence = nil
	townID := runtime.townReturnTransition.TownID
	areaID := runtime.townReturnTransition.AreaID
	session.dungeon.mu.Unlock()
	if runtime.guildPractice != nil {
		s.projectOptionalGuildEssenceSnapshot(session)
	}
	if omitSceneActivation {
		// 无可失败步骤地先保存本代策略，之后任何核对或写入失败都可沿游标重试。
		// 显式使用连接频道；此刻townActorOwnerChannel可能仍属于副本owner0。
		s.armCurrentTownPostTransitionPlayerStateWithProfile(
			session, source+"_arm_profession_trial_return_generation", returnCharacterID, returnOwnerChannel, true,
		)
	}
	s.flushCurrentPetGrowthClockTransitions(session, source+"_confirmed_town_scene")
	// 锁外执行（要读实例注册表 / 可能要发帧，不能持有 session.dungeon.mu）。
	// 现场这一条 source 就是操作者报障的那次中途放弃（packet_log.txt:96604，
	// `run_status=abandoned`）。
	//
	// 这里是**唯一一个两种回城都会经过的提交点**，所以按提交时的运行态分流
	// （`committedStatus` 就是上面 Abandon 之后的那份快照，不另外猜）：
	//   - `completed`：客户端从**结算页**点返回城镇/放弃，走的是"待决回城"而不是
	//     completed_town_route ⇒ 这是**通关回城**，保留队伍
	//     （dungeon_party_completion_return.go）；
	//   - deadline owner：自动阶段超时，保留普通队伍，只退自己的 run；
	//   - 其余中途放弃：当前客户端仅退出本人，保留留图队伍并移交队长。
	if s.retireCurrentFiendWarEncounterParty(session, runtime) {
		// Every combat party is temporary; the attack-raid's numbered seats stay.
	} else if s.options.currentClientVersion == "official-24.9" &&
		(runtime.townReturnRequestMsgID == uint16(dnfenum.CmdPacketLeaveParty) ||
			(committedStatus == worldmap.DungeonRunCompleted && runtime.townReturnRequestMsgID == uint16(dnfenum.CmdPacketGiveupGame))) {
		if err := s.leaveRuntimePartyOnMemberGiveup(session, leaderExitInstance); err != nil {
			s.logGameEvent(session, "game-party-member-giveup-projection-failed", "char_id", leaderExitCharacterID, "error", err)
		}
	} else if committedStatus == worldmap.DungeonRunCompleted {
		if !s.retireCompletedDungeonSolo(session, leaderExitInstance, solo) {
			s.settleRuntimePartyOnDungeonCompletionReturn(session, leaderExitInstance, leaderExitCharacterID, "back_to_village_committed")
		}
	} else if runtime.fiendWarRetreatKeepsParty {
		s.logGameEvent(session, "超时空整队撤退已保留临时队伍", "source", source)
	} else if runtime.raidTablePartyReturn != nil {
		s.logGameEvent(session, "game-raid-table-return-party-retained", "source", source,
			"leader_char_id", runtime.raidTablePartyReturn.leader.character)
	} else if closedMapOwner != nil {
		// Another party cleared and closed the dungeon (or completed the phase);
		// keep the still-authoritative ordinary party intact when withdrawing.
		s.logGameEvent(session, "game-raid-closed-map-town-party-retained",
			"instance_id", closedMapOwner.InstanceID,
			"run_id", closedMapOwner.RunID,
			"dungeon_id", closedMapOwner.DungeonID,
			"reason", "automatic_closed_map_return_keeps_party")
	} else if deadlineOwner != nil {
		// An automatic phase deadline is not a player-requested leader leave.
		// Keep the still-authoritative party/relay; every admitted occupant
		// confirms and retires only its own run through this scene callback.
		s.logGameEvent(session, "game-raid-deadline-town-party-retained",
			"instance_id", deadlineOwner.InstanceID,
			"run_id", deadlineOwner.RunID,
			"reason", "automatic_deadline_not_explicit_leader_leave")
	} else {
		if s.options.currentClientVersion != "official-24.9" {
			s.disbandRuntimePartyOnDungeonLeaderExit(session, leaderExitInstance, leaderExitCharacterID, "back_to_village_committed")
		}
		if committedStatus == worldmap.DungeonRunAbandoned {
			setLauncherDiagnosticReasonCode(session, "dungeon_giveup_party_left")
			if err := s.leaveRuntimePartyOnMemberGiveup(session, leaderExitInstance); err != nil {
				s.logGameEvent(session, "game-party-member-giveup-projection-failed", "char_id", leaderExitCharacterID, "error", err)
			}
		}
	}
	// 离开副本世界就把本会话的"选图页上下文"作废。通关回城那条路早在 `:513` 就
	// 调过 `clearCurrentDungeonSelectContext`，**只有这条中途放弃的提交点漏了**：
	// 旗子留着 ⇒ 下一次（重新组队后）队长进图时 `prepareRuntimePartyFollowerEnterSelect`
	// 命中 `game_enter_select_dungeon.go:378` 的短路，队员侧选择页投影整批不发 ⇒
	// 队员客户端不读条、留在城镇。取证与开关见 dungeon_party_regroup_entry.go。
	s.resetStaleDungeonSelectorContextAfterReturn(session, source+"_selector_context_reset")
	s.logGameEvent(session, "game-dungeon-back-to-village-committed",
		"char_id", session.selectedCharacterID,
		"dungeon_id", snapshot.Run.DungeonID,
		"maze_index", snapshot.Run.MazeIndex,
		"room", snapshot.Run.Current.String(),
		"run_status", committedStatus,
		"town_id", townID,
		"area_id", areaID,
		"source", source,
		"reason", "client_town_side_scene_request_confirmed_transition")
	// 副本返回城镇不会走 SET_USER_AREA，因此必须在这里重新登记城镇同屏，
	// 否则服务端仍以为玩家在副本区域，同屏广播不会发生（出图后互相看不见）。
	s.rebindTownCopresenceAfterDungeonReturn(session, townID, areaID, source+"_copresence_rebind")
	return s.ensureCurrentConfirmedDungeonReturnPlayerState(
		session,
		source+"_after_confirmed_typed_op24",
	)
}

// ensureCurrentConfirmedDungeonReturnPlayerState consumes the direct
// dungeon-return op24 generation only after a real town-side request confirms
// that the client accepted it. The dungeon owner is detached before this
// function runs: op105 can consult dungeon/session state, so no dungeon lock
// may be held while the actor/HUD chain is written.
func (s *Service) ensureCurrentConfirmedDungeonReturnPlayerState(
	session *gameSession,
	source string,
) error {
	if session == nil || session.selectedCharacterID == 0 {
		return nil
	}
	session.dungeon.mu.Lock()
	pending := session.confirmedDungeonReturnStatePending
	selectorReturn := session.selectorReturnPresence
	entryInstalled := session.dungeon.runtime != nil
	session.dungeon.mu.Unlock()
	if !pending && selectorReturn == nil {
		return nil
	}
	// A different member can provisionally install our new run before the
	// leader commits. Keep the old return retryable if that entry rolls back.
	if selectorReturn != nil && entryInstalled {
		return nil
	}
	if selectorReturn != nil && !s.currentSelectorReturnPresenceOwner(session, selectorReturn) {
		session.dungeon.mu.Lock()
		if session.selectorReturnPresence == selectorReturn {
			session.selectorReturnPresence = nil
			session.confirmedDungeonReturnStatePending = false
		}
		session.dungeon.mu.Unlock()
		return nil
	}
	if !pending {
		if !s.restoreCurrentSelectorReturnPresence(session, selectorReturn, source) {
			return nil
		}
		session.dungeon.mu.Lock()
		if session.selectorReturnPresence == selectorReturn {
			session.selectorReturnPresence = nil
		}
		session.dungeon.mu.Unlock()
		return s.rebuildRuntimePartyTownCoPresenceAfterReturn(session, source+"_selector_presence_retry")
	}

	characterID := session.selectedCharacterID
	ownerChannel := currentConnectionTownActorOwnerContext(session)
	session.townMu.Lock()
	if session.selectedCharacterID != characterID {
		session.townMu.Unlock()
		return fmt.Errorf(
			"confirmed dungeon return character changed before actor rebuild: armed=%d selected=%d",
			characterID,
			session.selectedCharacterID,
		)
	}
	session.townActorOwnerChannel = ownerChannel
	session.townMu.Unlock()

	session.townPostTransition.mu.Lock()
	stage := session.townPostTransition.stage
	armedCharacterID := session.townPostTransition.characterID
	session.townPostTransition.mu.Unlock()
	switch {
	case stage == currentTownPostTransitionIdle || stage == currentTownPostTransitionComplete:
		s.armCurrentTownPostTransitionPlayerState(
			session,
			source+"_arm_direct_return_generation",
		)
	case armedCharacterID != characterID:
		return fmt.Errorf(
			"confirmed dungeon return actor rebuild owner changed: armed=%d selected=%d stage=%d",
			armedCharacterID,
			characterID,
			stage,
		)
	}
	if err := s.sendCurrentTownPostTransitionPlayerState(
		session,
		source+"_consume_direct_return_generation",
	); err != nil {
		return err
	}

	session.townMu.Lock()
	if session.selectedCharacterID == characterID {
		session.townSceneReadyCharacterID = characterID
	}
	session.townMu.Unlock()
	session.dungeon.mu.Lock()
	if session.selectedCharacterID == characterID {
		session.confirmedDungeonReturnStatePending = false
	}
	session.dungeon.mu.Unlock()
	if selectorReturn != nil {
		if !s.restoreCurrentSelectorReturnPresence(session, selectorReturn, source) {
			return nil
		}
		session.dungeon.mu.Lock()
		if session.selectorReturnPresence == selectorReturn {
			session.selectorReturnPresence = nil
		}
		session.dungeon.mu.Unlock()
	}
	s.logGameEvent(session, "game-dungeon-back-to-village-player-state-rebuilt",
		"source", source,
		"char_id", characterID,
		"owner_context", ownerChannel,
		"sequence", currentTownPostTransitionPlayerStateSequence(currentTownReturnOmitsSceneActivation(session)))
	// op35 can consume the return without the later op15 scene finalizer.
	// Actor reconstruction replaces the native party/HUD owner, so restore
	// the roster after all members have completed their own return generation.
	return s.rebuildRuntimePartyTownCoPresenceAfterReturn(session, source+"_direct_return_party_restore")
}

func resetDungeonReturnSceneGates(session *gameSession) {
	if session == nil {
		return
	}
	session.dungeonPlacementEpoch.Add(1)
	session.runtimeAfterBlacklistSent = false
	session.runtimeFinishLoadingGateSent = false
	session.fpsFinishLoadingGateSent = false
	session.selectPreviewActorRemoved = false
	session.preDungeonContextPlayerStateSent = false
	session.deferredDungeonUserStateObjectKey = 0
	session.dungeonUserStateActive.Store(false)
	session.setFinishLoadingGates(finishLoadingGates{})
	session.returnTownFinishLoadingAckOnly = false
}

func resetDungeonEntrySceneGates(session *gameSession) {
	if session == nil {
		return
	}
	session.dungeonPlacementEpoch.Add(1)
	if session.selectedCharacterID == 0 {
		// 返回选角结束原角色的对象归属；不能凭旧角色的写出记录跳过新登录。
		session.selectedMainInventoryCharacterID = 0
	}
	session.dungeon.mu.Lock()
	session.confirmedDungeonReturnStatePending = false
	session.selectorReturnPresence = nil
	session.dungeon.mu.Unlock()
	session.townMu.Lock()
	resetCurrentTownPostTransitionPlayerState(session)
	session.initialTownRouteCharacterID = 0
	session.initialTownRouteCompletedReturn = false
	session.initialTownRouteStage = currentInitialTownRouteIdle
	session.initialTownLocationNotificationsSent = false
	session.initialTownQuestSnapshotsSent = false
	session.initialTownSkillInfoPrepared = false
	session.initialTownSkillInfoSent = false
	session.initialTownSkillInfo = currentSceneSkillInfoProjection{}
	session.initialTownLegacySceneReadyAccepted = false
	session.initialTownAdventureOverheadRefreshSent = false
	session.initialTownCombatPowerAffixesSent = false
	session.townSceneReadyCharacterID = 0
	resetCurrentTownEnterSelectSceneLocked(session)
	advanceImageCommunicationSceneLocked(session)
	session.townActorOwnerChannel = currentSceneObjectContext
	session.completedTownSceneTailOwner = nil
	session.townMu.Unlock()
	session.sceneBootstrapTailDeferred = false
	session.sceneBootstrapTailSent = false
	resetCurrentDeferredSelectSceneTailProgress(session)
	session.runtimeAfterBlacklistSent = false
	session.runtimeFinishLoadingGateSent = false
	session.fpsFinishLoadingGateSent = false
	session.selectedUserInfoRefreshSent = false
	session.selectedUserInfoMode3Sent = false
	session.currentSceneObjectListSent = false
	session.selectedItemListRefreshSent = false
	session.selectedItemListBootstrapCharacterID = 0
	session.selectedEquipmentUpdateSent = false
	session.selectedCreatureStateTableSent = false
	session.selectedRentalWalletStateSent = false
	session.expertJobInfoCharacterID = 0
	session.selectPreviewActorRemoved = false
	session.preDungeonContextPlayerStateSent = false
	session.postStartMapPlayerStateSent = false
	clearDeferredSelectedActorGuardianGemRowRefresh(session)
	session.deferredDungeonUserStateObjectKey = 0
	session.dungeonUserStateActive.Store(false)
	session.setFinishLoadingGates(finishLoadingGates{})
	session.returnTownFinishLoadingAckOnly = false
}
