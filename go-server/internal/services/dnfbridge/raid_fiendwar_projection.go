package dnfbridge

import (
	"fmt"
	"time"
)

// 调用方持有当前会话 raidProjection.mu；发送失败后要求重连，禁止重放半帧。
func (s *Service) sendCurrentFiendWarProjectionLocked(p *gameSession, state runtimeRaidState, announce, resubscribe bool) error {
	b := state.Battle
	if b == nil || b.FiendWar == nil || !s.currentRaidAuthenticated(p) || b.MemberAccounts[p.selectedCharacterID] != s.accountIDForSession(p) || b.ChannelID != p.channel.ID || b.ChannelType != p.channel.Type {
		return fmt.Errorf("超时空战况投影归属不符")
	}
	if p.raidProjection.failed {
		return fmt.Errorf("超时空投影发送中断，等待重连")
	}
	latest, err := s.latestCurrentRaidProjectionState(p, state)
	if err != nil {
		return err
	}
	return s.sendCurrentFiendWarProjectionPreparedLocked(p, latest, announce, resubscribe)
}

// sendCurrentFiendWarProjectionPreparedLocked assumes the caller already holds
// p.raidProjection.mu, authenticated p, and loaded latest state via
// latestCurrentRaidProjectionState.
func (s *Service) sendCurrentFiendWarProjectionPreparedLocked(p *gameSession, state runtimeRaidState, announce, resubscribe bool) error {
	b := state.Battle
	if b == nil || b.FiendWar == nil || b.MemberAccounts[p.selectedCharacterID] != s.accountIDForSession(p) || b.ChannelID != p.channel.ID || b.ChannelType != p.channel.Type {
		return fmt.Errorf("超时空战况投影归属不符")
	}
	if p.raidProjection.failed {
		return fmt.Errorf("超时空投影发送中断，等待重连")
	}
	id := currentRaidProjectionIdentity{InstanceID: b.InstanceID, Phase: 0, CharID: p.selectedCharacterID, Generation: p.characterGeneration}
	first := !p.raidProjection.initialized || p.raidProjection.identity != id
	fresh := first || resubscribe
	if !fresh && !p.fiendWarProjection.Dirty && b.ProgressVersion <= p.raidProjection.version {
		return nil
	}
	if fresh {
		p.fiendWarProjection = currentFiendWarProjection{}
	}
	view := currentFiendWarProjection{RaidKey: state.RaidKey, Battle: b.FiendWar, Members: append([]runtimeRaidMemberState(nil), state.Members...), Deadline: b.Deadline}
	packets, err := buildCurrentFiendWarBoard(view, p.fiendWarProjection, p.selectedCharacterID, time.Now())
	if err != nil {
		return err
	}
	if fresh && !b.TimedOut && !b.PhaseCompleted {
		// v144's init consumer clears old nodes and restores active board mode.
		// Restore the complete board before resuming deltas; replaying state2
		// would replay the opening movie on a same-instance subscription.
		initial := []currentFiendWarWire{{currentFiendWarInit, nil}}
		if announce && first {
			initial = append(initial, currentFiendWarWire{587, []byte{2, 0}}, currentFiendWarWire{currentFiendWarStateNotice, []byte{2, 0}})
		}
		packets = append(initial, packets...)
	}
	// 失败提示由终局结果独占：601先提交类型3，随后1484状态6读取它。
	// 状态4是结算完成UI入口，不能在每次战况刷新时当作失败通知。
	for _, q := range packets {
		if err := s.sendGameUpperRawClass(p, q.opcode, q.body, 0); err != nil {
			p.raidProjection.failed = true
			return err
		}
	}
	view.Battle = b.FiendWar.Clone()
	p.fiendWarProjection = view
	p.raidProjection.identity, p.raidProjection.initialized, p.raidProjection.version = id, true, b.ProgressVersion
	p.raidProjection.startTransitionSent = true
	return nil
}
