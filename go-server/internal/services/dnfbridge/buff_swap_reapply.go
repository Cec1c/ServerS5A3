package dnfbridge

import (
	"context"
	"encoding/binary"
	"os"
	"strconv"
	"strings"

	"longheng.io/server/internal/modules/dnf/buffswap"
)

const buffSwapReapplyEnv = "DNFBRIDGE_BUFF_SWAP_REAPPLY"
const nativeBuffSwapSnapshotID uint16 = 1369
const currentBuffSwapSnapshotID uint16 = 1368
const currentBuffSwapRowsID uint16 = 1367
const currentBuffSwapRegistrationID uint16 = 1426

// The paired local-test profile adds explicit native group identity. The
// original six-byte client and all other deployments keep their wire format.
func buffGroupSyncEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DNFBRIDGE_BUFF_GROUP_SYNC"))) {
	case "on", "1", "true":
		return true
	}
	return false
}

// Legacy clients retain their explicit compatibility opt-in. Current clients
// use the service policy below and do not require an environment switch.
func buffSwapReapplyEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(buffSwapReapplyEnv))) {
	case "on", "1", "true":
		return true
	default:
		return false
	}
}

// Current registration is normal gameplay for the official client. Keep the
// policy in the server so Docker, the controller and direct starts all persist
// and restore the same state, even when an old deployment exports "off".
func (s *Service) buffSwapReapplyEnabled() bool {
	if s != nil && s.currentClientLoadoutOwnsBuffSwap1428() {
		return true
	}
	return buffSwapReapplyEnabled()
}

// currentClientLoadoutOwnsBuffSwap1428 reports whether op1428 is the current
// client's Buff-enhancement loadout stream. The current registration policy
// owns the native 1426/1368 producer; it must not consume the separate 1428 loadout
// record and persist it as a positional native binding. Other profiles retain
// the historical 1428/1369 native path.
//
// This predicate is deliberately limited to the inbound ownership decision.
// Under native reapply the late-boundary projection and sentinel answer remain
// suppressed until the current client's 1428 downlink semantics are proved.
func (s *Service) currentClientLoadoutOwnsBuffSwap1428() bool {
	return s != nil && strings.TrimSpace(s.options.currentClientVersion) == "official-24.9"
}

// With the existing switch enabled,1426 belongs to the proven current BUFF
// producer. Invalid lengths and fields are consumed/rejected;
// they cannot complete an FPS loading gate or create registration state.
func (s *Service) handleCurrentBuffSwap1426Command(session *gameSession, typ uint16, body []byte) (bool, error) {
	if s == nil || session == nil || typ != currentBuffSwapRegistrationID || !s.buffSwapReapplyEnabled() {
		return false, nil
	}
	return s.handleBuffSwapRegistration(session, body, true)
}

func (s *Service) handleNativeBuffSwapRegistration(session *gameSession, body []byte) (bool, error) {
	return s.handleBuffSwapRegistration(session, body, false)
}

func (s *Service) handleBuffSwapRegistration(session *gameSession, body []byte, current bool) (bool, error) {
	var group *byte
	if current && s.currentClientLoadoutOwnsBuffSwap1428() && buffGroupSyncEnabled() && len(body) == 8 && body[0] == 0xb7 {
		value := body[1]
		if value > 1 {
			return true, nil
		}
		group, body = &value, body[2:]
	}
	c, err := buffswap.Parse(body)
	if current {
		c, err = buffswap.ParseCurrent(body)
		// 现场（char 4「猫拖车」）：客户端一次登记发 8 字节体，历史上只认 6 字节，
		// 于是整条登记在长度校验处被拒（日志里 skill/slot 全 0 就是这个原因）。
		// 组同步开关打开时前 2 字节是 0xb7+组号；首字节不是 0xb7 时按后 6 字节再试。
		if err != nil && len(body) == 8 {
			if candidate, tailErr := buffswap.ParseCurrent(body[2:]); tailErr == nil {
				c, err = candidate, nil
				s.logGameEvent(session, "buff-swap-body-8byte-tail", "conn_id", session.connID, "char_id", session.selectedCharacterID)
			}
		}
		if session.selectedCharacterID == 0 || strings.TrimSpace(session.accountID) == "" {
			err = buffswap.ErrInvalid
		}
	}
	if err == nil && current {
		// 当前官方客户端在"该组尚未绑定技能树"时会把 skill 填 0，而 buffswap 把
		// skill=0 + 具体槽位视为非法（那是"取消该组"的形状）。这里按职业推导技能。
		c = s.resolveBuffSwapRegistrationSkill(session, c)
	}
	if err == nil {
		repos, ok := s.repositoryGroup()
		if !ok {
			err = errSettingsRepositoryUnavailable
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
			defer cancel()
			if current {
				if group != nil {
					err = buffswap.ApplyCurrentGroupWithWornResolver(ctx, repos, strconv.Itoa(int(session.selectedCharacterID)), s.accountIDForSession(session), *group, c, currentEXEActorEquipmentSlot)
				} else {
					err = buffswap.ApplyCurrentWithWornResolver(ctx, repos, strconv.Itoa(int(session.selectedCharacterID)), s.accountIDForSession(session), c, currentEXEActorEquipmentSlot)
				}
			} else {
				err = buffswap.Apply(ctx, repos, strconv.Itoa(int(session.selectedCharacterID)), s.accountIDForSession(session), c)
			}
		}
	}
	event := "game-buff-swap-native-recorded"
	if err != nil {
		event = "game-buff-swap-native-rejected"
	}
	wireProfile := "historical1428-1369"
	if current {
		wireProfile = buffswap.CurrentWireProfile
	}
	s.logGameEvent(session, event, "char_id", session.selectedCharacterID, "skill", c.Skill, "equipment_slot", c.Slot, "source_list", c.List, "source_slot", c.Index, "wire_profile", wireProfile, "error", err)
	if err == nil {
		if group != nil {
			return true, s.sendBuffSwapReapplyOwnedGroup(session, "registration_changed", false, false, true, group)
		}
		return true, s.sendBuffSwapReapplyForRegistration(session, "registration_changed")
	}
	if group != nil {
		// The paired native producer edits optimistically before sending.
		// A rejected write restores that exact group's authoritative state.
		return true, s.sendBuffSwapReapplyOwnedGroup(session, "registration_rejected", false, false, true, group)
	}
	return true, nil
}

// Historical8a7 noti1369 and currentbb428/82e noti1368 both consume
// skill:u16,count:u8,5-byte rows. Fixed v151 registers VA998890 for1368 at
// VA43A2732; it reads the skill then calls9985F0. Current1367 consumes
// rows only and must not receive this skill-prefixed snapshot.
func nativeBuffSwapSnapshotBody(state buffswap.State) []byte {
	body := make([]byte, 3+5*buffswap.SlotCount)
	binary.LittleEndian.PutUint16(body, state.Skill)
	body[2] = buffswap.SlotCount
	for slot := byte(0); slot < buffswap.SlotCount; slot++ {
		i := 3 + 5*int(slot)
		body[i+1], body[i+2] = slot, 44
		if state.WireProfile == buffswap.CurrentWireProfile {
			body[i+2] = 45
		}
		binary.LittleEndian.PutUint16(body[i+3:], 0xffff)
		if b, ok := state.Slots[slot]; ok {
			body[i], body[i+2] = 1, b.List
			binary.LittleEndian.PutUint16(body[i+3:], b.Index)
		}
	}
	return body
}

func (s *Service) sendBuffSwapReapply(session *gameSession, source string) error {
	return s.sendBuffSwapReapplyOwned(session, source, false, false, false)
}

// Explicit 1426 registration is one of the two interactive Buff boundaries for
// which a bounded diagnostic is useful when packet logging is disabled.
func (s *Service) sendBuffSwapReapplyForRegistration(session *gameSession, source string) error {
	return s.sendBuffSwapReapplyOwned(session, source, false, false, true)
}

// Equipment movement does not create a native registration. When this owner
// has never been stored, leave the separate current-client loadout alone.
// Explicitly cleared or unresolved stored registrations still publish their
// empty snapshot, as do login and character-switch boundaries.
func (s *Service) sendBuffSwapReapplyAfterCommittedWear(session *gameSession, source string) error {
	return s.sendBuffSwapReapplyOwned(session, source, s.currentClientLoadoutOwnsBuffSwap1428(), false, true)
}

// Non-appearance equipment commits do not rebuild the actor. Replaying an
// identical registered projection still makes 1368/1369 reset the native Buff
// manager, so an unrelated wear would visibly disturb the registration. Only
// suppress this path when the resolved wire state is byte-identical; a moved
// registered instance changes its list/index and is still sent. Actor
// appearance rebuilds keep the unconditional committed-wear replay.
func (s *Service) sendBuffSwapReapplyAfterNonAppearanceWear(session *gameSession, source string) error {
	current := s.currentClientLoadoutOwnsBuffSwap1428()
	return s.sendBuffSwapReapplyOwned(session, source, current, current, true)
}

// Every 1368/1369 producer, including explicit registration and clear, passes
// through this function. The replay cache is therefore updated by direct sends
// as well; only a successful socket write is recorded.
func (s *Service) sendBuffSwapReapplyOwned(session *gameSession, source string, skipUnregistered, skipUnchanged, diagnostics bool) error {
	if s != nil && s.currentClientLoadoutOwnsBuffSwap1428() && buffGroupSyncEnabled() {
		for group := byte(0); group < 2; group++ {
			if err := s.sendBuffSwapReapplyOwnedGroup(session, source, skipUnregistered, false, diagnostics, &group); err != nil {
				return err
			}
		}
		return nil
	}
	return s.sendBuffSwapReapplyOwnedGroup(session, source, skipUnregistered, skipUnchanged, diagnostics, nil)
}

func (s *Service) sendBuffSwapReapplyOwnedGroup(session *gameSession, source string, skipUnregistered, skipUnchanged, diagnostics bool, group *byte) error {
	if s == nil || session == nil {
		return nil
	}
	if !s.buffSwapReapplyEnabled() {
		if diagnostics {
			s.logBuffSwapDiagnostic(session, "skipped", "reapply_disabled", source, buffOwnedSendIdentity{}, 0, nil, 0, buffswap.State{}, 0)
		}
		return nil
	}
	identity, current := s.captureBuffOwnedSendIdentity(session)
	if !current {
		if diagnostics {
			s.logBuffSwapDiagnostic(session, "skipped", "owner_identity_unavailable", source, identity, 0, nil, 0, buffswap.State{}, 0)
		}
		return nil
	}
	if identity.sharedFallback {
		s.warnSharedAccountFallback(session)
	}
	repos, ok := s.repositoryGroup()
	if !ok {
		if diagnostics {
			s.logBuffSwapDiagnostic(session, "skipped", "repository_unavailable", source, identity, 0, nil, 0, buffswap.State{}, 0)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	characterID := strconv.Itoa(int(identity.character))
	var projection buffswap.OwnedProjection
	var err error
	if group != nil {
		projection, err = buffswap.LoadResolvedOwnedGroup(ctx, repos, characterID, identity.accountID, *group)
	} else {
		projection, err = buffswap.LoadResolvedOwnedMigratingCurrentInstances(ctx, repos, characterID, identity.accountID)
	}
	if err == nil {
		if skipUnregistered && !projection.Found {
			s.logGameEvent(session, "game-buff-swap-native-reapply-skipped", "source", source, "reason", "current_native_registration_absent")
			if diagnostics {
				s.logBuffSwapDiagnostic(session, "skipped", "registration_absent", source, identity, 0, nil, 0, projection.State, projection.Omitted)
			}
			return nil
		}
		state, omitted := currentBuffOwnedWireState(projection), projection.Omitted
		if !s.buffOwnedSendIdentityCurrent(identity) {
			s.logGameEvent(session, "game-buff-swap-native-reapply-skipped", "source", source, "reason", "stale_owner_generation")
			if diagnostics {
				s.logBuffSwapDiagnostic(session, "skipped", "stale_owner_generation", source, identity, 0, nil, 0, state, omitted)
			}
			return nil
		}
		{
			body := nativeBuffSwapSnapshotBody(state)
			snapshotID := nativeBuffSwapSnapshotID
			if state.WireProfile == buffswap.CurrentWireProfile {
				snapshotID = currentBuffSwapSnapshotID
			}
			unchanged := s.buffReplayUnchanged(session, identity, snapshotID, body)
			wireID, wireBody := snapshotID, body
			if snapshotID == currentBuffSwapSnapshotID && skipUnregistered && s.buffReplaySkillCurrent(session, identity, state.Skill) {
				wireID, wireBody = currentBuffSwapRowsID, body[2:]
			}
			if group != nil {
				wireID = currentBuffSwapRowsID
				wireBody = append([]byte{0xfe, *group, byte(state.Skill), byte(state.Skill >> 8)}, body[2:]...)
			}
			if skipUnchanged && unchanged {
				s.logGameEvent(session, "game-buff-swap-native-reapply-skipped", "source", source, "reason", "unchanged_projection_after_unrelated_wear", "msg_id", snapshotID)
				if diagnostics {
					s.logBuffSwapDiagnostic(session, "skipped", "unchanged_projection", source, identity, wireID, body, len(wireBody), state, omitted)
				}
				return nil
			}
			// v153 registers 1367 directly to 9985F0. It resolves current item
			// objects and replaces registration rows without 1368's 997210
			// manager reset. v154 execution confirms both entries still invoke
			// 9980A0(actor,0xF1). Rebuilds must refresh these pointers even if
			// their list/index bytes did not change. Legacy explicit registration
			// and login retain the full snapshot. Paired group envelopes restore
			// their selection directly without the manager reset or toggle.
			if err := s.sendGameUpperRawClass(session, wireID, wireBody, 0); err != nil {
				if diagnostics {
					s.logBuffSwapDiagnostic(session, "failed", "socket_write_failed", source, identity, wireID, body, len(wireBody), state, omitted)
				}
				return err
			}
			// Cache the canonical logical state after either successful wire
			// form. A failed row update must remain eligible for retry.
			if group == nil {
				s.rememberBuffReplay(session, identity, snapshotID, body)
			}
			s.logGameEvent(session, "game-buff-swap-native-reapply-sent", "source", source, "skill", state.Skill, "rows", len(state.Slots), "omitted", omitted, "msg_id", wireID, "classification", 0, "body_len", len(wireBody))
			if diagnostics {
				s.logBuffSwapDiagnostic(session, "sent", "wire_write_succeeded", source, identity, wireID, body, len(wireBody), state, omitted)
			}
		}
	}
	if err != nil {
		s.logGameEvent(session, "game-buff-swap-native-reapply-skipped", "source", source, "error", err)
		if diagnostics {
			s.logBuffSwapDiagnostic(session, "failed", buffSwapProjectionFailureReason(err), source, identity, 0, nil, 0, buffswap.State{}, 0)
		}
	}
	return nil
}

// buffSkillByJobEnv 按职业指定 buff 登记技能，格式 "14=40,11=84"。
// 仅用于客户端把技能填 0 的推导；未配置时行为与改动前完全一致。
const buffSkillByJobEnv = "DNFBRIDGE_BUFF_SKILL_BY_JOB"

// parseBuffSkillByJob 解析 DNFBRIDGE_BUFF_SKILL_BY_JOB。
func parseBuffSkillByJob(raw string) map[int64]uint16 {
	result := map[int64]uint16{}
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		parts := strings.SplitN(pair, "=", 2)
		if len(parts) != 2 {
			continue
		}
		job, errJob := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
		skill, errSkill := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 16)
		if errJob != nil || errSkill != nil || skill == 0 {
			continue
		}
		result[job] = uint16(skill)
	}
	return result
}

// currentBuffRegistrationJob 读取角色职业；失败返回 -1。
func (s *Service) currentBuffRegistrationJob(session *gameSession) int64 {
	if s == nil || session == nil {
		return -1
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.Character == nil {
		return -1
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	character, found, err := repos.Character.Load(ctx, strconv.Itoa(int(session.selectedCharacterID)))
	if err != nil || !found {
		return -1
	}
	job, err := strconv.ParseInt(strings.TrimSpace(character.Job), 10, 64)
	if err != nil {
		return -1
	}
	return job
}

// resolveBuffSwapRegistrationSkill 在 skill=0 且携带具体绑定槽位时推导技能。
//
// 现场（角色 4「猫托车」job 14，89 级，已学 buff 技能）：客户端发来的登记命令
// 全部 skill=0，`applyCurrentGroupRegistration` 会以 ErrInvalid 拒绝
// （71 次全拒），因此该角色的 buff_swap_native 从未落库，每次选角都是空登记。
//
// 推导顺序：
//  1. DNFBRIDGE_BUFF_SKILL_BY_JOB 里该职业的配置；
//  2. 该角色已持久化的登记技能（有过历史登记时）；
//  3. 都拿不到 → 保持 0，下游照旧拒绝（行为不变，日志可查）。
func (s *Service) resolveBuffSwapRegistrationSkill(session *gameSession, c buffswap.Command) buffswap.Command {
	if c.Skill != 0 || c.Slot >= buffswap.SlotCount {
		return c
	}
	job := s.currentBuffRegistrationJob(session)
	if byJob := parseBuffSkillByJob(os.Getenv(buffSkillByJobEnv)); job >= 0 {
		if skill, ok := byJob[job]; ok && skill > 0 {
			c.Skill = skill
			s.logGameEvent(session, "buff-swap-skill-derived",
				"source", "env_by_job", "job", job, "skill", skill)
			return c
		}
	}
	if repos, ok := s.repositoryGroup(); ok {
		ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
		defer cancel()
		state, found, err := buffswap.Load(ctx, repos, strconv.Itoa(int(session.selectedCharacterID)), s.accountIDForSession(session))
		if err == nil && found && state.Skill > 0 {
			c.Skill = state.Skill
			s.logGameEvent(session, "buff-swap-skill-derived",
				"source", "persisted_state", "job", job, "skill", state.Skill)
			return c
		}
	}
	s.logGameEvent(session, "buff-swap-skill-underivable",
		"job", job, "slot", c.Slot, "list", c.List, "index", c.Index,
		"hint", "set DNFBRIDGE_BUFF_SKILL_BY_JOB=<job>=<skill>")
	return c
}
