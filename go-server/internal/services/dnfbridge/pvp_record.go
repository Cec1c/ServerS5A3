package dnfbridge

import (
	"context"
	"encoding/binary"
	"math"

	dnfpvp "longheng.io/server/internal/modules/dnf/pvp"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// handleCurrentPVPRecord serves the native Fair/PVP2Record.xui query (375).
// The client only enables loss/draw controls when the full-detail byte is 1.
func (s *Service) handleCurrentPVPRecord(session *gameSession, body []byte) error {
	if session == nil || session.selectedCharacterID == 0 || len(body) != 8 {
		return nil
	}
	targetID, self, view, slot := binary.LittleEndian.Uint16(body), body[2], body[3], binary.LittleEndian.Uint32(body[4:])
	if targetID == 0 || self > 1 || view < 2 || view > 5 || (slot > 2 && slot != math.MaxUint32) ||
		(self == 1) != (targetID == session.selectedCharacterID) {
		return s.sendGameUpperFailure(session, 375, 1)
	}
	targetSession := session
	if targetID != session.selectedCharacterID {
		if s.onlinePlayers == nil || !s.onlinePlayers.PeerInSameArea(session.selectedCharacterID, targetID) {
			return s.sendGameUpperFailure(session, 375, 1)
		}
		var online bool
		targetSession, online = s.onlineGameSession(targetID)
		if !online {
			return s.sendGameUpperFailure(session, 375, 1)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	loadedID, _, character, found := s.characterForEnter(ctx, targetSession, targetID)
	if !found || loadedID != targetID || targetSession.selectedCharacterID != targetID || character.AccountID != targetSession.accountID {
		return s.sendGameUpperFailure(session, 375, 1)
	}
	response := buildCurrentPVPRecord(targetID, view, character)
	s.logGameEvent(session, "game-pvp-record-sent", "target_id", targetID, "view", view,
		"wins", statU32(character, dnfpvp.WinsKey, 0), "losses", statU32(character, dnfpvp.LossesKey, 0))
	return s.sendGameUpperSuccess(session, 375, response)
}

// sub_3449C40 reads this 62-byte body after the success byte. UI control5110
// is the current-season 1:1 record; previous seasons have no saved history.
func buildCurrentPVPRecord(targetID uint16, view byte, character dnfrepo.CharacterRecord) []byte {
	var wins, losses, draws, streak, maximum uint32
	var grade byte
	var recent [3]byte
	if view == 5 {
		wins, losses, draws = statU32(character, dnfpvp.WinsKey, 0), statU32(character, dnfpvp.LossesKey, 0), statU32(character, dnfpvp.DrawsKey, 0)
		streak = statU32(character, "pvp_win_streak", 0)
		maximum = max(streak, statU32(character, dnfpvp.MaxWinStreakKey, 0))
		grade = byte(min(statU32(character, dnfpvp.GradeKey, 0), 255))
		for results, i := statU32(character, dnfpvp.RecentResultsKey, 0), 0; i < 10; results, i = results>>2, i+1 {
			if outcome := results & 3; outcome != 0 {
				recent[outcome-1]++
			}
		}
	}
	var w packetWriter
	w.writeUint16(targetID)
	w.writeByte(view)
	w.writeByte(1)           // full detail enables losses and draws
	w.writeByte(grade)       // state+88, rank icon via sub_26943B0
	w.writeByte(0)           // state+92, previous team-mode grade
	w.writeUint32(wins)      // state+4, 1:1 wins
	w.writeUint32(0)         // state+16, team-mode wins
	w.writeBytes(recent[:])  // state+40/44/48
	w.writeUint32(streak)    // state+52
	w.writeUint32(0)         // state+60
	w.writeUint32(0)         // state+64
	w.writeUint32(maximum)   // state+56
	w.writeUint32(losses)    // state+8
	w.writeUint32(draws)     // state+12
	for i := 0; i < 5; i++ { // state+20/24/28/32/36, unrecorded modes
		w.writeUint32(0)
	}
	w.writeByte(0) // no fabricated per-opponent history
	return w.bytes()
}

// handleCurrentPVPIntegrateRecord 处理原生 op374 (0x176, CmdPacketIntegrateMatchPVPScore)。
// 客户端 UI 0x264 打开后自动发送 2 字节 u16 targetID，收包处理器 0x037401C0 期待 0x01 + 68 字节排位战绩。
func (s *Service) handleCurrentPVPIntegrateRecord(session *gameSession, body []byte) error {
	if session == nil || session.selectedCharacterID == 0 || len(body) < 2 {
		return nil
	}
	targetID := binary.LittleEndian.Uint16(body[:2])
	if targetID == 0 {
		return s.sendGameUpperFailure(session, 374, 1)
	}
	targetSession := session
	if targetID != session.selectedCharacterID {
		if s.onlinePlayers == nil || !s.onlinePlayers.PeerInSameArea(session.selectedCharacterID, targetID) {
			return s.sendGameUpperFailure(session, 374, 1)
		}
		var online bool
		targetSession, online = s.onlineGameSession(targetID)
		if !online {
			return s.sendGameUpperFailure(session, 374, 1)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	loadedID, _, character, found := s.characterForEnter(ctx, targetSession, targetID)
	if !found || loadedID != targetID || targetSession.selectedCharacterID != targetID || character.AccountID != targetSession.accountID {
		return s.sendGameUpperFailure(session, 374, 1)
	}
	response := buildCurrentPVPIntegrateRecord(targetID, character)
	return s.sendGameUpperSuccess(session, 374, response)
}

// buildCurrentPVPIntegrateRecord 编码 DNF.exe 0x037401C0 期望的精确 68 字节：
// u16 targetID + 13*u32(1v1/车轮战/2v2/3v3 胜负平+扩展) + u32 + u32 + u16 + u32。
func buildCurrentPVPIntegrateRecord(targetID uint16, character dnfrepo.CharacterRecord) []byte {
	wins := statU32(character, dnfpvp.WinsKey, 0)
	losses := statU32(character, dnfpvp.LossesKey, 0)
	draws := statU32(character, dnfpvp.DrawsKey, 0)
	totalWins := statU32(character, "pvp_total_match_wins", 0)
	totalLosses := statU32(character, "pvp_total_match_losses", 0)
	totalDraws := statU32(character, "pvp_total_match_draws", 0)
	rp := statU32(character, dnfpvp.RankPointKey, 0)
	maxRP := max(rp, statU32(character, dnfpvp.MaxRankKey, 0))
	streak := statU32(character, "pvp_win_streak", 0)
	maxStreak := max(streak, statU32(character, dnfpvp.MaxWinStreakKey, 0))
	colWins := statU32(character, colosseumWinsKey, 0)

	var w packetWriter
	w.writeUint16(targetID)
	// 1v1 胜/负/平 -> [ebp-0x50, -0x4c, -0x48] (UI 0x4F4D/E/F)
	w.writeUint32(wins)
	w.writeUint32(losses)
	w.writeUint32(draws)
	// 车轮战 胜/负/平 -> [ebp-0x2c, -0x28, -0x24] (UI 0x4FB1/2/3)
	w.writeUint32(totalWins)
	w.writeUint32(totalLosses)
	w.writeUint32(totalDraws)
	// 2v2 胜/负/平 -> [ebp-0x44, -0x40, -0x3c] (UI 0x5015/6/7)
	w.writeUint32(0)
	w.writeUint32(0)
	w.writeUint32(0)
	// 3v3 胜/负/平 -> [ebp-0x38, -0x34, -0x30] (UI 0x5079/A/B)
	w.writeUint32(0)
	w.writeUint32(0)
	w.writeUint32(0)
	// [ebp-0x20]
	w.writeUint32(maxRP)
	// 0x01E09560 (UI 0x50DD/DE/DF): [ebp-0x18] u32, [ebp-0x14] u32, [ebp-0x10] u16
	w.writeUint32(rp)
	w.writeUint32(maxStreak)
	w.writeUint16(uint16(min(colWins, math.MaxUint16)))
	// [ebp-0x1c]
	w.writeUint32(streak)
	return w.bytes()
}
