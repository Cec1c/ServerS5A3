package dnfbridge

// Eligibility is frozen at clear; visibility follows the viewer's current
// squad. Personal completion is handled separately from this shared roster.
func (s *Service) currentRaidPartyRewardDisplayMembers(session *gameSession, state runtimeRaidState) map[uint16]bool {
	visible := map[uint16]bool{}
	if session == nil || state.Battle == nil {
		return visible
	}
	return s.currentRaidPartyRewardDisplayMembersForOwner(session.selectedCharacterID, state)
}

func (s *Service) currentRaidPartyRewardDisplayMembersForOwner(owner uint16, state runtimeRaidState) map[uint16]bool {
	visible := map[uint16]bool{}
	if owner == 0 || state.Battle == nil {
		return visible
	}
	index := runtimeRaidMemberIndex(state, owner)
	if index < 0 {
		return visible
	}
	visible[owner] = true
	group := state.Members[index].GroupIndex
	if state.Battle.Mode == 3 {
		// Fiend War retires its temporary encounter party at clear.
		for _, member := range state.Members {
			if member.GroupIndex == group {
				visible[member.CharID] = true
			}
		}
		return visible
	}
	party, found := s.runtimePartyManagerForService().SnapshotByUser(owner, 0)
	if !found {
		return visible
	}
	for _, peer := range party.Members {
		if i := runtimeRaidMemberIndex(state, peer.UserID); i >= 0 && state.Members[i].GroupIndex == group {
			visible[peer.UserID] = true
		}
	}
	return visible
}

// Team Anton can show its selection masks while other players are already
// choosing. Revealing their actual cards before this viewer commits can lose
// those reveals when the native client advances to its own reveal stage.
func currentRaidPartyRewardRevealReady(b *runtimeRaidBattle, viewer uint16) bool {
	if b.Mode != 1 || b.Single {
		return true
	}
	own := b.RewardCards[b.Phase][viewer]
	return own != nil && own.Committed
}
