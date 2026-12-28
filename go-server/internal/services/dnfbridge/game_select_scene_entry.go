package dnfbridge

import (
	"context"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfpvp "longheng.io/server/internal/modules/dnf/pvp"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"strconv"
	"time"
)

func (s *Service) sendUpperCSharpSelectInit(session *gameSession, request []byte) (routeErr error) {
	if session != nil && session.coldChannelLanding != nil && session.coldChannelLanding.waiting {
		return nil // 频道更正的LOGIN未完成，旧选角请求不能绑定角色或写入落点。
	}
	packets := expandedCSharpUpperSelectInitTemplate()
	timing := s.beginSelectTiming(session)
	defer func() { s.finishSelectTiming(session, timing, routeErr) }()
	var legacyRepo dnfrepo.LegacyUserInfoRepository
	var selectedQuests dnfrepo.QuestRecord
	hasSelectedQuests := false
	ctx, cancel := context.WithTimeout(context.Background(), currentRepositorySnapshotTimeout)
	defer cancel()

	charID, charName, selectedCharacter, hasSelectedCharacter, slot := s.resolveSelectedCharacter(ctx, session, request)
	timing.resolve = time.Since(timing.started)
	if !hasSelectedCharacter {
		if s.channelSelectRosterMissing(session, request) {
			return errChannelSelectRosterMissing
		}
		s.logPacketEvent("game-upper-select-character-init-blocked",
			"conn_id", session.connID,
			"channel_id", session.channel.ID,
			"slot", slot,
			"char_id", charID,
			"request_body_len", len(request),
			"reason", "select_request_not_decoded")
		return nil
	}
	if redirected, err := s.redirectCurrentColdSpecialChannel(session, charID); redirected || err != nil {
		return err
	}
	if s.options.currentClientVersion == "official-24.9" {
		if err := currentCharacterRenameSelectionAllowed(selectedCharacter); err != nil {
			s.logGameEvent(session, "game-character-select-pending-rename", "character_id", selectedCharacter.CharacterID)
			return s.sendCharacterBootstrap(session, "pending_rename_select_retry")
		}
	}
	if !s.currentLukeChannelSelectionAllowed(ctx, session, selectedCharacter) {
		return s.rejectCurrentLukeChannelSelection(session, selectedCharacter)
	}
	if dnfpvp.IsPrivateCharacter(selectedCharacter) && !isPVPChannel(session.channel) {
		// 原版 90CN 客户端（0x036D3935 -> 0x036D3C91）在普通频道选中决斗专属角色时，
		// 会先将切线自动进场状态机 [0x56A3080] 置为 3、向旧频道发 op4、再于下一帧发 op3 切向决斗频道。
		// 严禁此处回发 op7（0x01FB92A5 会调用 0x01FA27A0(0,-1) 清零 [0x56A3080]，打断自动进场）；
		// 改为记录待切线标记并返回 op4 静默失败 [0, 0]，让客户端顺利完成 op3 -> 决斗频道 op1 -> 自动 op4 进场。
		session.pendingPVPPrivateChannelSwitch = true
		s.logGameEvent(session, "game-pvp-private-select-non-pvp-channel-redirect", "character_id", selectedCharacter.CharacterID, "channel_id", session.channel.ID)
		return s.sendGameUpperFailure(session, uint16(dnfenum.UpperMsgSelectCharacter), 0)
	}
	s.bindGameSessionCharacter(session, charID)
	if !s.currentRenameSelectionStillCurrent(ctx, session, selectedCharacter) {
		return s.handleUpperReturnSelectCharacter(session, nil)
	}
	timing.admission = time.Since(timing.started) - timing.resolve
	if err := s.preSyncGuardianShieldMainProjection(ctx, session, selectedCharacter, hasSelectedCharacter); err != nil {
		s.logGameEvent(session, "game-guardian-shield-login-repair-deferred", "原因", err)
	}
	// 选角是本会话"确定要用哪个账号的角色池"的唯一时刻：先把账号级记录补齐，
	// 后面的账号级读取（账号金库 12 号容器、晶体契约 op898、冒险团、在线活动）
	// 才不会在进场景途中把会话打断。缺失时才写、失败只告警，见
	// account_record_bootstrap.go。
	s.ensureAccountRecordsForSelection(ctx, session, accountRecordBootstrapSelectSource)
	if isPVPChannel(session.channel) {
		if _, err := s.prepareCurrentPVPDaily(session); err != nil {
			return err
		}
	}
	// 成功选角后记录该账号最后选中的角色（account_last_online_character.go）：
	// 好友离线时用它恢复"上次在线角色"。只认真实在线 owner，失败不打断选角。
	s.rememberLastOnlineCharacter(ctx, session, charID)
	if activationErr := s.reconcileCurrentPremiumInventoryBeforeList(
		ctx,
		session,
		"select_character_before_premium_ack_and_inventory_bootstrap",
		false,
	); activationErr != nil {
		// Selection remains recoverable: the untouched item is projected and
		// can still be used manually, while the next list snapshot retries the
		// automatic conversion.
		s.logGameEvent(session, "game-upper-select-character-premium-inventory-auto-activation-deferred",
			"char_id", charID,
			"reason", activationErr,
			"fallback", "retain_contract_item_and_retry_before_list0")
	}
	s.persistCurrentSelectorAdventureInfoSlot(ctx, session, slot)
	// Synchronize the account choice before reloading the selected character.
	// Town, tutorial and reconnect can all construct mode0 from that snapshot.
	if _, err := s.syncCurrentAwakeningAvatarOption(session, charID); err != nil {
		s.logWarn("dnfbridge awakening avatar entry sync deferred",
			"conn_id", session.connID, "char_id", charID, "error", err)
	}
	if refreshed, err := s.resetCurrentLuckyFatigueOnSelect(ctx, session); err == nil {
		selectedCharacter = refreshed
	} else {
		s.logGameEvent(session, "选角疲劳燃烧重置失败", "角色编号", charID, "原因", err)
		return err // 未清除旧开关时不能继续进图并沿用燃烧扣费。
	}
	session.selectedCreatureStateTableSent = false
	s.armCurrentFatigueDailyRefresh(session)
	s.resetCurrentInitialTownRoute(session)
	if stats, ok := s.characterPVFStatsForUserInfo(ctx, session, selectedCharacter, hasSelectedCharacter); ok {
		applyCharacterPVFStats(&selectedCharacter, stats)
	}
	// 选角 ack 的 town:u8 是**初始城镇 ID**：当前 EXE 01D0224E 读它，sub_345A0B0 经
	// [051B26D8] 解析 town descriptor，解析不到就跳过初始场景构造，之后的 mode0 actor
	// 集合拿不到 owner（docs/evidence/cold-login-town-descriptor-20260914.md:32,36-46）。
	// 团本频道与随后落点共用真实团本房间；普通频道保留38及既有slot回滚开关。
	ackTownID, ackTownSource, ackTownErr := s.currentSessionSelectAckTownID(session, selectedCharacter, charID, slot)
	if ackTownErr != nil {
		s.logPacketEvent("game-upper-select-character-init-blocked",
			"conn_id", session.connID,
			"channel_id", session.channel.ID,
			"slot", slot,
			"char_id", charID,
			"request_body_len", len(request),
			"reason", "current_select_ack_town_unavailable",
			"error", ackTownErr)
		return nil
	}
	if repos, ok := s.repositoryGroup(); ok {
		legacyRepo = repos.LegacyUserInfo
		if repos.Quest != nil {
			characterID := selectedCharacter.CharacterID
			if characterID == "" {
				characterID = strconv.Itoa(int(charID))
			}
			var err error
			selectedQuests, hasSelectedQuests, err = dnfrepo.LoadQuestActivePlanning(ctx, repos.Quest, characterID)
			if err != nil {
				hasSelectedQuests = false
				s.logGameEvent(session, "game-upper-select-character-quest-load-failed",
					"char_id", charID,
					"error", err)
			} else if hasSelectedQuests {
				selectedQuests, _ = s.reconcileStaleSeekingActiveQuestTriggers(ctx, session, repos, selectedQuests, "select_character_ack")
			}
		}
	}
	questNotifyIDs, questNotifyErr := s.loadCurrentQuestNotifySelection(ctx, strconv.Itoa(int(charID)), selectedQuests, hasSelectedQuests)
	if questNotifyErr != nil {
		s.logGameEvent(session, "game-quest-notify-restore-failed", "char_id", charID, "原因", questNotifyErr)
		// Restore does not emit op506. A read failure only uses this login's
		// original zero slots and never writes back an empty preference.
		questNotifyIDs = nil
	}

	s.logPacketEvent("game-upper-select-character-csharp-init-send",
		"conn_id", session.connID,
		"channel_id", session.channel.ID,
		"slot", slot,
		"char_id", charID,
		"packet_count", len(packets))
	accountCera, premiumEntries := uint32(0), []byte{0}
	if repos, ok := s.repositoryGroup(); ok {
		accountCera, premiumEntries = loadCurrentSelectAccountProjection(ctx, repos.Account, s.accountIDForSession(session), time.Now().UTC())
	}
	batched, batchErr := s.beginCurrentOrdinaryChannelSceneBatch(session)
	timing.batched = batched
	timing.preparation = time.Since(timing.started) - timing.resolve - timing.admission
	if batchErr != nil {
		return batchErr
	}
	if batched {
		defer func() { routeErr = s.finishCurrentOrdinaryChannelSceneBatch(session, routeErr) }()
	}
	for _, packet := range packets {
		body := packet.body
		if packet.kind == "userinfo" {
			s.logGameEvent(session, "game-upper-select-character-userinfo-deferred",
				"char_id", charID,
				"occurrence", packet.occurrence,
				"reason", "selected_userinfo_refresh_waits_for_enter_scene_state")
			continue
		}
		if packet.kind == "select_deferred" {
			s.logGameEvent(session, "game-upper-select-character-packet-deferred",
				"char_id", charID,
				"msg_id", packet.msgID,
				"reason", "client_crashes_when_sent_before_enter_scene_state")
			continue
		}
		if !selectInitPacketAllowedBeforeScene(packet) {
			s.logGameEvent(session, "game-upper-select-character-packet-deferred",
				"char_id", charID,
				"msg_id", packet.msgID,
				"kind", packet.kind,
				"reason", "wait_for_client_request_or_scene_state")
			continue
		}
		switch packet.kind {
		case "select_ack":
			// Select ACK builds the selected channel's login scene. Its town must match
			// currentCharacterListLoginTransition, not this character's roster
			// slot or saved outdoor/previous-village town. Keep the later PVF
			// location transaction and tutorial/scene ordering unchanged.
			body = buildCurrentSelectCharacterAckBody(selectedCharacter, hasSelectedCharacter, selectedQuests, hasSelectedQuests, charID, ackTownID, accountCera, premiumEntries)
			var questNotifyProjectionErr error
			body, questNotifyProjectionErr = projectCurrentSelectAckQuestNotify(body, questNotifyIDs)
			if questNotifyProjectionErr != nil {
				return questNotifyProjectionErr
			}
			fixedQuestRows, overflowQuestRows, questRowsOK := currentSelectAckQuestRowCounts(body)
			ackCharacterID, ackCharacterIDOK := currentSelectAckCharacterID(body)
			ackInitialTownID, ackInitialTownIDOK := currentSelectAckInitialTownIDFromBody(body)
			ackIntermediateState, ackIntermediateOffset, ackIntermediateOK := currentSelectAckIntermediateState(body)
			tutorialFlag, tutorialCount, tutorialStateOK := currentSelectAckTutorialState(body)
			tutorialIndexes, tutorialIndexesOK := currentSelectAckTutorialIndexes(body)
			fatigue := currentCharacterFatigueState(selectedCharacter, hasSelectedCharacter)
			s.logPacketEvent("game-upper-select-character-ack-current-fields",
				"conn_id", session.connID,
				"channel_id", session.channel.ID,
				"char_id", charID,
				"slot", slot,
				"quest_record_found", hasSelectedQuests,
				"quest_state_count", len(selectedQuests.States),
				"fixed_quest_rows", fixedQuestRows,
				"overflow_quest_rows", overflowQuestRows,
				"quest_rows_ok", questRowsOK,
				"ack_character_id", ackCharacterID,
				"ack_character_id_ok", ackCharacterIDOK,
				"initial_town_id", ackInitialTownID,
				"initial_town_id_ok", ackInitialTownIDOK,
				"initial_town_source", ackTownSource,
				"intermediate_state_offset", ackIntermediateOffset,
				"intermediate_state_ok", ackIntermediateOK,
				"intermediate_state0", ackIntermediateState[0],
				"intermediate_state1", ackIntermediateState[1],
				"intermediate_state2", ackIntermediateState[2],
				"intermediate_state3", ackIntermediateState[3],
				"quest_notify_ids", questNotifyIDs,
				"tutorial_ignored_flag", tutorialFlag,
				"tutorial_count", tutorialCount,
				"tutorial_state_ok", tutorialStateOK,
				"tutorial_indexes", tutorialIndexes,
				"tutorial_indexes_ok", tutorialIndexesOK,
				"tutorial_indexes_mode", currentSelectAckTutorialIndexesMode(),
				"server_tutorial_completed", hasPersistedDungeonTutorialCompletion(selectedCharacter),
				"fatigue_used", fatigue.used,
				"fatigue_limit", fatigue.limit,
				"body_len", len(body),
				"body_source", "current_exe_cd3_select_ack_4u32_quest_notify_typed")
		case "select_scene_userinfo":
			body = s.buildCSharpSelectedUserInfoBody(ctx, session, legacyRepo, packet.occurrence, selectedCharacter, hasSelectedCharacter, charID, charName)
			s.logPacketEvent("game-upper-select-character-scene-userinfo-send",
				"conn_id", session.connID,
				"channel_id", session.channel.ID,
				"char_id", charID,
				"occurrence", packet.occurrence,
				"msg_id", packet.msgID,
				"body_len", len(body),
				"source", "csharp_select_init_before_scene_object_chain")
		case "userinfo":
			body = s.buildCSharpSelectedUserInfoBody(ctx, session, legacyRepo, packet.occurrence, selectedCharacter, hasSelectedCharacter, charID, charName)
		case csharpLegacyUserInfoKind:
			var ok bool
			body, ok = s.buildCSharpLegacyUserInfoBody(ctx, session, legacyRepo, charID, packet.msgID)
			if !ok {
				continue
			}
		case csharpCurrentActionTableStateKind:
			s.logPacketEvent("game-upper-current-action-table-state-send",
				"conn_id", session.connID,
				"channel_id", session.channel.ID,
				"char_id", charID,
				"msg_id", packet.msgID,
				"body_len", len(body),
				"body_source", "current_exe_sub_217D850_u8_u8_u8",
				"selector_source", "decoded_dword_51B0F14_F18",
				"reason", "initialize_sub_3851100_active_table_before_mode0_object")
		case csharpCurrentSceneObjectListKind:
			body = s.buildCurrentSceneObjectListBodyForSession(ctx, session, charID, charName, selectedCharacter, hasSelectedCharacter)
		case csharpCurrentSceneOp9ActorDisplayKind:
			objectKey := currentSceneActorObjectKey(charID)
			body = s.buildCurrentSceneOp9ActorDisplayBodyInContext(
				objectKey,
				selectedCharacter,
				hasSelectedCharacter,
				charName,
				currentSceneObjectContext,
			)
			op9Name := charName
			if op9Name == "" && hasSelectedCharacter {
				op9Name = selectedCharacter.Name
			}
			s.logGameEvent(session, "game-upper-scene-op9-current-actor-display-send",
				"char_id", charID,
				"msg_id", packet.msgID,
				"scene_object_key", objectKey,
				"scene_value", currentSceneOp9StableSceneValue,
				"body_len", len(body),
				"record_kind", currentSceneOp9ActorDisplayKind,
				"name_len", len(rosterNameBytes(op9Name)),
				"slot_count", 0,
				"follow_mode", 0)
		case "title_book":
			// Send real title book lists from inventory (list 100) instead of empty fixture.
			characterID := strconv.FormatUint(uint64(session.selectedCharacterID), 10)
			tbCtx, tbCancel := context.WithTimeout(context.Background(), createWriteTimeout)
			repos, _ := s.repositoryGroup()
			if repos.Inventory != nil {
				_ = s.sendAllCurrentTitleBookLists(session, tbCtx, repos, characterID)
			}
			tbCancel()
			// Still send the empty fixture for categories the client expects at init.
			body = buildCSharpTitleBookBody(packet.occurrence)
		case "daily_schedule":
			body = buildCSharpDailyScheduleBody(packet.occurrence)
		}
		if err := s.sendCSharpSelectInitPacket(session, packet, body); err != nil {
			return err
		}
		if packet.kind == csharpCurrentSceneObjectListKind {
			if err := s.sendSelectedSceneUserInfo23Mode1Only(session, "select_character_after_current_object_list"); err != nil {
				return err
			}
		}
		if packet.kind == "select_ack" {
			// Clear an old/full-level role before constructing its scene; do not
			// wait for the one-minute activity clock or reuse the previous role.
			if err := timing.measureProjection(selectProjectionLucky, func() error { return s.sendCurrentLuckyCharacterStateForSelect(session) }); err != nil {
				return err
			}
			if err := timing.measureProjection(selectProjectionFatiguePotion, func() error {
				return s.sendCurrentFatiguePotionUsageForCharacter(ctx, session, selectedCharacter, "select_character_after_ack")
			}); err != nil {
				return err
			}
			if err := timing.measureProjection(selectProjectionEpicWish, func() error { return s.sendCurrentEpicWishSnapshot(session, "select_character_after_ack") }); err != nil {
				return err
			}
			// 收集箱整组状态必须紧跟选角 ack：厂商 9.16 参考环境实测顺序是
			// op4(select ack) → class0/op1027 箱1..箱5 → class1/op1021 `0105`
			// → class0/op1027 选中箱 → op5 权限快照。这里刻意排在 op5 之前，
			// 与厂商逐字节同序（见 collectbox_state.go）。开关关闭时本调用是
			// 纯 no-op：不读 PVF、不写任何字节。
			if collectboxInitValue(s.options.collectboxInit) == collectboxInitSelectAck {
				if err := timing.measureProjection(selectProjectionCollectbox, func() error {
					return s.sendCurrentCollectboxInitialization(session, "select_character_after_ack", false)
				}); err != nil {
					return err
				}
			}
			// The current client materializes the world-map dungeon nodes as soon
			// as it consumes the select ACK. Restore the durable permission snapshot
			// before the later story/scene packets so an already-unlocked character
			// does not need to re-enter the dungeon selector to see its maps.
			if err := timing.measureProjection(selectProjectionPermission, func() error {
				return s.sendCurrentDungeonPermissionSnapshot(ctx, session, "select_character_after_ack_before_worldmap_scene")
			}); err != nil {
				return err
			}
			// 先同步参与状态，再进入新手副本或城镇；不依赖在线时钟，也不在此发奖。
			if err := timing.measureProjection(selectProjectionLevelChallenge, func() error { return s.sendCurrentLevelChallengeSelectedState(session) }); err != nil {
				s.logGameEvent(session, "升级大挑战参与状态暂缓", "source", "select_character_after_ack", "error", err)
			}
			// Current EXE sub_11DBE40 consumes class0/op1378 raw u32 before
			// the selected scene is finalized. Send the durable per-character
			// story-summary level immediately after the select ACK, before the
			// tutorial/town route can emit any scene packet.
			if err := timing.measureProjection(selectProjectionStoryDigest, func() error {
				return s.sendCurrentStoryDigestLastLevel(session, selectedCharacter, hasSelectedCharacter, "select_character_after_ack_before_scene")
			}); err != nil {
				return err
			}
			if err := timing.measureProjection(selectProjectionAccountNotice, func() error { return s.sendCurrentAccountNoticeProgress(ctx, session) }); err != nil {
				return err
			}
			startsInTutorial := selectedCharacterStartsInTutorial(selectedCharacter, hasSelectedCharacter)
			if session.channelReconnect {
				clearReturnSelectTownReentry(session)
				s.logGameEvent(session, "game-channel-reconnect-normal-select-route-skipped",
					"char_id", charID,
					"target_channel", session.channel.ID,
					"reason", "fresh_target_channel_town_route_runs_after_op4_bootstrap")
			} else if startsInTutorial {
				clearReturnSelectTownReentry(session)
				s.logGameEvent(session, "game-upper-current-scene-transition-op24-deferred",
					"source", "select_character_after_ack",
					"char_id", charID,
					"msg_id", currentSceneTransitionMsgID,
					"tutorial_completed", false,
					"reason", "tutorial_pending_first_scene_is_dungeon_not_town")
				// Every tutorial character must select its own keyboard bank.
				// A fresh normal role can follow Creator on the same connection.
				if _, ok := characterJobByte(selectedCharacter); ok {
					var optionErr error
					if !session.gameOptionNoticeSent {
						optionErr = s.sendAccountGameOptionNotices(session, "select_character_after_ack_tutorial_before_op15")
						if optionErr == nil {
							session.gameOptionNoticeSent = true
						}
					} else {
						optionErr = s.sendSelectedCharacterHotkeyNotice(session, "select_character_after_ack_tutorial_before_op15")
					}
					if optionErr != nil {
						s.logWarn("dnfbridge account game option replay deferred",
							"conn_id", session.connID,
							"char_id", charID,
							"error", optionErr)
					}
				}
				if err := timing.measureProjection(selectProjectionTutorial, func() error {
					return s.sendEnterSelectDungeonState(session, "select_character_after_ack_15", false, false)
				}); err != nil {
					return err
				}
				if err := timing.measureProjection(selectProjectionTutorial, func() error {
					return s.sendCurrentSelectPreviewObjectState(ctx, session, charID, charName, selectedCharacter, hasSelectedCharacter, "select_character_after_scene_gate_op15")
				}); err != nil {
					return err
				}
			} else {
				s.armCurrentInitialTownRoute(session, charID)
				if returnSelectTownReentryPending(session) {
					if err := timing.measureProjection(selectProjectionTownReentry, func() error { return s.resumeCurrentInitialTownRouteAfterReturnSelect(session) }); err != nil {
						return err
					}
				} else {
					s.logGameEvent(session, "game-upper-select-character-tutorial-preview-skipped",
						"source", "select_character_after_ack",
						"char_id", charID,
						"tutorial_completed", hasPersistedDungeonTutorialCompletion(selectedCharacter),
						"tutorial_route_index", currentSelectAckPage1RouteIndex,
						"reason", "current_exe_select_ack_switches_to_page1_and_arms_client_requested_progress36_town_route")
				}
			}
		}
	}
	if err := timing.measureProjection(selectProjectionWallet, func() error { return s.sendCurrentAccountWallet(session, true) }); err != nil {
		s.logGameEvent(session, "选角账号钱包显示刷新暂缓", "error", err)
	}
	if session.channelReconnect {
		return timing.measureProjection(selectProjectionReconnect, func() error { return s.sendCurrentChannelReconnectTownEntry(session) })
	}
	session.sceneBootstrapTailDeferred = true
	session.sceneBootstrapTailSent = false
	resetCurrentDeferredSelectSceneTailProgress(session)
	s.logGameEvent(session, "game-select-scene-tail-deferred",
		"source", "select_character_wait_for_current_op29",
		"char_id", session.selectedCharacterID,
		"reason", "preview_eviction_then_final_actor_binding_before_op27_and_full_state_after_op29",
		"deferred_sequence", "validated_op16_op9_kind3_preview_remove_then_op5_final_mode0_actor_binding_mode1_op27_op28_op29_full_mode1_mode3")
	return nil
}

func loadCurrentSelectAccountProjection(ctx context.Context, accounts dnfrepo.AccountRepository, accountID string, now time.Time) (uint32, []byte) {
	accountCera := uint32(0)
	premiumEntries := []byte{0}
	if accounts == nil {
		return accountCera, premiumEntries
	}
	account, found, err := accounts.Load(ctx, accountID)
	if err != nil || !found {
		return accountCera, premiumEntries
	}
	if balance := currentAccountCera(account); balance > 0 {
		if balance > int64(^uint32(0)) {
			balance = int64(^uint32(0))
		}
		accountCera = uint32(balance)
	}
	premiumEntries = currentSelectAckPremiumEntries(account, now)
	return accountCera, premiumEntries
}
