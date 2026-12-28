package dnfbridge

import (
	"crypto/sha256"
	"sort"
	"time"

	"longheng.io/server/internal/modules/dnf/raid"
)

const currentRaidMonsterHpBroadcastInterval = 500 * time.Millisecond

// currentRaidPartyStatusRows 为安徒恩（Mode=1）和卢克（Mode=2）非超时团本构造
// S2C NOTI 634 (0x027a) 的小队列表，供攻坚队状况表（含简易战况表）显示各进图小队编号、成员与当前局复活币消耗。
//
// 仅输出当前实际在副本内的参与局（positions），并按 (RunID, GroupIndex) 拆分（与 NOTI 584 一一对应）：
// 1. 多个小队（即使同属 GroupIndex=1 的单人局或不同普通队伍）同时进图时，每局独立成行，避免在简易战况表折叠成 1 队；
// 2. 小队返回城镇退出 positions 后立即从 NOTI 634 移除，避免简易战况表（0x0188eb81）残留空白队号条。
func currentRaidPartyStatusRows(state runtimeRaidState, positions map[uint16]currentRaidParticipationPosition) []raid.PartyStatusRow {
	b := state.Battle
	if b == nil || b.FiendWar != nil || b.TimedOut || (b.Mode != 1 && b.Mode != 2) || len(positions) == 0 {
		return nil
	}
	members := append([]runtimeRaidMemberState(nil), state.Members...)
	runtimeRaidSortMembers(members)

	type runRowKey struct {
		GroupIndex byte
		RunID      string
		Unassigned uint16
	}
	grouped := make(map[runRowKey][]uint16, len(positions))
	for _, member := range members {
		if member.CharID == 0 {
			continue
		}
		pos, inDungeon := positions[member.CharID]
		if !inDungeon || pos.RunID == "" {
			continue
		}
		key := runRowKey{GroupIndex: pos.GroupIndex, RunID: pos.RunID}
		if pos.GroupIndex == 0 {
			key.Unassigned = member.CharID
		}
		grouped[key] = append(grouped[key], member.CharID)
	}
	if len(grouped) == 0 {
		return nil
	}

	keys := make([]runRowKey, 0, len(grouped))
	for key := range grouped {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, c := keys[i], keys[j]
		aAssigned, cAssigned := a.GroupIndex != 0, c.GroupIndex != 0
		if aAssigned != cAssigned {
			return aAssigned
		}
		if a.GroupIndex != c.GroupIndex {
			return a.GroupIndex < c.GroupIndex
		}
		if grouped[a][0] != grouped[c][0] {
			return grouped[a][0] < grouped[c][0]
		}
		if a.RunID != c.RunID {
			return a.RunID < c.RunID
		}
		return a.Unassigned < c.Unassigned
	})

	rows := make([]raid.PartyStatusRow, 0, len(keys))
	for _, key := range keys {
		ids := grouped[key]
		usedCoins := uint32(0)
		if len(b.RunCoins) > 0 {
			usedCoins = b.RunCoins[key.RunID]
		}
		roomStage := int32(-1)
		var monsterHPs []uint32
		if st, ok := b.RunMonsterStatus[key.RunID]; ok {
			roomStage = st.RoomStage
			monsterHPs = st.MonsterHPs
		}
		rows = append(rows, raid.PartyStatusRow{
			GroupNumber:   uint16(key.GroupIndex),
			MemberCharIDs: ids,
			UsedCoinCount: usedCoins,
			RoomStage:     roomStage,
			MonsterHPs:    monsterHPs,
		})
	}
	return rows
}

// handleCurrentRaidMonsterHp 处理客户端在安徒恩/卢克副本内上报的精英怪/领主血量百分比
// C2S 695 (0x02b7, ENUM_CMDPACKET_RAID_MONSTER_HP)，按 RunID 归档去重后通过 S2C NOTI 634 (0x027a)
// 实时广播给全团，驱动攻坚队状况表（含简易战况表）实时刷新精英怪血条。
func (s *Service) handleCurrentRaidMonsterHp(session *gameSession, typ uint16, body []byte) error {
	report, err := raid.DecodeMonsterStatusReport(body)
	if err != nil {
		s.logGameEvent(session, "game-raid-monster-hp-rejected", "op", typ, "reason", "invalid_body", "error", err)
		return nil
	}
	sourceID := selectedCharacterID(session)
	if sourceID == 0 || session == nil {
		return nil
	}

	s.raidMu.Lock()
	state := s.runtimeRaidByMemberLocked(sourceID)
	if state == nil || !state.Started || state.Battle == nil {
		s.raidMu.Unlock()
		return nil
	}
	b := state.Battle
	if b.FiendWar != nil || (b.Mode != 1 && b.Mode != 2) || b.TimedOut || b.PhaseCompleted {
		s.raidMu.Unlock()
		return nil
	}
	if b.ChannelID != session.channel.ID || b.ChannelType != session.channel.Type ||
		b.MemberAccounts[sourceID] == "" || b.MemberAccounts[sourceID] != s.accountIDForSession(session) {
		s.raidMu.Unlock()
		return nil
	}
	activeRun, inDungeon := b.Participation[sourceID]
	if !inDungeon || activeRun.RunID == "" {
		s.raidMu.Unlock()
		return nil
	}
	prev, hadPrev := b.RunMonsterStatus[activeRun.RunID]
	if hadPrev && prev.Equal(report) {
		s.raidMu.Unlock()
		return nil
	}
	if b.RunMonsterStatus == nil {
		b.RunMonsterStatus = map[string]raid.MonsterStatusReport{}
	}
	b.RunMonsterStatus[activeRun.RunID] = report.Clone()
	now := time.Now()
	immediate := !hadPrev || prev.RoomStage != report.RoomStage || len(prev.MonsterHPs) != len(report.MonsterHPs)
	if !immediate {
		for _, hp := range report.MonsterHPs {
			if hp == 0 {
				immediate = true
				break
			}
		}
	}
	if !immediate && b.RunMonsterBroadcastAt != nil {
		if last := b.RunMonsterBroadcastAt[activeRun.RunID]; !last.IsZero() && now.Sub(last) < currentRaidMonsterHpBroadcastInterval {
			s.raidMu.Unlock()
			return nil
		}
	}
	if b.RunMonsterBroadcastAt == nil {
		b.RunMonsterBroadcastAt = map[string]time.Time{}
	}
	b.RunMonsterBroadcastAt[activeRun.RunID] = now
	b.ProgressVersion++
	snapshot := cloneRuntimeRaidState(*state)
	s.raidMu.Unlock()

	s.queueCurrentRaidDungeonProgress(snapshot)
	return nil
}

func currentRaidPartyStatusPacket(state runtimeRaidState, positions map[uint16]currentRaidParticipationPosition) (currentRaidProjectionPacket, [32]byte, bool, error) {
	b := state.Battle
	if b == nil || b.FiendWar != nil || (b.Mode != 1 && b.Mode != 2) {
		return currentRaidProjectionPacket{}, [32]byte{}, false, nil
	}
	rows := currentRaidPartyStatusRows(state, positions)
	body, err := raid.BuildPartyStatusBody(rows)
	if err != nil {
		return currentRaidProjectionPacket{}, [32]byte{}, false, err
	}
	return currentRaidProjectionPacket{
		opcode: raid.RaidPartyStatusMsgID,
		body:   body,
	}, sha256.Sum256(body), true, nil
}
