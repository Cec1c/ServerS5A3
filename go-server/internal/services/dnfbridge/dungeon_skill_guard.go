package dnfbridge

import (
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/skillcmd"
)

// op260 uses 19 for a restricted area and 1 for a locked second page.
const currentChangeAnotherSkillTreeAreaBlockedCode byte = 19

// Snapshot the same runtime as sessionInDungeon, without holding dungeon.mu
// while logging or writing the reply. A town dojo has no dungeon runtime.
func sessionActiveDungeonID(session *gameSession) (int64, bool) {
	session.dungeon.mu.Lock()
	defer session.dungeon.mu.Unlock()
	current := session.dungeon.runtime
	session.dungeon.inDungeon.Store(current != nil)
	if current == nil {
		return 0, false
	}
	return current.Dungeon.ID, true
}

// Switching trees, resetting or refunding rebuilds the client's skill objects
// and clears their cooldowns. Reject the entire request before loading rules.
func (s *Service) rejectCurrentDungeonSkillMutation(session *gameSession, typ uint16, body []byte) (bool, error) {
	if s == nil || session == nil {
		return false, nil
	}
	op := dnfenum.CmdPacket(typ)
	switch op {
	case dnfenum.CmdPacketChangeAnotherSkillTree, dnfenum.CmdPacketSkillInit, dnfenum.CmdPacketBuySkill:
	default:
		return false, nil
	}
	id, active := sessionActiveDungeonID(session)
	if !active {
		return false, nil
	}
	code := byte(1)
	switch op {
	case dnfenum.CmdPacketChangeAnotherSkillTree:
		code = currentChangeAnotherSkillTreeAreaBlockedCode
	case dnfenum.CmdPacketBuySkill:
		req, err := skillcmd.DecodeBuySkillRequest(body)
		if err == nil && !buySkillRequestHasRefund(req) {
			return false, nil
		}
	}
	s.logPacketEvent("game-dungeon-skill-mutation-blocked",
		"conn_id", session.connID, "account_id", s.accountIDForSession(session),
		"selected_character_id", session.selectedCharacterID, "type", typ,
		"dungeon_id", id, "reason", "in_dungeon", "code", code)
	return true, s.sendGameUpperFailure(session, typ, code)
}

func buySkillRequestHasRefund(req skillcmd.BuySkillRequest) bool {
	for _, entry := range req.Entries {
		if entry.SignedDelta() < 0 {
			return true
		}
	}
	return false
}
