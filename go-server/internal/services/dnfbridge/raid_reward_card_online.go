package dnfbridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"strconv"
	"time"

	"longheng.io/server/internal/modules/dnf/raid"
	"longheng.io/server/internal/modules/dnf/raidcurrency"
)

type currentAntonRewardCard struct {
	Card        byte
	Group       byte
	Plan        currentAntonRewardPlan
	Committed   bool
	CommittedAt time.Time
	Manual      bool
	// RefreshListTypes records the character containers written by the first
	// successful grant. RefreshRecorded distinguishes that authoritative empty
	// scope from an older card whose placements must be reconstructed.
	RefreshListTypes []byte
	RefreshRecorded  bool
}

type currentAntonRewardPacket struct {
	opcode uint16
	class  byte
	body   []byte
}

func (s *Service) sendCurrentAntonRewardPackets(session *gameSession, state runtimeRaidState, packets []currentAntonRewardPacket, markScreen bool) error {
	if !s.currentRaidAuthenticated(session) {
		return raid.ErrRewardOwnership
	}
	o := &session.raidProjection
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.failed {
		return fmt.Errorf("Anton reward transport previously failed")
	}
	latest, err := s.latestCurrentRaidProjectionState(session, state)
	if err != nil {
		return err
	}
	identity := currentRaidProjectionIdentity{InstanceID: latest.Battle.InstanceID, Phase: latest.Battle.Phase, CharID: session.selectedCharacterID, Generation: session.characterGeneration}
	squadShown := o.rewardSquadDisplayIdentity == identity && !o.rewardSquadDisplayShownAt.IsZero()
	if f := latest.Battle.RewardFlow[latest.Battle.Phase]; currentRaidOwnerRewardsCommitted(f, session.selectedCharacterID) &&
		// 同步模式只在这台客户端确实已收到团队牌后才拦截迟到的普通牌包，
		// 否则自己刚翻开的牌会被当成迟到包丢掉。
		(currentRaidSyncedAntonFlow(f) && squadShown || !currentRaidSyncedAntonFlow(f) && (f.squadRequired() || squadShown)) {
		// A delayed click/movie packet must not reopen party masks over the
		// already committed squad/break screen. A final Anton kind0 reply is
		// different: it completes the already-owned party card with no gold
		// descriptors. The clock may settle the squad before that request arrives.
		var goldReply []byte
		if !markScreen {
			if card := f.Party[session.selectedCharacterID]; card != nil && card.Committed {
				goldReply, err = raid.BuildRewardListBody(0, []raid.RewardDisplayCard{{CharacterID: session.selectedCharacterID, CardType: card.Card}})
				if err != nil {
					return err
				}
			}
		}
		ownedGoldReply := func(packet currentAntonRewardPacket) bool {
			return len(goldReply) != 0 && packet.class == 0 && packet.opcode == 600 && bytes.Equal(packet.body, goldReply)
		}
		for _, packet := range packets {
			if packet.class != 1 && !ownedGoldReply(packet) {
				s.logCurrentRaidRewardWire(session, packet, latest.Battle.InstanceID, latest.Battle.Mode, latest.Battle.Phase, false, "squad_shown_at_filtered")
			}
		}
		filtered := packets[:0]
		for _, packet := range packets {
			if packet.class == 1 || ownedGoldReply(packet) {
				filtered = append(filtered, packet)
			}
		}
		packets = filtered
		markScreen = false
	}
	if markScreen && o.rewardScreenSent && o.rewardScreenIdentity == identity {
		if len(packets) > 0 && packets[0].class == 1 {
			packets = packets[:1]
		} else {
			packets = nil
		}
	}
	for _, packet := range packets {
		if err := s.sendGameUpperRawClassCodec(session, packet.opcode, packet.body, packet.class, true); err != nil {
			s.logCurrentRaidRewardWire(session, packet, latest.Battle.InstanceID, latest.Battle.Mode, latest.Battle.Phase, false, "send_failed")
			o.failed = true
			if session.conn != nil {
				_ = session.conn.Close()
			}
			return err
		}
		s.logCurrentRaidRewardWire(session, packet, latest.Battle.InstanceID, latest.Battle.Mode, latest.Battle.Phase, true, "")
	}
	synced := currentRaidSyncedAntonBattle(latest.Battle)
	partyAnchor := false
	for _, packet := range packets {
		if packet.class == 0 && packet.opcode == 600 && len(packet.body) > 0 && packet.body[0] == 1 {
			partyAnchor = true
			break
		}
		// 同步安徒恩打开普通牌面时不发未翻开的假卡，以 587 state4 下发作为 15 秒选牌锚点。
		if synced && markScreen && packet.class == 0 && packet.opcode == 587 && len(packet.body) == 2 && packet.body[0] == 4 && packet.body[1] == 0 {
			partyAnchor = true
			break
		}
	}
	if partyAnchor {
		now := time.Now()
		s.raidMu.Lock()
		s.markCurrentAntonPartyShownLocked(latest.Battle.InstanceID, latest.Battle.Phase, now)
		if markScreen {
			s.markCurrentRaidPartySelectionShownLocked(identity.InstanceID, identity.Phase, identity.CharID, now)
		}
		s.raidMu.Unlock()
	}
	if markScreen {
		o.rewardScreenIdentity, o.rewardScreenSent = identity, true
	}
	if latest.Battle.Mode == 1 || latest.Battle.Mode == 3 || latest.Battle.Mode == 2 && !latest.Battle.Single {
		// Share successful manual party displays with the flow projection.
		// Gold masks must not replace the party display signature.
		for _, packet := range packets {
			if packet.class == 0 && packet.opcode == 600 && len(packet.body) > 0 && packet.body[0] == 1 {
				sum := sha256.Sum256(packet.body)
				o.rewardDisplayIdentity = identity
				o.rewardDisplaySignature = sum
				if synced {
					if o.rewardListIdentity != identity {
						o.rewardListIdentity, o.rewardListSignatures = identity, [4][32]byte{}
					}
					o.rewardListSignatures[1] = sum
				}
			}
		}
	}
	return nil
}

// A client cannot initiate reward selection until this connection received
// the authoritative result. Reconnection must restore that result first.
func currentAntonResultDelivered(session *gameSession, state runtimeRaidState) bool {
	if session == nil || state.Battle == nil {
		return false
	}
	return currentAntonResultDeliveredTarget(session, currentRaidMoviePromptTarget{instanceID: state.Battle.InstanceID, phase: state.Battle.Phase})
}

func currentAntonResultDeliveredTarget(session *gameSession, target currentRaidMoviePromptTarget) bool {
	if session == nil {
		return false
	}
	o := &session.raidProjection
	o.mu.Lock()
	defer o.mu.Unlock()
	identity := currentRaidProjectionIdentity{InstanceID: target.instanceID, Phase: target.phase, CharID: session.selectedCharacterID, Generation: session.characterGeneration}
	return !o.failed && o.resultSent && o.resultIdentity == identity
}

// currentAntonMoviePromptTarget keeps the result/ownership gate used by the
// reward-card owner while reading the live projection in place. The 659/0 path
// does not need a mutable raid snapshot, so it must not clone the whole raid.
func (s *Service) currentAntonMoviePromptTarget(session *gameSession) (currentRaidMoviePromptTarget, error) {
	if !s.currentRaidAuthenticated(session) {
		return currentRaidMoviePromptTarget{}, raid.ErrRewardOwnership
	}
	s.raidMu.Lock()
	live, err := s.currentRaidLiveProjectionLocked(session, currentRaidProjectionExpectation{})
	if err != nil {
		s.raidMu.Unlock()
		return currentRaidMoviePromptTarget{}, raid.ErrRewardOwnership
	}
	b := live.Battle
	committed := (!b.Single && b.Phase == 0) || s.currentAntonFinalWeeklyCommittedLocked(*live)
	target := currentRaidMoviePromptTarget{
		raidKey:          live.RaidKey,
		instanceID:       b.InstanceID,
		phase:            b.Phase,
		partyAlreadyOpen: currentRaidSyncedAntonBattle(b) && b.RewardFlow[b.Phase] != nil && !b.RewardFlow[b.Phase].PartyOpenAt.IsZero(),
	}
	if !committed {
		s.raidMu.Unlock()
		return currentRaidMoviePromptTarget{}, raid.ErrRewardOwnership
	}
	result, resultErr := prepareCurrentAntonResultProjection(*live, 0)
	s.raidMu.Unlock()
	if !currentAntonResultDeliveredTarget(session, target) {
		return currentRaidMoviePromptTarget{}, raid.ErrRewardOwnership
	}
	if resultErr != nil || result.Failed {
		return currentRaidMoviePromptTarget{}, raid.ErrRewardIneligible
	}
	return target, nil
}

func (s *Service) currentAntonRewardState(session *gameSession) (runtimeRaidState, error) {
	if !s.currentRaidAuthenticated(session) {
		return runtimeRaidState{}, raid.ErrRewardOwnership
	}
	s.raidMu.Lock()
	live := s.runtimeRaidByMemberLocked(session.selectedCharacterID)
	var state runtimeRaidState
	if live != nil {
		state = cloneRuntimeRaidState(*live)
	}
	committed := state.Battle != nil && ((!state.Battle.Single && state.Battle.Phase == 0) || s.currentAntonFinalWeeklyCommittedLocked(state))
	s.raidMu.Unlock()
	b := state.Battle
	if b == nil || !committed || b.ChannelID != session.channel.ID || b.ChannelType != session.channel.Type || b.MemberAccounts[session.selectedCharacterID] != s.accountIDForSession(session) || !currentAntonResultDelivered(session, state) {
		return runtimeRaidState{}, raid.ErrRewardOwnership
	}
	result, err := prepareCurrentAntonResultProjection(state, 0)
	if err != nil || result.Failed {
		return runtimeRaidState{}, raid.ErrRewardIneligible
	}
	return state, nil
}

func (s *Service) handleCurrentAntonMovieCompletion(session *gameSession, op uint16, body []byte) error {
	req, err := raid.DecodeMovieSkipRequest(body)
	if err != nil {
		return s.sendRaidCommandFailure(session, op)
	}
	if session != nil {
		session.raidProjection.mu.Lock()
		failed := session.raidProjection.failed
		session.raidProjection.mu.Unlock()
		if failed {
			return fmt.Errorf("raid movie transport previously failed")
		}
	}
	if handled, err := s.handleCurrentRaidFailureMovieCompletion(session, op, req.Completed); handled {
		return err
	}
	if !req.Completed {
		target, err := s.currentAntonMoviePromptTarget(session)
		if err != nil {
			return s.sendRaidCommandFailure(session, op)
		}
		return s.sendCurrentRaidMovieSkipPrompt(session, target, op)
	}
	state, err := s.currentAntonRewardState(session)
	if err != nil {
		return s.sendRaidCommandFailure(session, op)
	}
	synced := currentRaidSyncedAntonBattle(state.Battle)
	s.raidMu.Lock()
	live := s.runtimeRaidByMemberLocked(session.selectedCharacterID)
	valid := live != nil && live.Battle != nil && live.Battle.InstanceID == state.Battle.InstanceID && live.Battle.Phase == state.Battle.Phase
	partyOpen, partyOpened := false, false
	justReleased, votes, threshold := false, 0, 0
	var openedSnapshot runtimeRaidState
	if valid {
		if live.Battle.RewardCardReady[state.Battle.Phase] == nil {
			live.Battle.RewardCardReady[state.Battle.Phase] = map[uint16]bool{}
		}
		live.Battle.RewardCardReady[state.Battle.Phase][session.selectedCharacterID] = true
		if synced {
			now := time.Now()
			_, justReleased, votes, threshold = s.registerCurrentAntonMovieSkipVoteLocked(live, session.selectedCharacterID, now)
			partyOpened = s.openCurrentAntonPartyStageLocked(live, now)
			f := live.Battle.RewardFlow[state.Battle.Phase]
			partyOpen = f != nil && !f.PartyOpenAt.IsZero()
			if partyOpened {
				openedSnapshot = cloneRuntimeRaidState(*live)
			}
			if partyOpen {
				state = cloneRuntimeRaidState(*live)
			}
		}
	}
	s.raidMu.Unlock()
	if !valid {
		return s.sendRaidCommandFailure(session, op)
	}
	o := &session.raidProjection
	o.mu.Lock()
	o.movieIdentity = currentRaidProjectionIdentity{InstanceID: state.Battle.InstanceID, Phase: state.Battle.Phase, CharID: session.selectedCharacterID, Generation: session.characterGeneration}
	o.movieCompleted = true
	o.mu.Unlock()
	s.logInfo("dnfbridge raid movie stage", "kind", "game-raid-movie-stage", "char_id", session.selectedCharacterID, "instance_id", state.Battle.InstanceID, "mode", state.Battle.Mode, "phase", state.Battle.Phase, "stage", 1)
	if synced && justReleased {
		s.logInfo(currentRaidSyncStageLogMessage, "kind", currentRaidSyncStageLogKind, "stage", "movie_skip_released",
			"char_id", session.selectedCharacterID, "instance_id", state.Battle.InstanceID, "phase", state.Battle.Phase, "votes", votes, "threshold", threshold)
	}
	if partyOpened {
		// 跳过票数达标（或最后一人结束动画）：全团所有其他在线成员在各自事件循环里同步收到 587 {4, 0}，
		// 客户端 0x032B9570(0) 一键关闭视频窗口与确认框并同步进入普通翻牌。
		s.queueCurrentRaidDungeonProgress(openedSnapshot)
	}
	if flow := state.Battle.RewardFlow[state.Battle.Phase]; currentRaidOwnerRewardsCommitted(flow, session.selectedCharacterID) && flow.squadRequired() {
		if err := s.sendCurrentAntonRewardPackets(session, state, []currentAntonRewardPacket{{opcode: op, class: 1, body: []byte{1}}}, false); err != nil {
			return err
		}
		return s.sendCurrentAntonRewardFlowProjection(session, state)
	}
	if synced {
		if !partyOpen {
			// 票数未达标（如 2 人团仅第 1 人点确定），只回 659 ACK，不发 587 {4, 0}；
			// 客户端关闭确认框后留在动画界面继续等待队友，绝不提前进入普通翻牌。
			s.logInfo(currentRaidSyncStageLogMessage, "kind", currentRaidSyncStageLogKind, "stage", "movie_skip_held",
				"char_id", session.selectedCharacterID, "instance_id", state.Battle.InstanceID, "phase", state.Battle.Phase, "votes", votes, "threshold", threshold)
			return s.sendCurrentAntonRewardPackets(session, state, []currentAntonRewardPacket{{opcode: op, class: 1, body: []byte{1}}}, false)
		}
	}
	return s.sendCurrentAntonPartyScreen(session, state, op)
}

// 下发普通翻牌界面（state4 + kind1 牌面 + kind0 金币牌面）。ackOp 非 0 时先回该请求的 ACK；
// 为 0 时是服务端主动下发（全团同步开放），不伪造 ACK，也不回失败包。
func (s *Service) sendCurrentAntonPartyScreen(session *gameSession, state runtimeRaidState, ackOp uint16) error {
	fail := func() error {
		if ackOp == currentRaidSyncPartyScreenAckNone {
			return nil
		}
		return s.sendRaidCommandFailure(session, ackOp)
	}
	// Successful reward state4 has stateArgument0 in either phase. Argument1
	// is reserved for failure and must not be derived from the phase index.
	var packets []currentAntonRewardPacket
	if ackOp != currentRaidSyncPartyScreenAckNone {
		packets = append(packets, currentAntonRewardPacket{opcode: ackOp, class: 1, body: []byte{1}})
	}
	packets = append(packets, currentAntonRewardPacket{opcode: 587, class: 0, body: []byte{4, 0}})
	if currentAntonPhaseClearCount(state.Battle, session.selectedCharacterID) < state.Battle.AntonRewards.Phases[state.Battle.Phase].MinimumClears {
		return s.sendCurrentAntonRewardPackets(session, state, packets, true)
	}
	member := state.Members[runtimeRaidMemberIndex(state, session.selectedCharacterID)]
	peers := state.Members
	if flow := state.Battle.RewardFlow[state.Battle.Phase]; flow != nil {
		peers = nil
		found := false
		for _, owner := range flow.Recipients {
			if owner.CharacterID == member.CharID {
				member.GroupIndex, found = owner.Group, true
			}
			peers = append(peers, runtimeRaidMemberState{CharID: owner.CharacterID, GroupIndex: owner.Group})
		}
		if !found {
			return fail()
		}
	}
	synced := currentRaidSyncedAntonBattle(state.Battle)
	var visible map[uint16]bool
	if synced {
		visible = s.currentAntonPartyDisplayVisible(session, state)
	} else {
		visible = s.currentRaidPartyRewardDisplayMembers(session, state)
	}
	var shown []uint16
	for _, peer := range peers {
		if visible[peer.CharID] && currentAntonPhaseClearCount(state.Battle, peer.CharID) >= state.Battle.AntonRewards.Phases[state.Battle.Phase].MinimumClears {
			shown = append(shown, peer.CharID)
		}
	}
	if synced {
		if len(shown) == 0 || len(shown) > 4 {
			return fmt.Errorf("Anton reward party exceeds native four-card layout")
		}
		// 客户端收到 587 {4,0} 即自行创建 4 张未翻开背面牌（owner=-1）。
		// 仅当接收者本人普通牌已提交后才附带本队已翻开的 NOTI600 kind=1（绝不在 stage=1 提前写入队友 owner）。
		if self := state.Battle.RewardCards[state.Battle.Phase][session.selectedCharacterID]; self != nil && self.Committed {
			committedCards := currentAntonSyncedCommittedPartyCards(shown, state.Battle.RewardCards[state.Battle.Phase])
			if len(committedCards) > 0 {
				body, err := raid.BuildRewardListBody(1, committedCards)
				if err != nil {
					return err
				}
				packets = append(packets, currentAntonRewardPacket{opcode: 600, body: body})
			}
		}
		return s.sendCurrentAntonRewardPackets(session, state, packets, true)
	}
	var cards []raid.RewardDisplayCard
	for _, id := range shown {
		card := raid.RewardDisplayCard{CharacterID: id, CardType: byte(len(cards) + 1)}
		if selected := state.Battle.RewardCards[state.Battle.Phase][id]; selected != nil && selected.Committed {
			card.CardType = selected.Card
			card.Items = currentAntonPartyDisplayItems(selected.Plan)
		}
		cards = append(cards, card)
	}
	if len(cards) == 0 || len(cards) > 4 {
		return fmt.Errorf("Anton reward party exceeds native four-card layout")
	}
	for _, kind := range []byte{1, 0} {
		projection := cards
		if kind == 0 {
			projection = append([]raid.RewardDisplayCard(nil), cards...)
			for i := range projection {
				projection[i].Items = nil
			}
		}
		body, err := raid.BuildRewardListBody(kind, projection)
		if err != nil {
			return err
		}
		packets = append(packets, currentAntonRewardPacket{opcode: 600, body: body})
	}
	return s.sendCurrentAntonRewardPackets(session, state, packets, true)
}

// The configured premium choice flag belongs in NOTI600's first descriptor
// byte: 0202FB56 stores it at ItemReward+44, and 0192B190 selects the premium
// opening in all three team-raid UIs only when it equals one. The last byte
// instead hides a limit-capped item (+41); actual granted contents keep it clear.
func currentAntonPartyDisplayItems(plan currentAntonRewardPlan) []raid.RewardDisplayItem {
	var items []raid.RewardDisplayItem
	for _, reward := range plan.Rewards {
		if reward.Definition.ItemID == raidcurrency.FateItemID && plan.FateGranted != nil {
			reward.Count = *plan.FateGranted
			if reward.Count == 0 {
				continue
			}
		}
		items = append(items, raid.RewardDisplayItem{ObjectKind: plan.Choice.Flags, ItemID: reward.Definition.ItemID, Quantity: uint16(reward.Count)})
	}
	return items
}

// Holds only raidMu while reserving the immutable card/plan; no DB/transport
// runs here. The existing domain asset owner serializes concurrent claims.
func (s *Service) freezeCurrentAntonPartyCard(session *gameSession, captured runtimeRaidState, requested byte, catalog *pvfDungeonDropCatalog, roll func(int64) (int64, error)) (currentAntonRewardCard, raid.RewardCommand, error) {
	if captured.Battle == nil || requested > 3 || !s.currentRaidAuthenticated(session) || !currentAntonResultDelivered(session, captured) {
		return currentAntonRewardCard{}, raid.RewardCommand{}, raid.ErrRewardOwnership
	}
	s.raidMu.Lock()
	defer s.raidMu.Unlock()
	live := s.runtimeRaidByMemberLocked(session.selectedCharacterID)
	if live == nil || live.Battle == nil || live.Battle.InstanceID != captured.Battle.InstanceID || live.Battle.Phase != captured.Battle.Phase || live.Battle.MemberAccounts[session.selectedCharacterID] != s.accountIDForSession(session) {
		return currentAntonRewardCard{}, raid.RewardCommand{}, raid.ErrRewardOwnership
	}
	b := live.Battle
	readyForCard := b.Phase <= 1 && (b.RewardCardReady[b.Phase][session.selectedCharacterID] ||
		currentRaidSyncedAntonFlow(b.RewardFlow[b.Phase]) && !b.RewardFlow[b.Phase].PartyOpenAt.IsZero())
	if b.Phase > 1 || !readyForCard || requested > 3 {
		return currentAntonRewardCard{}, raid.RewardCommand{}, raid.ErrRewardIneligible
	}
	result, err := prepareCurrentAntonResultProjection(*live, 0)
	if err != nil || result.Failed || (result.FinalWeeklyRequired && !s.currentAntonFinalWeeklyCommittedLocked(*live)) {
		return currentAntonRewardCard{}, raid.RewardCommand{}, raid.ErrRewardIneligible
	}
	member := live.Members[runtimeRaidMemberIndex(*live, session.selectedCharacterID)]
	if flow := b.RewardFlow[b.Phase]; flow != nil {
		if currentRaidSyncedAntonFlow(flow) && flow.PartyOpenAt.IsZero() {
			return currentAntonRewardCard{}, raid.RewardCommand{}, raid.ErrRewardIneligible
		}
		found := false
		for _, owner := range flow.Recipients {
			if owner.CharacterID == member.CharID {
				member.GroupIndex, found = owner.Group, true
				break
			}
		}
		if !found {
			return currentAntonRewardCard{}, raid.RewardCommand{}, raid.ErrRewardIneligible
		}
	}
	if member.GroupIndex < 1 || member.GroupIndex > currentRaidGroupMaximum(*live) {
		return currentAntonRewardCard{}, raid.RewardCommand{}, raid.ErrRewardIneligible
	}
	clears := currentAntonPhaseClearCount(b, member.CharID)
	minimum := b.AntonRewards.Phases[b.Phase].MinimumClears
	if clears < minimum {
		return currentAntonRewardCard{}, raid.RewardCommand{}, raid.ErrRewardIneligible
	}
	if b.RewardCards[b.Phase] == nil {
		b.RewardCards[b.Phase] = map[uint16]*currentAntonRewardCard{}
	}
	card := b.RewardCards[b.Phase][member.CharID]
	if card == nil {
		used := [4]bool{}
		for id, old := range b.RewardCards[b.Phase] {
			if old != nil && currentAntonRewardCardPeer(b.RewardFlow[b.Phase], member.CharID, id, old.Group, member.GroupIndex) && old.Card < 4 {
				used[old.Card] = true
			}
		}
		chosen := requested
		if used[chosen] {
			chosen = 4
			for i, taken := range used {
				if !taken {
					chosen = byte(i)
					break
				}
			}
		}
		if chosen > 3 {
			return currentAntonRewardCard{}, raid.RewardCommand{}, raid.ErrRewardIneligible
		}
		plan, err := resolveCurrentAntonRewardPlan(catalog, b.AntonRewards.Phases[b.Phase], "party_card", result.DomainRank, roll, b.PhaseCompletedAt)
		if err != nil {
			return currentAntonRewardCard{}, raid.RewardCommand{}, err
		}
		if plan.Choice.Flags != 0 {
			return currentAntonRewardCard{}, raid.RewardCommand{}, fmt.Errorf("unsupported nonordinary party-card descriptor")
		}
		card = &currentAntonRewardCard{Card: chosen, Group: member.GroupIndex, Plan: plan}
		b.RewardCards[b.Phase][member.CharID] = card
	}
	copy := *card
	copy.Plan = cloneCurrentAntonRewardPlan(card.Plan)
	copy.RefreshListTypes = append([]byte(nil), card.RefreshListTypes...)
	command := raid.RewardCommand{AccountID: b.MemberAccounts[member.CharID], CharacterID: strconv.Itoa(int(member.CharID)), InstanceID: b.InstanceID, Mode: b.Mode, Phase: b.Phase, Kind: 1, Card: card.Card, MinimumClears: minimum, OwnedClears: clears, Fingerprint: card.Plan.Fingerprint, CompletedAt: b.PhaseCompletedAt}
	return copy, command, nil
}

func (s *Service) handleCurrentAntonRewardCard(session *gameSession, op uint16, body []byte) error {
	req, err := raid.DecodeRewardCardRequest(body)
	if err != nil {
		return s.sendRaidCommandFailure(session, op)
	}
	state, err := s.currentAntonRewardState(session)
	if err != nil {
		return s.sendRaidCommandFailure(session, op)
	}
	// No server PC-room membership is advertised/owned by this deployment.
	// The client flag alone cannot qualify an additional account asset grant.
	if req.Kind == 2 {
		return s.sendRaidCommandFailure(session, op)
	}
	if req.Kind == 0 {
		s.raidMu.Lock()
		live := s.runtimeRaidByMemberLocked(session.selectedCharacterID)
		var selected *currentAntonRewardCard
		if live != nil && live.Battle != nil && live.Battle.InstanceID == state.Battle.InstanceID && live.Battle.Phase == state.Battle.Phase {
			old := live.Battle.RewardCards[state.Battle.Phase][session.selectedCharacterID]
			if old != nil && old.Committed {
				copy := *old
				selected = &copy
			}
		}
		s.raidMu.Unlock()
		if selected == nil {
			return s.sendRaidCommandFailure(session, op)
		}
		// Actual normal PVF has no gold pool. Complete the client's gold card
		// with no item descriptors; never substitute an invented currency/item.
		display, err := raid.BuildRewardListBody(0, []raid.RewardDisplayCard{{CharacterID: session.selectedCharacterID, CardType: selected.Card}})
		if err != nil {
			return err
		}
		return s.sendCurrentAntonRewardPackets(session, state, []currentAntonRewardPacket{{opcode: 600, body: display}, {opcode: op, class: 1, body: []byte{1}}}, false)
	}
	catalog, err := s.currentAntonRewardDropCatalog()
	if err != nil {
		return s.sendRaidCommandFailure(session, op)
	}
	card, command, err := s.freezeCurrentAntonPartyCard(session, state, req.Card, catalog, secureCurrentBoosterRoll)
	if err != nil {
		return s.sendRaidCommandFailure(session, op)
	}
	repositories, ok := s.repositoryGroup()
	if !ok {
		return s.sendRaidCommandFailure(session, op)
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	result, err := grantCurrentAntonRewardPlan(ctx, repositories, catalog, card.Plan, command)
	cancel()
	if err != nil {
		s.logGameEvent(session, "game-raid-party-card-grant-deferred", "error", err)
		return s.sendRaidCommandFailure(session, op)
	}
	s.raidMu.Lock()
	live := s.runtimeRaidByMemberLocked(session.selectedCharacterID)
	var syncedSnapshot runtimeRaidState
	haveSyncedSnapshot := false
	if live != nil && live.Battle != nil && live.Battle.InstanceID == command.InstanceID && live.Battle.Phase == command.Phase {
		selected := live.Battle.RewardCards[command.Phase][session.selectedCharacterID]
		if selected != nil && selected.Plan.Fingerprint == command.Fingerprint && selected.Card == command.Card {
			now := time.Now()
			markCurrentRaidCardCommitted(selected, now, true)
			selected.Plan.FateGranted = result.Plan.FateGranted
			recordCurrentAntonRewardCardRefresh(selected, result)
			if flow := live.Battle.RewardFlow[command.Phase]; flow != nil {
				flow.PartyManual = true
				wasCommitted := !flow.PartyCommittedAt.IsZero()
				if markCurrentAntonPartyCommittedLocked(flow, now) && !wasCommitted && currentRaidSyncedAntonFlow(flow) {
					s.logInfo(currentRaidSyncStageLogMessage, "kind", currentRaidSyncStageLogKind, "stage", "party_all_committed",
						"raid_key", live.RaidKey, "instance_id", flow.InstanceID, "phase", flow.Phase, "after_open_ms", now.Sub(flow.PartyOpenAt).Milliseconds())
				}
			}
			if currentRaidSyncedAntonBattle(live.Battle) {
				syncedSnapshot = cloneRuntimeRaidState(*live)
				haveSyncedSnapshot = true
			}
		}
	}
	s.raidMu.Unlock()
	card.Plan.FateGranted = result.Plan.FateGranted
	markCurrentRaidCardCommitted(&card, time.Now(), true)
	recordCurrentAntonRewardCardRefresh(&card, result)
	items := currentAntonPartyDisplayItems(card.Plan)
	displayCards := []raid.RewardDisplayCard{{CharacterID: session.selectedCharacterID, CardType: card.Card, Items: items}}
	if haveSyncedSnapshot {
		// 已翻牌门禁放行瞬间，一次性下发本队当前全部已翻开的牌（早翻队友 + 自己刚翻的牌），
		// 此时本人客户端 100% 已在 stage=2（已过 0x01F1E870），所有牌面一次翻开且绝不被重置锁死。
		if syncedCards := s.currentAntonSyncedVisibleCommittedPartyCards(session, syncedSnapshot); len(syncedCards) > 0 {
			displayCards = syncedCards
		}
	}
	display, err := raid.BuildRewardListBody(1, displayCards)
	if err != nil {
		return err
	}
	if err := s.sendCurrentAntonRewardPackets(session, state, []currentAntonRewardPacket{{opcode: 600, body: display}, {opcode: op, class: 1, body: []byte{1}}}, false); err != nil {
		return err
	}
	// Refresh from persisted assets, also on a replay after a prior lost write.
	// The personal commit receipt prevents the following flow projection from
	// reloading the same containers again.
	if err := s.refreshCurrentAntonManualRewardEffects(session, state, card, "raid_party_card_after_commit"); err != nil {
		return err
	}
	s.notifyCurrentRaidRewardMailbox(session.selectedCharacterID, result.MailboxChanged)
	// The periodic flow projects current-squad reveals to viewers whose movie
	// is finished. Their completion predicate remains tied to their own row.
	s.logGameEvent(session, "game-raid-party-card-committed", "raid_key", state.RaidKey, "phase", command.Phase, "card", card.Card, "replayed", result.Replayed, "at", time.Now().Unix())
	if currentRaidSyncedAntonBattle(state.Battle) {
		// 立刻给同队队友推送这张已翻开的牌（不等下一秒时钟），并推进团队奖励落库。
		if haveSyncedSnapshot {
			s.queueCurrentRaidDungeonProgress(syncedSnapshot)
		}
		s.queueCurrentAntonRewardFlows()
	}
	return s.sendCurrentLukeLocalPartyCompletion(session, state)
}
