package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"slices"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/raid"
)

// cloneRuntimeRaidQueryState detaches only roster and current-phase data.
// Call under raidMu. Never use this read model to advance a battle.
func cloneRuntimeRaidQueryState(state runtimeRaidState) runtimeRaidState {
	state.NameBytes = bytes.Clone(state.NameBytes)
	state.Members = slices.Clone(state.Members)
	if b := state.Battle; b != nil {
		view := &runtimeRaidBattle{InstanceID:b.InstanceID, Phase:b.Phase,
			MemberAccounts:make(map[uint16]string,len(state.Members)),
			MemberClears:make(map[uint16]uint32,len(state.Members))}
		for _, member := range state.Members {
			id := member.CharID
			view.MemberAccounts[id] = b.MemberAccounts[id]
			view.MemberClears[id] = b.MemberClears[id]
		}
		state.Battle = view
	}
	return state
}

type currentRaidInfoQuery struct {
	viewer currentRaidViewer
	live *runtimeRaidState // identity only outside raidMu
	state runtimeRaidState
	status, phase byte
	member bool
}

func (s *Service) currentRaidInfoSnapshot(viewer currentRaidViewer, key uint32) (currentRaidInfoQuery,bool) {
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	live := s.raids[key]
	if live == nil || key == 0 || live.RaidKey != key {
		return currentRaidInfoQuery{}, false
	}
	member := runtimeRaidMemberIndex(*live, viewer.bound.character) >= 0
	if member {
		if !s.currentRaidInfoContextVisible(viewer.bound.session, *live) {
			return currentRaidInfoQuery{}, false
		}
		if live.Battle != nil && live.Battle.MemberAccounts[viewer.bound.character] != viewer.account {
			return currentRaidInfoQuery{}, false
		}
	} else if !s.currentRaidDirectoryViewContextVisible(viewer.bound.session, *live) {
		return currentRaidInfoQuery{}, false
	}
	status, phase := currentRuntimeRaidStatus(*live)
	return currentRaidInfoQuery{viewer:viewer,live:live,state:cloneRuntimeRaidQueryState(*live),status:status,phase:phase,member:member},true
}

// Check the original binding, object and roster generation after repository
// work or waiting for the socket. No network or repository IO holds raidMu.
func (q *currentRaidInfoQuery) current(s *Service) bool {
	if !q.viewer.current(s) { return false }
	state := &q.state
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	live := s.raids[state.RaidKey]
	visible := false
	if live != nil {
		if q.member {
			visible = s.currentRaidInfoContextVisible(q.viewer.bound.session, *live)
		} else {
			visible = s.currentRaidDirectoryViewContextVisible(q.viewer.bound.session, *live)
		}
	}
	if live != q.live || live.RaidKey != state.RaidKey || !visible ||
		live.rosterGeneration != state.rosterGeneration || live.Started != state.Started ||
		live.LeaderID != state.LeaderID || live.CurrentUIFlags != state.CurrentUIFlags ||
		!bytes.Equal(live.NameBytes,state.NameBytes) || !slices.Equal(live.Members,state.Members) ||
		(live.Battle == nil) != (state.Battle == nil) {
		return false
	}
	if b := live.Battle; b != nil {
		status, phase := currentRuntimeRaidStatus(*live)
		if status != q.status || phase != q.phase || b.InstanceID != state.Battle.InstanceID || b.Phase != state.Battle.Phase {
			return false
		}
		for _, m := range state.Members {
			if b.MemberAccounts[m.CharID] != state.Battle.MemberAccounts[m.CharID] || b.MemberClears[m.CharID] != state.Battle.MemberClears[m.CharID] {
				return false
			}
		}
	}
	return true
}

func (s *Service) handleCurrentRaidInfoQuery(viewer currentRaidViewer, body []byte) error {
	if len(body)!=5 || (body[0]!=1 && body[0]!=2) { return nil }
	query,ok := s.currentRaidInfoSnapshot(viewer,binary.LittleEndian.Uint32(body[1:]))
	if !ok { return nil }
	selector := body[0]
	if query.member { selector=2 }
	projected := s.currentRaidLivePartyProjection(query.state)
	metadata := currentRuntimeRaidMetadataWithStatus(projected,query.status,query.phase)
	reply,err := raid.BuildCurrentInfoReplyBody(metadata,selector)
	if err!=nil { return err }
	session := viewer.bound.session
	current := func() bool { return query.current(s) }
	ctx,cancel := context.WithTimeout(context.Background(),crossSceneProfileBatchTimeout(len(projected.Members)))
	defer cancel()
	batch := newCurrentRaidProfileBatch(s,ctx)
	batch.useVerifiedRaidViewer(viewer.bound,viewer.account,current)
	// Opening the raid roster UI only needs compact NOTI 752 (57B/member) and
	// ACK 1359; synchronous full-roster mode8 priming (N-1 full equipment/avatar/
	// skill packets) causes ~1s stalls and is loaded on demand when inspecting a
	// specific member. Non-member directory views also allow cross-channel raids.
	if err := s.sendCurrentRaidProfileDeltaWithOptions(session, projected, batch, nil, 0, !query.member, false); err != nil {
		return s.currentRaidProfileRequestError(session, err)
	}
	var roster []byte
	if query.member {
		roster,err=raid.BuildCurrentMemberRefreshMode3Body(metadata.RaidKey,metadata.Members)
		if err!=nil { return err }
	}
	err = s.withGameWire(session,func() error {
		if !current() { return nil }
		if err:=s.sendGameUpperRawClassCodecLocked(session,uint16(dnfenum.CmdPacketRequestRaidInfo),reply,1,true);err!=nil { return err }
		s.logGameEvent(session,"game-raid-info-sent","raid_key",metadata.RaidKey,"mode","current_ack1359","selector",selector)
		if query.member && current() {
			return s.sendGameUpperRawClassCodecLocked(session,raid.RaidMemberRefreshMsgID,roster,0,true)
		}
		return nil
	})
	if err != nil || !query.member || !current() || query.state.Started {
		return err
	}
	return s.sendCurrentRuntimeRaidEntryCostWithBatch(session,query.state,&currentRaidAdmissionBatch{ctx:batch.ctx,current:current})
}

