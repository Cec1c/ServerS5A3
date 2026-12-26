package dnfbridge

import (
	"context"
	"fmt"
)

// Keep the completed run as a return owner until the standard entry commits a
// replacement. A refusal after peers retired restores only the same bound
// character generation; it never overwrites a new runtime or grants assets.
type currentRaidRetryReturnOwner struct {
	session     *gameSession
	runtime     *runtimeDungeonState
	character   uint16
	generation  uint64
	channelID   int
	channelType uint8
	gates       currentRaidRetrySceneGates
	retired     bool
}
type currentRaidRetrySceneGates struct {
	sceneBootstrapTailPacketIndex           int
	sceneBootstrapTailObjectMode1Pending    bool
	sceneBootstrapTailPostStage             currentDeferredSelectSceneTailPostStage
	confirmedDungeonReturnStatePending      bool
	selectorReturnPresence                  *currentSelectorReturnPresence
	initialTownRouteCharacterID             uint16
	initialTownRouteStage                   currentInitialTownRouteStage
	initialTownLocationNotificationsSent    bool
	initialTownQuestSnapshotsSent           bool
	initialTownSkillInfoPrepared            bool
	initialTownSkillInfoSent                bool
	initialTownSkillInfo                    currentSceneSkillInfoProjection
	initialTownLegacySceneReadyAccepted     bool
	initialTownAdventureOverheadRefreshSent bool
	initialTownCombatPowerAffixesSent       bool
	townSceneReadyCharacterID               uint16
	townActorOwnerChannel                   byte
	sceneBootstrapTailDeferred              bool
	sceneBootstrapTailSent                  bool
	runtimeAfterBlacklistSent               bool
	runtimeFinishLoadingGateSent            bool
	fpsFinishLoadingGateSent                bool
	selectedUserInfoRefreshSent             bool
	selectedUserInfoMode3Sent               bool
	currentSceneObjectListSent              bool
	selectedItemListRefreshSent             bool
	selectedItemListBootstrapCharacterID    uint16
	selectedEquipmentUpdateSent             bool
	selectedCreatureStateTableSent          bool
	selectedRentalWalletStateSent           bool
	expertJobInfoCharacterID                uint16
	selectPreviewActorRemoved               bool
	preDungeonContextPlayerStateSent        bool
	snakeDungeonSkillInfo                   *currentSnakeDungeonSkillInfo
	postStartMapPlayerStateSent             bool
	deferredDungeonUserStateObjectKey       uint16
	dungeonUserStateActive                  bool
	currentFinishLoadingStateSent           bool
	currentFinishLoadingCompletionSent      bool
	postFinishLoadingPlayerStateSent        bool
	returnTownFinishLoadingAckOnly          bool
	enterSelectDungeonSent                  bool
	enterSelectDungeonAckSent               bool
	enterSelectDungeonContextSent           bool
	backToVillageEnterSelectPending         bool
	townSelectorOriginSnapshot              currentTownPositionSnapshot
	townSelectorOriginBound                 bool
	townPositionSnapshot                    currentTownPositionSnapshot
}

func captureCurrentRaidRetrySceneGates(session *gameSession) currentRaidRetrySceneGates {
	finishGates := session.finishLoadingGateSnapshot()
	return currentRaidRetrySceneGates{selectorReturnPresence: session.selectorReturnPresence, sceneBootstrapTailPacketIndex: session.sceneBootstrapTailPacketIndex, sceneBootstrapTailObjectMode1Pending: session.sceneBootstrapTailObjectMode1Pending, sceneBootstrapTailPostStage: session.sceneBootstrapTailPostStage, confirmedDungeonReturnStatePending: session.confirmedDungeonReturnStatePending, initialTownRouteCharacterID: session.initialTownRouteCharacterID, initialTownRouteStage: session.initialTownRouteStage, initialTownLocationNotificationsSent: session.initialTownLocationNotificationsSent, initialTownQuestSnapshotsSent: session.initialTownQuestSnapshotsSent, initialTownSkillInfoPrepared: session.initialTownSkillInfoPrepared, initialTownSkillInfoSent: session.initialTownSkillInfoSent, initialTownSkillInfo: session.initialTownSkillInfo, initialTownLegacySceneReadyAccepted: session.initialTownLegacySceneReadyAccepted, initialTownAdventureOverheadRefreshSent: session.initialTownAdventureOverheadRefreshSent, initialTownCombatPowerAffixesSent: session.initialTownCombatPowerAffixesSent, townSceneReadyCharacterID: session.townSceneReadyCharacterID, townActorOwnerChannel: session.townActorOwnerChannel, sceneBootstrapTailDeferred: session.sceneBootstrapTailDeferred, sceneBootstrapTailSent: session.sceneBootstrapTailSent, runtimeAfterBlacklistSent: session.runtimeAfterBlacklistSent, runtimeFinishLoadingGateSent: session.runtimeFinishLoadingGateSent, fpsFinishLoadingGateSent: session.fpsFinishLoadingGateSent, selectedUserInfoRefreshSent: session.selectedUserInfoRefreshSent, selectedUserInfoMode3Sent: session.selectedUserInfoMode3Sent, currentSceneObjectListSent: session.currentSceneObjectListSent, selectedItemListRefreshSent: session.selectedItemListRefreshSent, selectedItemListBootstrapCharacterID: session.selectedItemListBootstrapCharacterID, selectedEquipmentUpdateSent: session.selectedEquipmentUpdateSent, selectedCreatureStateTableSent: session.selectedCreatureStateTableSent, selectedRentalWalletStateSent: session.selectedRentalWalletStateSent, expertJobInfoCharacterID: session.expertJobInfoCharacterID, selectPreviewActorRemoved: session.selectPreviewActorRemoved, preDungeonContextPlayerStateSent: session.preDungeonContextPlayerStateSent, snakeDungeonSkillInfo: session.snakeDungeonSkillInfo, postStartMapPlayerStateSent: session.postStartMapPlayerStateSent, deferredDungeonUserStateObjectKey: session.deferredDungeonUserStateObjectKey, dungeonUserStateActive: session.dungeonUserStateActive.Load(), currentFinishLoadingStateSent: finishGates.State, currentFinishLoadingCompletionSent: finishGates.Completion, postFinishLoadingPlayerStateSent: finishGates.PostFinish, returnTownFinishLoadingAckOnly: session.returnTownFinishLoadingAckOnly, enterSelectDungeonSent: session.enterSelectDungeonSent, enterSelectDungeonAckSent: session.enterSelectDungeonAckSent, enterSelectDungeonContextSent: session.enterSelectDungeonContextSent, backToVillageEnterSelectPending: session.backToVillageEnterSelectPending, townSelectorOriginSnapshot: session.townSelectorOriginSnapshot, townSelectorOriginBound: session.townSelectorOriginBound, townPositionSnapshot: session.townPositionSnapshot}
}
func (g currentRaidRetrySceneGates) restore(session *gameSession) {
	session.selectorReturnPresence = g.selectorReturnPresence
	session.sceneBootstrapTailPacketIndex = g.sceneBootstrapTailPacketIndex
	session.sceneBootstrapTailObjectMode1Pending = g.sceneBootstrapTailObjectMode1Pending
	session.sceneBootstrapTailPostStage = g.sceneBootstrapTailPostStage
	session.confirmedDungeonReturnStatePending = g.confirmedDungeonReturnStatePending
	session.initialTownRouteCharacterID = g.initialTownRouteCharacterID
	session.initialTownRouteStage = g.initialTownRouteStage
	session.initialTownLocationNotificationsSent = g.initialTownLocationNotificationsSent
	session.initialTownQuestSnapshotsSent = g.initialTownQuestSnapshotsSent
	session.initialTownSkillInfoPrepared = g.initialTownSkillInfoPrepared
	session.initialTownSkillInfoSent = g.initialTownSkillInfoSent
	session.initialTownSkillInfo = g.initialTownSkillInfo
	session.initialTownLegacySceneReadyAccepted = g.initialTownLegacySceneReadyAccepted
	session.initialTownAdventureOverheadRefreshSent = g.initialTownAdventureOverheadRefreshSent
	session.initialTownCombatPowerAffixesSent = g.initialTownCombatPowerAffixesSent
	session.townSceneReadyCharacterID = g.townSceneReadyCharacterID
	session.townActorOwnerChannel = g.townActorOwnerChannel
	session.sceneBootstrapTailDeferred = g.sceneBootstrapTailDeferred
	session.sceneBootstrapTailSent = g.sceneBootstrapTailSent
	session.runtimeAfterBlacklistSent = g.runtimeAfterBlacklistSent
	session.runtimeFinishLoadingGateSent = g.runtimeFinishLoadingGateSent
	session.fpsFinishLoadingGateSent = g.fpsFinishLoadingGateSent
	session.selectedUserInfoRefreshSent = g.selectedUserInfoRefreshSent
	session.selectedUserInfoMode3Sent = g.selectedUserInfoMode3Sent
	session.currentSceneObjectListSent = g.currentSceneObjectListSent
	session.selectedItemListRefreshSent = g.selectedItemListRefreshSent
	session.selectedItemListBootstrapCharacterID = g.selectedItemListBootstrapCharacterID
	session.selectedEquipmentUpdateSent = g.selectedEquipmentUpdateSent
	session.selectedCreatureStateTableSent = g.selectedCreatureStateTableSent
	session.selectedRentalWalletStateSent = g.selectedRentalWalletStateSent
	session.expertJobInfoCharacterID = g.expertJobInfoCharacterID
	session.selectPreviewActorRemoved = g.selectPreviewActorRemoved
	session.preDungeonContextPlayerStateSent = g.preDungeonContextPlayerStateSent
	session.snakeDungeonSkillInfo = g.snakeDungeonSkillInfo
	session.postStartMapPlayerStateSent = g.postStartMapPlayerStateSent
	session.deferredDungeonUserStateObjectKey = g.deferredDungeonUserStateObjectKey
	session.dungeonUserStateActive.Store(g.dungeonUserStateActive)
	session.setFinishLoadingGates(finishLoadingGates{State: g.currentFinishLoadingStateSent, Completion: g.currentFinishLoadingCompletionSent, PostFinish: g.postFinishLoadingPlayerStateSent})
	session.returnTownFinishLoadingAckOnly = g.returnTownFinishLoadingAckOnly
	session.enterSelectDungeonSent = g.enterSelectDungeonSent
	session.enterSelectDungeonAckSent = g.enterSelectDungeonAckSent
	session.enterSelectDungeonContextSent = g.enterSelectDungeonContextSent
	session.backToVillageEnterSelectPending = g.backToVillageEnterSelectPending
	session.townSelectorOriginSnapshot = g.townSelectorOriginSnapshot
	session.townSelectorOriginBound = g.townSelectorOriginBound
	resetCurrentTownEnterSelectSceneLocked(session)
	session.townPositionSnapshot = g.townPositionSnapshot
}

func (s *Service) captureCurrentRaidRetryReturnOwners(leader *gameSession, runtime *runtimeDungeonState) ([]currentRaidRetryReturnOwner, error) {
	if runtime == nil {
		return nil, nil
	}
	var ids []uint16
	if runtime.raidEntry != nil {
		ids = append([]uint16(nil), runtime.raidEntry.Participants...)
	} else {
		state := runtimePartyStateSnapshot(leader)
		members := runtimePartyMembers(state)
		if state.PartyID > 0 && len(members) >= 2 {
			for _, member := range members {
				if member.UserID != 0 {
					ids = append(ids, member.UserID)
				}
			}
		} else if leader != nil && leader.selectedCharacterID != 0 {
			ids = []uint16{leader.selectedCharacterID}
		}
	}
	owners := make([]currentRaidRetryReturnOwner, 0, len(ids))
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	for _, id := range ids {
		peer := leader
		if peer == nil || peer.selectedCharacterID != id {
			var ok bool
			peer, ok = s.onlineGameSession(id)
			if !ok || peer == nil {
				return nil, fmt.Errorf("%w: retry return owner %d offline", errCompletedPartyActionNotReady, id)
			}
		}
		capture := func() error {
			peer.dungeon.mu.Lock()
			defer peer.dungeon.mu.Unlock()
			old := peer.dungeon.runtime
			// A member may already have returned to town without leaving the
			// party. There is no completed owner to retire or restore for them;
			// the ordinary entry preflight still validates their town state.
			if runtime.raidEntry == nil && old == nil {
				return nil
			}
			valid := old != nil && s.currentCompletedDungeonActionReady(peer, old)
			if runtime.raidEntry != nil {
				valid = valid && old.raidEntry != nil &&
					old.raidEntry.InstanceID == runtime.raidEntry.InstanceID &&
					old.raidEntry.RunID == runtime.raidEntry.RunID
			} else if runtime.partyInstance != nil {
				valid = valid && old.partyInstance == runtime.partyInstance
			} else {
				valid = valid && old == runtime
			}
			if !valid {
				return fmt.Errorf("%w: retry completed return owner %d changed", errCompletedPartyActionNotReady, id)
			}
			peer.townMu.Lock()
			gates := captureCurrentRaidRetrySceneGates(peer)
			peer.townMu.Unlock()
			owners = append(owners, currentRaidRetryReturnOwner{session: peer, runtime: old, character: id, generation: peer.characterGeneration, channelID: peer.channel.ID, channelType: peer.channel.Type, gates: gates})
			return nil
		}
		var err error
		if peer == leader {
			err = capture()
		} else {
			err = s.callGameSession(ctx, peer, "raid-retry-save-completed-return-owner", capture)
		}
		if err != nil {
			return nil, err
		}
	}
	return owners, nil
}
func (s *Service) restoreCurrentRaidRetryReturnOwners(leader *gameSession, owners []currentRaidRetryReturnOwner) {
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	for i := range owners {
		// A timed-out call can leave its retirement callback running. Keep a
		// pointer to the shared owner and inspect its permit only on the peer's
		// event loop, after that callback, rather than copying a stale bool here.
		owner := &owners[i]
		restore := func() error {
			peer := owner.session
			if !owner.retired {
				return nil
			}
			if peer.selectedCharacterID != owner.character || peer.characterGeneration != owner.generation || !s.currentRaidAuthenticated(peer) ||
				peer.channel.ID != owner.channelID || peer.channel.Type != owner.channelType ||
				s.accountIDForSession(peer) != owner.runtime.AccountID {
				return nil
			}
			peer.dungeon.mu.Lock()
			if peer.dungeon.runtime != nil || owner.runtime.townReturnPending {
				peer.dungeon.mu.Unlock()
				return nil
			}
			setSessionDungeonRuntimeLocked(peer, owner.runtime)
			setCurrentAikenSupportTitleProjection(peer, owner.runtime)
			if !s.currentCompletedDungeonActionReady(peer, owner.runtime) {
				setSessionDungeonRuntimeLocked(peer, nil)
				setCurrentAikenSupportTitleProjection(peer, nil)
				peer.dungeon.mu.Unlock()
				return nil
			}
			if scene, ok := owner.runtime.Session.RuntimeScene(); ok {
				s.adoptPartyDungeonInstance(peer, owner.runtime, scene)
				if owner.runtime.secretShopChecked && owner.runtime.secretShop != nil {
					// A refused retry restores the completed room and its frozen
					// merchant; retirement already removed the old client NPC.
					owner.runtime.secretShopRetryPending = true
					s.retryPendingCurrentSecretShopLocked(peer, owner.runtime, scene)
				}
			}
			peer.townMu.Lock()
			owner.gates.restore(peer)
			peer.townMu.Unlock()
			peer.dungeon.mu.Unlock()
			synchronizeDungeonEntryTownFence(peer)
			if s.onlinePlayers != nil {
				s.onlinePlayers.LeaveAreaSession(owner.character, peer)
			}
			if err := s.switchCurrentPetGrowthClock(peer, currentPetGrowthClockDungeon, s.gameplayNow(), "raid_retry_return_owner_restored"); err != nil {
				s.logGameEvent(peer, "game-pet-growth-clock-start-deferred", "source", "raid_retry_return_owner_restored", "error", err)
			}
			fields := []any{"reason", "new_entry_not_committed", "dungeon_id", owner.runtime.Dungeon.ID}
			if owner.runtime.raidEntry != nil {
				fields = append(fields, "run_id", owner.runtime.raidEntry.RunID)
			}
			s.logGameEvent(peer, "game-raid-retry-completed-return-owner-restored", fields...)
			return nil
		}
		var err error
		if owner.session == leader {
			err = restore()
		} else {
			err = s.callGameSession(ctx, owner.session, "raid-retry-restore-completed-return-owner", restore)
		}
		if err != nil {
			s.logWarn("raid retry restore return owner deferred", "error", err)
		}
	}
}

func currentRaidRetryOwnerForSession(owners []currentRaidRetryReturnOwner, session *gameSession) *currentRaidRetryReturnOwner {
	for i := range owners {
		if owners[i].session == session {
			return &owners[i]
		}
	}
	return nil
}
