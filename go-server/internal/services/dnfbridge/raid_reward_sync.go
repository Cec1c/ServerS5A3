package dnfbridge

import (
	"time"

	"longheng.io/server/internal/modules/dnf/raid"
)

// 团队安徒恩翻牌全流程同步。
//
// 客户端行为依据（DNF.exe v217）：
//   - 按 ESC（0x023FB410 -> 0x018FBF20）：发送 CS 659(0)。
//   - SC NOTI599（0x02010540 -> 0x06F88D50 -> 0x018FBE70 -> 0x023FB0E0）：仅弹出原生确认框
//     0x332（“是否跳过动画？”）并置 [movie+0x294]=1 停止刷 659(0)，绝不会关闭视频窗口。
//   - 点【确定】或视频自然播完（0x023FB310 / 0x023FAAC0 -> 0x018FBED0(1)）：发送 CS 659(1)；
//     成功动画（1-S.avi / 2-S.avi）点确定后确认框关闭、视频窗口 0x2E6 继续播放，玩家留在动画内等待。
//   - SC 587 {4, 0}（0x0192F17F -> 0x032B9570(0) -> 0x01910EA0）：关闭视频窗口 0x2E6 及未关闭的
//     确认框 0x332，播完结算横幅后进入普通翻牌 stage=1（2 秒，不可点击），切入 stage=2 入口时
//     0x0190C828 -> 0x01F1E870 无条件把 4 张牌外观重置回未翻开宝箱，但绝不清除已写入的 owner。
//   - SC NOTI600 kind=1/0（0x0202F9E0 -> 0x0190B1D0）：每条记录直接写入 cards[CardType].ownerCharID；
//     若 ownerCharID != -1 则永久跳过。因此在接收者进入 stage=2 之前发出的任何队友 kind=1 都会被
//     0x01F1E870 洗成未翻开宝箱并永久锁死。此处采用「已翻牌门禁」：仅当接收者本人普通牌已提交
//     （自己点 660 必然已越过 0x01F1E870，或 15 秒到点自动代翻）后才向其推送含队友牌的 kind=1。
//
// 只作用于安徒恩组队模式（Mode 1、非单人、非超时空）；卢克、超时空、单人走原逻辑。
const (
	currentRaidSyncMovieSkipVotes     = 2
	currentRaidSyncPartyOpenGrace     = 5 * time.Second
	currentRaidSyncPartyHold          = 3 * time.Second
	currentRaidSyncTeamDisplayWindow  = 8 * time.Second
	currentRaidSyncStageLogKind       = "game-raid-sync-stage"
	currentRaidSyncStageLogMessage    = "dnfbridge raid sync stage"
	currentRaidSyncPartyScreenAckNone = 0
)

func currentRaidSyncedAntonBattle(b *runtimeRaidBattle) bool {
	return b != nil && b.Mode == 1 && !b.Single && b.FiendWar == nil
}

func currentRaidSyncedAntonFlow(f *currentAntonRewardFlow) bool {
	return f != nil && f.Mode == 1 && !f.Single && f.FiendWarRetryCount == 0 && f.EntryRefund == nil
}

// 团队牌展示窗口：同步模式为 8 秒，其余模式沿用 PVF MOVIE END TIME。
func currentRaidTeamDisplayWindow(f *currentAntonRewardFlow) time.Duration {
	if currentRaidSyncedAntonFlow(f) {
		return currentRaidSyncTeamDisplayWindow
	}
	return currentAntonMovieWindow(f)
}

// 普通牌面兜底开放时刻：结算 + 动画时长 + 5 秒（无人跳过时保底放行）。
func currentRaidSyncPartyOpenDeadline(f *currentAntonRewardFlow) time.Time {
	return f.CompletedAt.Add(currentAntonMovieWindow(f) + currentRaidSyncPartyOpenGrace)
}

// 未实际收到牌面的人（掉线/卡加载）的代翻时刻：与全团倒计时对齐在 PartyOpenAt + 15s，
// 确保再停 3 秒（PartyOpenAt + 18s）推团队牌时，早翻牌队友的客户端 stage4（约 19s）尚未超时。
func currentRaidSyncPartySelectFallback(f *currentAntonRewardFlow) time.Time {
	open := f.PartyOpenAt
	if open.IsZero() {
		open = currentRaidSyncPartyOpenDeadline(f)
	}
	return open.Add(currentRaidNativeCardChoiceWindow)
}

// 团队牌开放展示：全团普通牌都已提交后再停留 3 秒（或已进入团队牌阶段）。
func currentRaidSyncTeamOpen(f *currentAntonRewardFlow, now time.Time) bool {
	if !f.SquadShownAt.IsZero() {
		return true
	}
	return !f.PartyCommittedAt.IsZero() && !now.Before(f.PartyCommittedAt.Add(currentRaidSyncPartyHold))
}

func (s *Service) currentRaidSyncOnlineMemberCount(state *runtimeRaidState) int {
	online := 0
	for _, member := range state.Members {
		if _, ok := s.onlineGameSession(member.CharID); ok {
			online++
		}
	}
	return online
}

// Caller holds raidMu. 统计当前有效跳过票数（仅计在团成员）与在线人数门槛。
func (s *Service) currentAntonMovieSkipQuorumLocked(live *runtimeRaidState) (votes, threshold int) {
	b := live.Battle
	phase := b.Phase
	members := make(map[uint16]bool, len(live.Members))
	for _, member := range live.Members {
		members[member.CharID] = true
	}
	for id := range b.MovieSkipVotes[phase] {
		if members[id] {
			votes++
		}
	}
	threshold = min(currentRaidSyncMovieSkipVotes, max(1, s.currentRaidSyncOnlineMemberCount(live)))
	return votes, threshold
}

// Caller holds raidMu. 记录一票“确认跳过 / 动画播完”（CS 659(1)），返回是否已放行、是否本次放行、票数与门槛。
func (s *Service) registerCurrentAntonMovieSkipVoteLocked(live *runtimeRaidState, character uint16, now time.Time) (released, justReleased bool, votes, threshold int) {
	b := live.Battle
	phase := b.Phase
	if b.MovieSkipVotes[phase] == nil {
		b.MovieSkipVotes[phase] = map[uint16]bool{}
	}
	b.MovieSkipVotes[phase][character] = true
	votes, threshold = s.currentAntonMovieSkipQuorumLocked(live)
	if !b.MovieSkipReleased[phase].IsZero() {
		return true, false, votes, threshold
	}
	if votes >= threshold {
		b.MovieSkipReleased[phase] = now
		return true, true, votes, threshold
	}
	return false, false, votes, threshold
}

// Caller holds raidMu. 达到跳过门槛、全团在线成员动画结束或到兜底时刻，立刻开放普通翻牌并定格当前组队快照。
func (s *Service) openCurrentAntonPartyStageLocked(live *runtimeRaidState, now time.Time) bool {
	if live == nil || live.Battle == nil {
		return false
	}
	b := live.Battle
	if !currentRaidSyncedAntonBattle(b) || b.Phase > 1 || !b.PhaseCompleted || b.TimedOut {
		return false
	}
	f := b.RewardFlow[b.Phase]
	if !currentRaidSyncedAntonFlow(f) || f.InstanceID != b.InstanceID || f.Phase != b.Phase || !f.PartyOpenAt.IsZero() {
		return false
	}
	reason := ""
	if !b.MovieSkipReleased[b.Phase].IsZero() {
		reason = "skip_quorum"
	} else if votes, threshold := s.currentAntonMovieSkipQuorumLocked(live); votes > 0 && votes >= threshold {
		// 例如第 1 人点确定后第 2 人掉线，在线人数降至 1 时由时钟自动放行，避免白等兜底。
		b.MovieSkipReleased[b.Phase] = now
		s.logInfo(currentRaidSyncStageLogMessage, "kind", currentRaidSyncStageLogKind, "stage", "movie_skip_released",
			"raid_key", live.RaidKey, "instance_id", b.InstanceID, "phase", b.Phase, "votes", votes, "threshold", threshold)
		reason = "skip_quorum"
	} else if !now.Before(currentRaidSyncPartyOpenDeadline(f)) {
		reason = "deadline"
	} else if len(live.Members) > 0 {
		onlineCount := 0
		allReady := true
		for _, member := range live.Members {
			if _, online := s.onlineGameSession(member.CharID); !online {
				continue
			}
			onlineCount++
			if !b.RewardCardReady[b.Phase][member.CharID] {
				allReady = false
				break
			}
		}
		if onlineCount > 0 && allReady {
			reason = "all_ready"
		}
	}
	if reason == "" {
		return false
	}
	f.PartyOpenAt = now
	// 在进入普通翻牌这一刻按当前普通组队定格可见范围，翻牌中途不再跳变。
	displayPeers := make(map[uint16][]uint16, len(f.Recipients))
	for _, owner := range f.Recipients {
		visible := s.currentRaidPartyRewardDisplayMembersForOwner(owner.CharacterID, *live)
		visible[owner.CharacterID] = true
		for _, peer := range f.Recipients {
			if visible[peer.CharacterID] {
				displayPeers[owner.CharacterID] = append(displayPeers[owner.CharacterID], peer.CharacterID)
			}
		}
	}
	f.PartyDisplayPeers = displayPeers
	if len(f.Party) == 0 {
		f.PartyCardPeers = displayPeers
	}
	s.logInfo(currentRaidSyncStageLogMessage, "kind", currentRaidSyncStageLogKind, "stage", "party_open", "reason", reason,
		"raid_key", live.RaidKey, "instance_id", b.InstanceID, "phase", b.Phase, "after_clear_ms", now.Sub(f.CompletedAt).Milliseconds())
	return true
}

// 普通牌面可见范围：同步模式用开放翻牌那一刻定格的当前普通组队，否则实时查询。
func (s *Service) currentAntonPartyDisplayVisible(session *gameSession, state runtimeRaidState) map[uint16]bool {
	if session != nil && state.Battle != nil && state.Battle.Phase <= 1 {
		if f := state.Battle.RewardFlow[state.Battle.Phase]; currentRaidSyncedAntonFlow(f) && f.PartyDisplayPeers != nil {
			if peers, ok := f.PartyDisplayPeers[session.selectedCharacterID]; ok {
				visible := make(map[uint16]bool, len(peers)+1)
				visible[session.selectedCharacterID] = true
				for _, id := range peers {
					visible[id] = true
				}
				return visible
			}
		}
	}
	return s.currentRaidPartyRewardDisplayMembers(session, state)
}

// 同步安徒恩的 NOTI600 kind=1 仅包含「已经真实翻开（Committed）」的同队牌，
// 绝不把未翻开的人作为占位卡发给客户端（避免客户端 0x0190B1D0 提前占死牌位）。
func currentAntonSyncedCommittedPartyCards(order []uint16, committed map[uint16]*currentAntonRewardCard) []raid.RewardDisplayCard {
	var cards []raid.RewardDisplayCard
	for _, id := range order {
		selected := committed[id]
		if selected == nil || !selected.Committed || selected.Card > 3 {
			continue
		}
		cards = append(cards, raid.RewardDisplayCard{
			CharacterID: id,
			CardType:    selected.Card,
			Items:       currentAntonPartyDisplayItems(selected.Plan),
		})
	}
	return cards
}

// 同步安徒恩「已翻牌门禁」：仅当接收者本人普通牌已提交（手动点 660 必然已越过 stage=1->stage=2 的
// 0x01F1E870，或 15 秒到点服务端自动代翻）后，才返回本队当前全部已提交的牌面；未提交前返回 nil，
// 防止慢机/双开后台窗口在 stage=1 期间提前写入队友 owner 后被 0x01F1E870 重置成宝箱并永久锁死。
func (s *Service) currentAntonSyncedVisibleCommittedPartyCards(session *gameSession, state runtimeRaidState) []raid.RewardDisplayCard {
	if session == nil || state.Battle == nil || state.Battle.Phase > 1 {
		return nil
	}
	f := state.Battle.RewardFlow[state.Battle.Phase]
	if !currentRaidSyncedAntonFlow(f) {
		return nil
	}
	me := session.selectedCharacterID
	if self := f.Party[me]; self == nil || !self.Committed {
		return nil
	}
	visible := s.currentAntonPartyDisplayVisible(session, state)
	var order []uint16
	for _, recipient := range f.Recipients {
		if visible[recipient.CharacterID] {
			order = append(order, recipient.CharacterID)
		}
	}
	return currentAntonSyncedCommittedPartyCards(order, f.Party)
}

func currentAntonFlowHasRecipient(f *currentAntonRewardFlow, charID uint16) bool {
	if f == nil || charID == 0 {
		return false
	}
	for _, recipient := range f.Recipients {
		if recipient.CharacterID == charID {
			return true
		}
	}
	return false
}

// 在成员自己的事件循环里执行：普通翻牌开放后，给全团所有尚未收到 587 {4, 0} 的在线有奖成员
// （包括已点确定在等待的人、未按 ESC 或正开着确认框的人）同步下发 587 {4, 0}，
// 触发客户端 0x032B9570(0) 一键关闭视频窗口与确认框并同步进入普通翻牌。
func (s *Service) deliverHeldCurrentAntonPartyScreen(session *gameSession, captured runtimeRaidState) error {
	b := captured.Battle
	if session == nil || !currentRaidSyncedAntonBattle(b) || b.Phase > 1 || !b.PhaseCompleted || b.TimedOut {
		return nil
	}
	f := b.RewardFlow[b.Phase]
	me := session.selectedCharacterID
	if !currentRaidSyncedAntonFlow(f) || f.PartyOpenAt.IsZero() ||
		!currentAntonFlowHasRecipient(f, me) || currentRaidOwnerRewardsCommitted(f, me) {
		return nil
	}
	identity := currentRaidProjectionIdentity{InstanceID: b.InstanceID, Phase: b.Phase, CharID: me, Generation: session.characterGeneration}
	o := &session.raidProjection
	o.mu.Lock()
	pending := !o.failed && o.resultSent && o.resultIdentity == identity && !(o.rewardScreenSent && o.rewardScreenIdentity == identity)
	o.mu.Unlock()
	if !pending {
		return nil
	}
	state, err := s.currentAntonRewardState(session)
	if err != nil {
		return nil
	}
	return s.sendCurrentAntonPartyScreen(session, state, currentRaidSyncPartyScreenAckNone)
}
