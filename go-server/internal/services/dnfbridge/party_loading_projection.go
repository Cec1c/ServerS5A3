package dnfbridge

import "longheng.io/server/internal/modules/dnf/alignedcmd"

// Only the admitted loading callback carries this frozen route. Ordinary town
// and retirement callers retain their canonical-only projection contract.
func (s *Service) sendPartyLoadingRealtimeInfo(session *gameSession, state alignedcmd.PartyState) error {
	plan := session.partyLoadingPrepared
	if plan == nil {
		return s.sendRuntimePartyRealtimeInfoLocal(session, state)
	}
	owner := plan.owner
	membership := s.currentPartyProjectionMembershipGuard(owner.route.canonical, &state)
	current := func() bool { return s.partyDungeonLoadingOwnerCurrent(owner) && membership() }
	_, err := s.sendRetiredPartyPacket(session, 0x0099, runtimePartyRealtimeInfoBody(state), &state, current, false)
	return err
}

func (s *Service) sendPartyLoadingFrameProjection(session *gameSession, state alignedcmd.PartyState, source string) (bool, error) {
	if plan := session.partyLoadingPrepared; plan != nil {
		owner := plan.owner
		return s.sendCurrentPartyRecordProjectionWithLoadingOwner(session, session, state, source, nil,
			currentPartyFrameOwnerSelection{Mode: currentPartyFrameOwnerSession}, 0, &owner)
	}
	return s.sendCurrentPartyFrameProjection(session, state, source)
}
