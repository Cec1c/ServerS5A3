package dnfbridge

import (
	"crypto/sha256"
	"math"
	"sort"
	"time"

	"longheng.io/server/internal/modules/dnf/raid"
)

func currentRaidBuffSpecs(b *runtimeRaidBattle) map[byte]raid.RaidBuffSpec {
	if b != nil && len(b.BuffSpecs) > 0 {
		return b.BuffSpecs
	}
	return raid.DefaultRaidBuffSpecs()
}

func currentRaidBuffStatusPacket(state runtimeRaidState) (currentRaidProjectionPacket, [32]byte, bool, error) {
	b := state.Battle
	if b == nil || b.FiendWar != nil || (b.Mode != 1 && b.Mode != 2) {
		return currentRaidProjectionPacket{}, [32]byte{}, false, nil
	}
	if b.TimedOut || len(b.ActiveBuffs) == 0 {
		body, err := raid.BuildRaidBuffStatusBody(nil)
		if err != nil {
			return currentRaidProjectionPacket{}, [32]byte{}, false, err
		}
		return currentRaidProjectionPacket{
			opcode: raid.RaidBuffStatusMsgID,
			body:   body,
		}, sha256.Sum256(body), true, nil
	}
	keys := make([]int, 0, len(b.ActiveBuffs))
	for k := range b.ActiveBuffs {
		keys = append(keys, int(k))
	}
	sort.Ints(keys)
	buckets := make([]raid.RaidBuffBucket, 0, len(keys))
	for _, k := range keys {
		entry := b.ActiveBuffs[byte(k)]
		buckets = append(buckets, raid.RaidBuffBucket{
			BuffType: byte(k),
			Entries:  []raid.RaidBuffEntry{entry},
		})
	}
	body, err := raid.BuildRaidBuffStatusBody(buckets)
	if err != nil {
		return currentRaidProjectionPacket{}, [32]byte{}, false, err
	}
	return currentRaidProjectionPacket{
		opcode: raid.RaidBuffStatusMsgID,
		body:   body,
	}, sha256.Sum256(body), true, nil
}

// handleCurrentRaidBuffSystem 处理团长释放攻坚队技能 C2S 694 (0x02b6, ENUM_CMDPACKET_RAID_BUFF_SYSTEM)，
// 校验团长身份、冷却与目标小队后更新服务端状态并向全团广播 S2C NOTI 633 (0x0279)（以及时间延长/复活币同步）。
func (s *Service) handleCurrentRaidBuffSystem(session *gameSession, typ uint16, body []byte) error {
	req, err := raid.DecodeRaidBuffSystemRequest(body)
	if err != nil {
		s.logGameEvent(session, "game-raid-buff-rejected", "op", typ, "reason", "invalid_body", "error", err)
		return nil
	}
	sourceID := selectedCharacterID(session)
	if sourceID == 0 || session == nil {
		return nil
	}
	now := time.Now()
	nowUnix := now.Unix()
	if nowUnix <= 0 || nowUnix > math.MaxUint32 {
		return nil
	}

	s.raidMu.Lock()
	state := s.runtimeRaidByMemberLocked(sourceID)
	if state == nil || !state.Started || state.Battle == nil {
		s.raidMu.Unlock()
		s.logGameEvent(session, "game-raid-buff-rejected", "op", typ, "buff_type", req.BuffType, "reason", "raid_not_started")
		return nil
	}
	b := state.Battle
	if b.FiendWar != nil || (b.Mode != 1 && b.Mode != 2) || b.TimedOut || b.PhaseCompleted {
		s.raidMu.Unlock()
		s.logGameEvent(session, "game-raid-buff-rejected", "op", typ, "buff_type", req.BuffType, "reason", "battle_inactive")
		return nil
	}
	if b.ChannelID != session.channel.ID || b.ChannelType != session.channel.Type ||
		b.MemberAccounts[sourceID] == "" || b.MemberAccounts[sourceID] != s.accountIDForSession(session) {
		s.raidMu.Unlock()
		s.logGameEvent(session, "game-raid-buff-rejected", "op", typ, "buff_type", req.BuffType, "reason", "channel_or_account_mismatch")
		return nil
	}
	if state.LeaderID != sourceID {
		s.raidMu.Unlock()
		s.logGameEvent(session, "game-raid-buff-rejected", "op", typ, "buff_type", req.BuffType, "reason", "not_leader", "leader_id", state.LeaderID, "actor_id", sourceID)
		return nil
	}
	specs := currentRaidBuffSpecs(b)
	spec, ok := specs[req.BuffType]
	if !ok {
		s.raidMu.Unlock()
		s.logGameEvent(session, "game-raid-buff-rejected", "op", typ, "buff_type", req.BuffType, "reason", "unknown_buff")
		return nil
	}
	if existing, exists := b.ActiveBuffs[req.BuffType]; exists && int64(existing.CooldownEndUnix) > nowUnix {
		s.raidMu.Unlock()
		s.logGameEvent(session, "game-raid-buff-rejected", "op", typ, "buff_type", req.BuffType, "reason", "cooldown", "cooldown_end", existing.CooldownEndUnix)
		return nil
	}

	var entryGroup uint16
	var entryCharID uint16
	var matchedRunID string

	if !spec.PartyScoped {
		entryGroup = raid.RaidBuffAllGroups
		entryCharID = 0
		if spec.Type == raid.RaidBuffIncreaseTime && spec.Value > 0 && int(b.Phase) < len(b.Configuration.PhaseLimitSeconds) {
			nextDeadline := b.Deadline.Add(time.Duration(spec.Value) * time.Second)
			if nextDeadline.Unix() > math.MaxUint32 {
				s.raidMu.Unlock()
				return nil
			}
			b.Deadline = nextDeadline
			// 保持 b.Deadline.Sub(b.EnterAfter) == PhaseLimitSeconds[b.Phase] 不变式，确保结算校验通过。
			limits := append([]uint32(nil), b.Configuration.PhaseLimitSeconds...)
			limits[b.Phase] += spec.Value
			b.Configuration.PhaseLimitSeconds = limits
		}
	} else {
		positions, posErr := currentRaidParticipationPositions(b, state.Members)
		if posErr != nil || len(positions) == 0 {
			s.raidMu.Unlock()
			s.logGameEvent(session, "game-raid-buff-rejected", "op", typ, "buff_type", req.BuffType, "reason", "no_active_dungeon_party")
			return nil
		}
		var matchedPos currentRaidParticipationPosition
		matched := false
		if req.TargetCharID != 0 {
			if pos, exists := positions[req.TargetCharID]; exists && pos.RunID != "" {
				matchedPos = pos
				entryCharID = req.TargetCharID
				matched = true
			}
		}
		if !matched && req.TargetGroup > 0 && req.TargetGroup <= 255 {
			members := append([]runtimeRaidMemberState(nil), state.Members...)
			runtimeRaidSortMembers(members)
			for _, m := range members {
				pos, exists := positions[m.CharID]
				if exists && pos.RunID != "" && pos.GroupIndex == byte(req.TargetGroup) {
					matchedPos = pos
					entryCharID = m.CharID
					matched = true
					break
				}
			}
		}
		if !matched {
			s.raidMu.Unlock()
			s.logGameEvent(session, "game-raid-buff-rejected", "op", typ, "buff_type", req.BuffType, "reason", "target_not_in_dungeon", "target_group", req.TargetGroup, "target_char", req.TargetCharID)
			return nil
		}
		matchedRunID = matchedPos.RunID
		// 若同队号存在多个独立进图局且目标局仅 1 人，将 GroupNumber 置 0 仅按 TargetCharID 精准命中该单人局，
		// 避免 DNF.exe 0x01a5919b (groupNumber == myGroupNumber && groupNumber != 0) 误给同队号另一局套上单队增益。
		runMemberCount := 0
		otherRunSharesGroup := false
		for _, pos := range positions {
			if pos.RunID == matchedRunID {
				runMemberCount++
			} else if matchedPos.GroupIndex != 0 && pos.GroupIndex == matchedPos.GroupIndex {
				otherRunSharesGroup = true
			}
		}
		if otherRunSharesGroup && runMemberCount == 1 {
			entryGroup = 0
		} else {
			entryGroup = uint16(matchedPos.GroupIndex)
		}
		if spec.Type == raid.RaidBuffIncreaseCoin && spec.Value > 0 && matchedRunID != "" && len(b.RunCoins) > 0 {
			if used := b.RunCoins[matchedRunID]; used > 0 {
				delta := min(used, spec.Value)
				b.RunCoins[matchedRunID] = used - delta
				if b.Mode == 2 && b.Phase < 2 && b.PhaseCoins[b.Phase] > 0 {
					b.PhaseCoins[b.Phase] -= min(b.PhaseCoins[b.Phase], delta)
				}
			}
		}
	}

	activeEnd := uint32(min(int64(math.MaxUint32), nowUnix+int64(spec.DurationSeconds)))
	cooldownEnd := uint32(min(int64(math.MaxUint32), nowUnix+int64(spec.CooldownSeconds)))
	if b.ActiveBuffs == nil {
		b.ActiveBuffs = map[byte]raid.RaidBuffEntry{}
	}
	b.ActiveBuffs[req.BuffType] = raid.RaidBuffEntry{
		GroupNumber:     entryGroup,
		TargetCharID:    entryCharID,
		ActiveEndUnix:   activeEnd,
		CooldownEndUnix: cooldownEnd,
	}
	b.ProgressVersion++
	snapshot := cloneRuntimeRaidState(*state)
	s.raidMu.Unlock()

	s.logGameEvent(
		session,
		"game-raid-buff-applied",
		"op", typ,
		"raid_key", snapshot.RaidKey,
		"buff_type", req.BuffType,
		"party_scoped", spec.PartyScoped,
		"entry_group", entryGroup,
		"entry_char", entryCharID,
		"run_id", matchedRunID,
		"active_end", activeEnd,
		"cooldown_end", cooldownEnd,
	)
	s.queueCurrentRaidDungeonProgress(snapshot)
	return nil
}
