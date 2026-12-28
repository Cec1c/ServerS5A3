package dnfbridge

import (
	"context"
	"encoding/binary"
	"fmt"
	"strconv"
	"time"

	dnfpvp "longheng.io/server/internal/modules/dnf/pvp"
)

// handleCurrentPVPApcStart 处理客户端 op1268 (CmdPacketApcPVPStart)。
// 90CN 客户端 0x01307A7C 在新号/低 RP 匹配触发 APC 对战时先建房 op50(specialBattleMode=2 -> battleMode=9)
// 或直接发送 op1268，并等待 class=1 成功包 [1]（0x01302080）以关闭匹配窗口并正式进入 APC 对决。
func (s *Service) handleCurrentPVPApcStart(session *gameSession, body []byte) error {
	if session == nil || session.selectedCharacterID == 0 || !isPVPChannel(session.channel) {
		return nil
	}
	s.pvpMu.Lock()
	defer s.pvpMu.Unlock()
	s.cancelCurrentPVPMatchingLocked(session)
	room := session.pvpRoom
	if room == nil {
		// 兼容客户端未先建房而直接发 op1268 的变体：就地挂一个单人 APC 房间
		member, err := s.loadCurrentPVPMember(session)
		if err != nil {
			s.logGameEvent(session, "game-pvp-apc-start-member-error", "error", err)
			return s.sendGameUpperFailure(session, 1268, 1)
		}
		if s.pvpRooms == nil {
			s.pvpRooms = make(map[uint16]*currentPVPRoom)
		}
		var roomID uint16
		for id := uint16(1); id < 0x8000; id++ {
			if s.pvpRooms[id] == nil {
				roomID = id
				break
			}
		}
		if roomID == 0 {
			return s.sendGameUpperFailure(session, 1268, 1)
		}
		room = &currentPVPRoom{
			id:         roomID,
			channelID:  session.channel.ID,
			battleMode: 9,
			request: currentPVPMakeRoomRequest{
				roomNameType:      5,
				mapIndex:          s.resolveCurrentPVPRoomMapIndexLocked(0),
				specialBattleMode: 2,
			},
		}
		room.members[0] = member
		room.seatState[0] = 1
		room.ready[0] = 1
		s.pvpRooms[roomID] = room
		session.pvpRoom = room
	}
	if !room.isAPC() && !room.isPractice() {
		return s.sendGameUpperFailure(session, 1268, 1)
	}
	room.started = true
	room.match = &currentPVPMatch{
		winner:    0xff,
		startedAt: s.gameplayNow(),
	}
	s.logGameEvent(session, "game-pvp-apc-start", "room_id", room.id, "body_len", len(body))
	return s.sendGameUpperSuccess(session, 1268, nil)
}

// handleCurrentPVPApcResult 处理客户端 op1269 (ApcPVPDie) 与 op1270 (ApcPVPTimeOut)。
// 客户端 0x01302110 写入 8 字节：u8 outcomeFlag, u8 apcHPPercent, u8 playerHPPercent, u8 timeFlag, u32 apcIndex。
func (s *Service) handleCurrentPVPApcResult(session *gameSession, opcode uint16, body []byte) error {
	if session == nil || session.selectedCharacterID == 0 || !isPVPChannel(session.channel) {
		return nil
	}
	if len(body) < 8 {
		return nil
	}
	outcomeFlag := body[0]
	apcHP := body[1]
	playerHP := body[2]
	apcIndex := binary.LittleEndian.Uint32(body[4:8])

	s.pvpMu.Lock()
	defer s.pvpMu.Unlock()
	room := session.pvpRoom
	if room == nil || !room.isAPC() {
		return nil
	}
	if room.match == nil {
		room.match = &currentPVPMatch{winner: 0xff, startedAt: s.gameplayNow()}
	}
	if room.match.resultSent {
		return nil
	}
	seat := room.seatFor(session)
	if seat < 0 || room.members[seat] == nil {
		return nil
	}
	member := room.members[seat]

	won := false
	draw := false
	if playerHP > apcHP {
		won = true
	} else if playerHP == apcHP {
		if opcode == 1269 && outcomeFlag == 1 && apcHP == 0 {
			won = true
		} else {
			draw = true
		}
	}
	winnerSeat := byte(0xff)
	if won {
		winnerSeat = byte(seat)
		room.match.kills[seat] = 1
	} else if !draw {
		winnerSeat = 1
	}
	room.match.winner = winnerSeat
	room.match.settlementPending = true
	room.match.completedAt = s.gameplayNow()
	if room.match.completedAt.Before(room.match.startedAt) {
		room.match.completedAt = room.match.startedAt
	}

	// 按排位热身/APC 对战结算经验、RP、胜负与任务进度
	if catalog, err := s.loadPVPDailyCatalog(); err == nil {
		if repos, ok := s.repositoryGroup(); ok {
			ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
			colosseumActive := false
			beforeCert := int64(0)
			if ch, found, loadErr := repos.Character.Load(ctx, strconv.Itoa(int(member.characterID))); loadErr == nil && found && ch.Stats != nil {
				colosseumActive = ch.Stats[colosseumActiveKey] != 0
				beforeCert = ch.Stats[dnfpvp.CertificationKey]
			}
			state, compErr := dnfpvp.Complete(ctx, repos, catalog, session.accountID, strconv.Itoa(int(member.characterID)), dnfpvp.Match{
				SyncGrade:     s.syncCurrentPVPRank,
				Key:           fmt.Sprintf("pvp-apc:%d:%d:%p", room.id, room.match.startedAt.UnixNano(), room.match),
				StartedAt:     room.match.startedAt,
				CompletedAt:   room.match.completedAt,
				Won:           won,
				Draw:          draw,
				Manual:        false,
				Colosseum:     colosseumActive,
				OpponentJob:   0,
				OpponentRP:    900,
				OpponentRated: true,
			})
			cancel()
			if compErr == nil {
				room.match.settled[seat] = &state
				member.currencySlot2 = statU32(state.Character, dnfpvp.EmblemsKey, 0)
				afterCert := state.Character.Stats[dnfpvp.CertificationKey]
				afterRP := state.Character.Stats[dnfpvp.RankPointKey]
				s.grantCurrentPVPWarmupRewards(session, catalog, beforeCert, afterCert, afterRP)
				if colosseumActive {
					s.advanceCurrentPVPColosseumAfterMatch(session, won, draw)
				}
			} else {
				s.logGameEvent(session, "game-pvp-apc-settle-error", "error", compErr)
			}
		}
	}

	if err := s.publishCurrentPVPResults(room); err != nil {
		s.logGameEvent(session, "game-pvp-apc-publish-error", "error", err)
	}
	room.match.resultSent = true
	match := room.match
	_ = s.ensureGameplayTimeQueue().ScheduleAfter(currentPVPResultTimerName(room, match), 15*time.Second, func(time.Time) {
		s.pvpMu.Lock()
		defer s.pvpMu.Unlock()
		if s.pvpRooms[room.id] == room && room.match == match && room.started {
			s.finishCurrentPVPResultLocked(room)
		}
	})
	s.logGameEvent(session, "game-pvp-apc-result", "opcode", opcode, "room_id", room.id,
		"apc_index", apcIndex, "player_hp", playerHP, "apc_hp", apcHP, "won", won, "draw", draw)
	return nil
}

// handleCurrentPVPMissionArcadeMode 处理客户端 op879 (CmdPacketPVPMissionArcadeMode)。
// 0x013026E3 仅发送 1 字节 u8 missionFlag，无须回包。
func (s *Service) handleCurrentPVPMissionArcadeMode(session *gameSession, body []byte) error {
	if session == nil || session.selectedCharacterID == 0 || len(body) != 1 {
		return nil
	}
	s.logGameEvent(session, "game-pvp-mission-arcade-mode", "flag", body[0])
	return nil
}
