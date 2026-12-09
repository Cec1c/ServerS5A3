package dnfbridge

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/inventory"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
)

// 强化直播（UPGRADE ROOM 家族）在 dnfbridge 侧的唯一归属点。
//
// 依据当前客户端 DNF.exe（24.9.12.0）反汇编确认的完整原生协议：
//
// C2S 请求 / C1 ACK（注册入口 0x20e7df0..0x20e7eb2）：
//   - 576 (0x240) CREATE_UPGRADE_ROOM:       C2S u16 posX, u16 posY; C1 u8 ok (+u8 err)
//   - 577 (0x241) DESTROY_UPGRADE_ROOM:      C2S empty;              C1 u8 ok (+u8 err)
//   - 578 (0x242) JOIN_SPECTATOR:            C2S u16 roomID, u16 masterKey; C1 u8 ok (+u8 err)
//   - 579 (0x243) LEAVE_SPECTATOR:           C2S empty;              C1 u8 ok
//   - 580 (0x244) GIVE_ITEM_INFO:            C2S u8 count, count*(u32 id, u32 cnt); C1 u8 ok (+u8 err)
//   - 588 (0x24c) PUT_UP_ITEM:               C2S u32 itemID, u16 inventorySlot; C1 u8 ok (+u8 err)
//   - 589 (0x24d) UPGRADE_START:             C2S empty;              C1 u8 ok (+u8 err)
//   - 590 (0x24e) UPGRADE_CANCEL:            C2S empty;              C1 u8 ok (+u8 err)
//   - 591 (0x24f) MASTER_MESSAGE:            C2S DSTR msg;           C1 u8 ok (+u8 err)
//
// S2C C0 通知（注册入口 0x20e7eb7..0x20e7fdd）：
//   - 511 (0x1ff) UPGRADE_ROOM_INFO:         u16 roomID, u8 state, u16 masterKey, DSTR msg, u16 specCnt, specCnt*u16
//   - 512 (0x200) UPGRADE_RESULT:            u16 roomID, u8 result(0=succ,1=fail,2=destroy), u32 itemID, u8 newLevel
//   - 516 (0x204) DONATE_ITEM_LIST:          u16 roomID, u8 count, count*(u32 itemID, u32 amount)
//   - 518 (0x206) PUT_UP_ITEM_NOTIFY:        u16 roomID, u16 masterKey, u32 itemID, u8 level
//   - 519 (0x207) UPGRADE_START_NOTIFY:      empty (启动强化直播进度条动画，结束后客户端发 op22)
//   - 520 (0x208) UPGRADE_CANCEL_NOTIFY:     empty (复位进度条并提示取消)
//   - 521 (0x209) ROOM_LIST_INFO:            u16 count, count*(u16 roomID, u16 masterKey, u8 town, u8 area, u16 x, u16 y, u8 state, u32 itemID, u8 level)
//   - 522 (0x20a) JOIN_SPECTATOR_NOTIFY:     u16 spectatorKey
//   - 523 (0x20b) LEAVE_SPECTATOR_NOTIFY:    u16 spectatorKey
//   - 524 (0x20c) CREATE_ROOM_NOTIFY:        u16 roomID, u16 masterKey, u8 town, u8 area, u16 posX, u16 posY
//   - 525 (0x20d) DESTROY_ROOM_NOTIFY:       u16 roomID, u16 masterKey
//   - 526 (0x20e) MASTER_MESSAGE_NOTIFY:     DSTR msg
const upgradeRoomReplyModeEnv = "DNFBRIDGE_UPGRADE_ROOM_REPLY"

const (
	// upgradeRoomReplyReferenceDrop 默认档（关闭）：只记日志，不回包；避免未配套 74B RX 补丁的原版客户端行为异常。
	upgradeRoomReplyReferenceDrop = "reference_drop"
	// upgradeRoomReplyNative 可选原生档：完整原生强化直播协议（需显式设 DNFBRIDGE_UPGRADE_ROOM_REPLY=native 并配套客户端 74B RX 放行补丁）。
	upgradeRoomReplyNative = "native"
	// upgradeRoomReplyEchoFailure 实验回退档：回单字节 0x04 失败 ACK。
	upgradeRoomReplyEchoFailure = "echo_failure"
)

const (
	currentUpgradeRoomFailureCode byte = 0x04

	upgradeRoomNotiRoomInfo       uint16 = 511 // 0x1ff
	upgradeRoomNotiUpgradeResult  uint16 = 512 // 0x200
	upgradeRoomNotiDonateItemList uint16 = 516 // 0x204
	upgradeRoomNotiPutUpItem      uint16 = 518 // 0x206
	upgradeRoomNotiUpgradeStart   uint16 = 519 // 0x207
	upgradeRoomNotiUpgradeCancel  uint16 = 520 // 0x208
	upgradeRoomNotiRoomList       uint16 = 521 // 0x209
	upgradeRoomNotiJoinSpectator  uint16 = 522 // 0x20a
	upgradeRoomNotiLeaveSpectator uint16 = 523 // 0x20b
	upgradeRoomNotiCreateRoom     uint16 = 524 // 0x20c
	upgradeRoomNotiDestroyRoom    uint16 = 525 // 0x20d
	upgradeRoomNotiMasterMessage  uint16 = 526 // 0x20e

	upgradeRoomMaxSpectators = 20
	upgradeRoomMaxMessageLen = 256
)

type upgradeRoomState struct {
	RoomID        uint16
	MasterCharID  uint16
	MasterSession *gameSession
	ChannelID     int
	TownID        byte
	AreaID        byte
	PosX          uint16
	PosY          uint16
	State         byte
	PutUpItemID   uint32
	PutUpLevel    byte
	HasPutUpItem  bool
	MasterMessage []byte // raw bytes matching client codepage (DSTR payload)
	Spectators    map[uint16]*gameSession
}

type upgradeRoomRegistry struct {
	nextRoomID  uint16
	byRoomID    map[uint16]*upgradeRoomState
	byMaster    map[uint16]uint16 // masterCharID -> roomID
	bySpectator map[uint16]uint16 // spectatorCharID -> roomID
}

func (s *Service) ensureUpgradeRoomRegistryLocked() *upgradeRoomRegistry {
	if s.upgradeRooms == nil {
		s.upgradeRooms = &upgradeRoomRegistry{
			nextRoomID:  1,
			byRoomID:    make(map[uint16]*upgradeRoomState),
			byMaster:    make(map[uint16]uint16),
			bySpectator: make(map[uint16]uint16),
		}
	}
	return s.upgradeRooms
}

func (reg *upgradeRoomRegistry) allocateRoomIDLocked() uint16 {
	for i := 0; i < 65535; i++ {
		id := reg.nextRoomID
		reg.nextRoomID++
		if reg.nextRoomID == 0 {
			reg.nextRoomID = 1
		}
		if id != 0 {
			if _, used := reg.byRoomID[id]; !used {
				return id
			}
		}
	}
	return 1
}

// upgradeRoomFamilyCommands 是 ENUM_CMDPACKET_*_UPGRADE_ROOM 全族（dnfenum/cmdpacket.go:584-599）。
var upgradeRoomFamilyCommands = []dnfenum.CmdPacket{
	dnfenum.CmdPacketCreateUpgradeRoom,
	dnfenum.CmdPacketDestroyUpgradeRoom,
	dnfenum.CmdPacketJoinSpectatorUpgradeRoom,
	dnfenum.CmdPacketLeaveSpectatorUpgradeRoom,
	dnfenum.CmdPacketUpgradeRoomGiveItemInfo,
	dnfenum.CmdPacketUpgradeRoomPutUpItem,
	dnfenum.CmdPacketUpgradeRoomUpgradeStart,
	dnfenum.CmdPacketUpgradeRoomUpgradeCancel,
	dnfenum.CmdPacketUpgradeRoomMasterMessage,
}

func isUpgradeRoomCommand(typ uint16) bool {
	for _, opcode := range upgradeRoomFamilyCommands {
		if uint16(opcode) == typ {
			return true
		}
	}
	return false
}

// upgradeRoomReplyMode 返回 `DNFBRIDGE_UPGRADE_ROOM_REPLY` 的归一化取值；未配置时默认关闭（reference_drop）。
func (s *Service) upgradeRoomReplyMode() string {
	if s == nil || s.options.upgradeRoomReplyMode == "" {
		return upgradeRoomReplyReferenceDrop
	}
	return s.options.upgradeRoomReplyMode
}

// handleUpgradeRoomCommand 是 576 家族的唯一入口；返回 handled=true 表示
// 这条命令已经由本函数具名处理（调用方不要再落到 unhandled 桶）。
func (s *Service) handleUpgradeRoomCommand(session *gameSession, typ uint16, body []byte) (bool, error) {
	if s == nil || session == nil {
		return false, nil
	}
	if !isUpgradeRoomCommand(typ) {
		return false, nil
	}
	reply := s.upgradeRoomReplyMode()
	s.logPacketEvent("game-upgrade-room-command-observed",
		"conn_id", session.connID,
		"channel_id", session.channel.ID,
		"char_id", session.selectedCharacterID,
		"type", typ,
		"runtime_cmd_name", runtimeCmdPacketName(byte(dnfenum.GameCmdCommand), typ),
		"body_len", len(body),
		"body_hex", hex.EncodeToString(body),
		"reply", reply,
		"feature", "reinforce_broadcast_upgrade_room")

	switch reply {
	case upgradeRoomReplyReferenceDrop:
		return true, nil
	case upgradeRoomReplyEchoFailure:
		ack := []byte{currentUpgradeRoomFailureCode}
		if err := s.sendGameUpperRawClass(session, typ, ack, dnfproto.DefaultChannelClassification); err != nil {
			return true, err
		}
		return true, nil
	}

	switch dnfenum.CmdPacket(typ) {
	case dnfenum.CmdPacketCreateUpgradeRoom:
		return true, s.handleUpgradeRoomCreate(session, body)
	case dnfenum.CmdPacketDestroyUpgradeRoom:
		return true, s.handleUpgradeRoomDestroy(session)
	case dnfenum.CmdPacketJoinSpectatorUpgradeRoom:
		return true, s.handleUpgradeRoomJoinSpectator(session, body)
	case dnfenum.CmdPacketLeaveSpectatorUpgradeRoom:
		return true, s.handleUpgradeRoomLeaveSpectator(session)
	case dnfenum.CmdPacketUpgradeRoomGiveItemInfo:
		return true, s.handleUpgradeRoomGiveItemInfo(session, body)
	case dnfenum.CmdPacketUpgradeRoomPutUpItem:
		return true, s.handleUpgradeRoomPutUpItem(session, body)
	case dnfenum.CmdPacketUpgradeRoomUpgradeStart:
		return true, s.handleUpgradeRoomUpgradeStart(session)
	case dnfenum.CmdPacketUpgradeRoomUpgradeCancel:
		return true, s.handleUpgradeRoomUpgradeCancel(session)
	case dnfenum.CmdPacketUpgradeRoomMasterMessage:
		return true, s.handleUpgradeRoomMasterMessage(session, body)
	default:
		return true, nil
	}
}

func (s *Service) resolveUpgradeRoomTownLocation(session *gameSession) (channelID int, townID, areaID byte, posX, posY uint16) {
	channelID = currentTownPresenceChannelID(session)
	if s.onlinePlayers != nil && session != nil && session.selectedCharacterID != 0 {
		if info, ok := s.onlinePlayers.PlayerForCharacter(session.selectedCharacterID); ok {
			return info.ChannelID, info.TownID, info.AreaID, info.PositionX, info.PositionY
		}
	}
	return channelID, 0, 0, 0, 0
}

func (s *Service) upgradeRoomAreaRecipients(channelID int, townID, areaID byte, extra ...*gameSession) []*gameSession {
	seen := make(map[*gameSession]struct{}, 8)
	var out []*gameSession
	add := func(sess *gameSession) {
		if sess == nil || sess.conn == nil {
			return
		}
		if _, ok := seen[sess]; ok {
			return
		}
		seen[sess] = struct{}{}
		out = append(out, sess)
	}
	for _, sess := range extra {
		add(sess)
	}
	if s.onlinePlayers != nil {
		for _, peer := range s.onlinePlayers.GetAreaPlayers(townID, areaID, channelID) {
			add(peer.Session)
		}
	}
	return out
}

func (s *Service) upgradeRoomMemberRecipientsLocked(room *upgradeRoomState) []*gameSession {
	if room == nil {
		return nil
	}
	out := make([]*gameSession, 0, 1+len(room.Spectators))
	if room.MasterSession != nil && room.MasterSession.conn != nil {
		out = append(out, room.MasterSession)
	}
	ids := make([]uint16, 0, len(room.Spectators))
	for cid := range room.Spectators {
		ids = append(ids, cid)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, cid := range ids {
		if sess := room.Spectators[cid]; sess != nil && sess.conn != nil {
			out = append(out, sess)
		}
	}
	return out
}

func (s *Service) sendUpgradeRoomClass0ToSessions(sessions []*gameSession, msgID uint16, body []byte) {
	for _, sess := range sessions {
		if sess == nil || sess.conn == nil {
			continue
		}
		_ = s.sendGameUpperRawClass(sess, msgID, body, 0)
	}
}

func buildUpgradeRoomCreateNotifyBody(room *upgradeRoomState) []byte {
	buf := make([]byte, 10)
	binary.LittleEndian.PutUint16(buf[0:2], room.RoomID)
	binary.LittleEndian.PutUint16(buf[2:4], room.MasterCharID)
	buf[4] = room.TownID
	buf[5] = room.AreaID
	binary.LittleEndian.PutUint16(buf[6:8], room.PosX)
	binary.LittleEndian.PutUint16(buf[8:10], room.PosY)
	return buf
}

func buildUpgradeRoomInfoNotifyBody(room *upgradeRoomState) []byte {
	specIDs := make([]uint16, 0, len(room.Spectators))
	for cid := range room.Spectators {
		specIDs = append(specIDs, cid)
	}
	sort.Slice(specIDs, func(i, j int) bool { return specIDs[i] < specIDs[j] })

	buf := make([]byte, 0, 11+len(room.MasterMessage)+len(specIDs)*2)
	buf = binary.LittleEndian.AppendUint16(buf, room.RoomID)
	buf = append(buf, room.State)
	buf = binary.LittleEndian.AppendUint16(buf, room.MasterCharID)
	buf = binary.LittleEndian.AppendUint32(buf, uint32(len(room.MasterMessage)))
	buf = append(buf, room.MasterMessage...)
	buf = binary.LittleEndian.AppendUint16(buf, uint16(len(specIDs)))
	for _, cid := range specIDs {
		buf = binary.LittleEndian.AppendUint16(buf, cid)
	}
	return buf
}

func buildUpgradeRoomDonateItemListBody(roomID uint16) []byte {
	buf := make([]byte, 3)
	binary.LittleEndian.PutUint16(buf[0:2], roomID)
	buf[2] = 0
	return buf
}

func buildUpgradeRoomPutUpItemNotifyBody(room *upgradeRoomState) []byte {
	buf := make([]byte, 9)
	binary.LittleEndian.PutUint16(buf[0:2], room.RoomID)
	binary.LittleEndian.PutUint16(buf[2:4], room.MasterCharID)
	binary.LittleEndian.PutUint32(buf[4:8], room.PutUpItemID)
	buf[8] = room.PutUpLevel
	return buf
}

func buildUpgradeRoomUpgradeResultNotifyBody(roomID uint16, resultType byte, itemID uint32, newLevel byte) []byte {
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint16(buf[0:2], roomID)
	buf[2] = resultType
	binary.LittleEndian.PutUint32(buf[3:7], itemID)
	buf[7] = newLevel
	return buf
}

func buildUpgradeRoomDestroyNotifyBody(roomID, masterCharID uint16) []byte {
	buf := make([]byte, 4)
	binary.LittleEndian.PutUint16(buf[0:2], roomID)
	binary.LittleEndian.PutUint16(buf[2:4], masterCharID)
	return buf
}

func buildUpgradeRoomSpectatorNotifyBody(spectatorCharID uint16) []byte {
	buf := make([]byte, 2)
	binary.LittleEndian.PutUint16(buf[0:2], spectatorCharID)
	return buf
}

func buildUpgradeRoomMasterMessageNotifyBody(msg []byte) []byte {
	buf := make([]byte, 4+len(msg))
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(msg)))
	copy(buf[4:], msg)
	return buf
}

func buildUpgradeRoomListNotifyBody(rooms []*upgradeRoomState) []byte {
	buf := make([]byte, 0, 2+len(rooms)*16)
	buf = binary.LittleEndian.AppendUint16(buf, uint16(len(rooms)))
	for _, r := range rooms {
		buf = binary.LittleEndian.AppendUint16(buf, r.RoomID)
		buf = binary.LittleEndian.AppendUint16(buf, r.MasterCharID)
		buf = append(buf, r.TownID, r.AreaID)
		buf = binary.LittleEndian.AppendUint16(buf, r.PosX)
		buf = binary.LittleEndian.AppendUint16(buf, r.PosY)
		buf = append(buf, r.State)
		buf = binary.LittleEndian.AppendUint32(buf, r.PutUpItemID)
		buf = append(buf, r.PutUpLevel)
	}
	return buf
}

func (s *Service) handleUpgradeRoomCreate(session *gameSession, body []byte) error {
	charID := session.selectedCharacterID
	if charID == 0 {
		return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketCreateUpgradeRoom), []byte{0, 4}, dnfproto.DefaultChannelClassification)
	}
	channelID, townID, areaID, posX, posY := s.resolveUpgradeRoomTownLocation(session)
	if len(body) >= 4 {
		posX = binary.LittleEndian.Uint16(body[0:2])
		posY = binary.LittleEndian.Uint16(body[2:4])
	}

	s.upgradeRoomMu.Lock()
	reg := s.ensureUpgradeRoomRegistryLocked()
	// If player was spectating another room, detach first cleanly.
	var detachedSpectatorRoom *upgradeRoomState
	var detachedSpectatorRecipients []*gameSession
	if specRoomID, watching := reg.bySpectator[charID]; watching {
		delete(reg.bySpectator, charID)
		if specRoom := reg.byRoomID[specRoomID]; specRoom != nil {
			delete(specRoom.Spectators, charID)
			detachedSpectatorRoom = specRoom
			detachedSpectatorRecipients = s.upgradeRoomMemberRecipientsLocked(specRoom)
		}
	}
	// If player already owns a room (e.g. re-clicking after stale client state),
	// cleanly replace it so clicking Kiri -> 强化直播 always opens the room.
	var oldRoomDestroyBody []byte
	var oldRoomRecipients []*gameSession
	if oldRoomID, exists := reg.byMaster[charID]; exists {
		if oldRoom := reg.byRoomID[oldRoomID]; oldRoom != nil {
			oldRoomDestroyBody = buildUpgradeRoomDestroyNotifyBody(oldRoom.RoomID, oldRoom.MasterCharID)
			oldRoomRecipients = s.upgradeRoomAreaRecipients(oldRoom.ChannelID, oldRoom.TownID, oldRoom.AreaID, s.upgradeRoomMemberRecipientsLocked(oldRoom)...)
			for specID := range oldRoom.Spectators {
				delete(reg.bySpectator, specID)
			}
			delete(reg.byRoomID, oldRoomID)
		}
		delete(reg.byMaster, charID)
	}

	room := &upgradeRoomState{
		RoomID:        reg.allocateRoomIDLocked(),
		MasterCharID:  charID,
		MasterSession: session,
		ChannelID:     channelID,
		TownID:        townID,
		AreaID:        areaID,
		PosX:          posX,
		PosY:          posY,
		State:         0,
		Spectators:    make(map[uint16]*gameSession),
	}
	reg.byRoomID[room.RoomID] = room
	reg.byMaster[charID] = room.RoomID

	createNotifyBody := buildUpgradeRoomCreateNotifyBody(room)
	roomInfoBody := buildUpgradeRoomInfoNotifyBody(room)
	donateListBody := buildUpgradeRoomDonateItemListBody(room.RoomID)
	areaRecipients := s.upgradeRoomAreaRecipients(channelID, townID, areaID, session)
	s.upgradeRoomMu.Unlock()

	if detachedSpectatorRoom != nil {
		s.sendUpgradeRoomClass0ToSessions(detachedSpectatorRecipients, upgradeRoomNotiLeaveSpectator, buildUpgradeRoomSpectatorNotifyBody(charID))
	}
	if len(oldRoomDestroyBody) > 0 {
		s.sendUpgradeRoomClass0ToSessions(oldRoomRecipients, upgradeRoomNotiDestroyRoom, oldRoomDestroyBody)
	}

	// 1. C1 576 ACK: sets client isMaster = 1.
	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketCreateUpgradeRoom), []byte{1}, dnfproto.DefaultChannelClassification); err != nil {
		return err
	}
	// 2. C0 524 CREATE_ROOM_NOTIFY: registers booth & room entry on master and same-area town peers.
	s.sendUpgradeRoomClass0ToSessions(areaRecipients, upgradeRoomNotiCreateRoom, createNotifyBody)
	// 3. C0 511 ROOM_INFO: opens native Upgrade Room window (0x28) on master.
	if err := s.sendGameUpperRawClass(session, upgradeRoomNotiRoomInfo, roomInfoBody, 0); err != nil {
		return err
	}
	// 4. C0 516 DONATE_ITEM_LIST: initializes empty support-item list on master.
	_ = s.sendGameUpperRawClass(session, upgradeRoomNotiDonateItemList, donateListBody, 0)

	s.logPacketEvent("game-upgrade-room-created",
		"conn_id", session.connID,
		"char_id", charID,
		"room_id", room.RoomID,
		"town_id", townID,
		"area_id", areaID,
		"pos_x", posX,
		"pos_y", posY,
		"area_recipients", len(areaRecipients))
	return nil
}

func (s *Service) handleUpgradeRoomDestroy(session *gameSession) error {
	charID := session.selectedCharacterID
	s.upgradeRoomMu.Lock()
	reg := s.ensureUpgradeRoomRegistryLocked()
	roomID, ok := reg.byMaster[charID]
	if !ok {
		s.upgradeRoomMu.Unlock()
		return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketDestroyUpgradeRoom), []byte{0, 3}, dnfproto.DefaultChannelClassification)
	}
	room := reg.byRoomID[roomID]
	delete(reg.byMaster, charID)
	delete(reg.byRoomID, roomID)
	var destroyBody []byte
	var recipients []*gameSession
	if room != nil {
		for specID := range room.Spectators {
			delete(reg.bySpectator, specID)
		}
		destroyBody = buildUpgradeRoomDestroyNotifyBody(room.RoomID, room.MasterCharID)
		recipients = s.upgradeRoomAreaRecipients(room.ChannelID, room.TownID, room.AreaID, s.upgradeRoomMemberRecipientsLocked(room)...)
	}
	s.upgradeRoomMu.Unlock()

	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketDestroyUpgradeRoom), []byte{1}, dnfproto.DefaultChannelClassification); err != nil {
		return err
	}
	if len(destroyBody) > 0 {
		s.sendUpgradeRoomClass0ToSessions(recipients, upgradeRoomNotiDestroyRoom, destroyBody)
	}
	return nil
}

func (s *Service) handleUpgradeRoomJoinSpectator(session *gameSession, body []byte) error {
	charID := session.selectedCharacterID
	if charID == 0 || len(body) < 4 {
		return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketJoinSpectatorUpgradeRoom), []byte{0, 4}, dnfproto.DefaultChannelClassification)
	}
	roomID := binary.LittleEndian.Uint16(body[0:2])
	masterKey := binary.LittleEndian.Uint16(body[2:4])

	s.upgradeRoomMu.Lock()
	reg := s.ensureUpgradeRoomRegistryLocked()
	room := reg.byRoomID[roomID]
	if room == nil && masterKey != 0 {
		if id, ok := reg.byMaster[masterKey]; ok {
			room = reg.byRoomID[id]
		}
	}
	if room == nil || (masterKey != 0 && room.MasterCharID != masterKey) {
		s.upgradeRoomMu.Unlock()
		return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketJoinSpectatorUpgradeRoom), []byte{0, 4}, dnfproto.DefaultChannelClassification)
	}
	if room.MasterCharID == charID {
		s.upgradeRoomMu.Unlock()
		return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketJoinSpectatorUpgradeRoom), []byte{0, 4}, dnfproto.DefaultChannelClassification)
	}
	if _, already := room.Spectators[charID]; !already && len(room.Spectators) >= upgradeRoomMaxSpectators {
		s.upgradeRoomMu.Unlock()
		return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketJoinSpectatorUpgradeRoom), []byte{0, 5}, dnfproto.DefaultChannelClassification)
	}
	// Detach from any previous room being watched.
	if prevID, prevWatching := reg.bySpectator[charID]; prevWatching && prevID != room.RoomID {
		if prevRoom := reg.byRoomID[prevID]; prevRoom != nil {
			delete(prevRoom.Spectators, charID)
		}
	}
	room.Spectators[charID] = session
	reg.bySpectator[charID] = room.RoomID

	roomInfoBody := buildUpgradeRoomInfoNotifyBody(room)
	donateListBody := buildUpgradeRoomDonateItemListBody(room.RoomID)
	var putUpBody []byte
	if room.HasPutUpItem {
		putUpBody = buildUpgradeRoomPutUpItemNotifyBody(room)
	}
	members := s.upgradeRoomMemberRecipientsLocked(room)
	s.upgradeRoomMu.Unlock()

	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketJoinSpectatorUpgradeRoom), []byte{1}, dnfproto.DefaultChannelClassification); err != nil {
		return err
	}
	if err := s.sendGameUpperRawClass(session, upgradeRoomNotiRoomInfo, roomInfoBody, 0); err != nil {
		return err
	}
	_ = s.sendGameUpperRawClass(session, upgradeRoomNotiDonateItemList, donateListBody, 0)
	if len(putUpBody) > 0 {
		_ = s.sendGameUpperRawClass(session, upgradeRoomNotiPutUpItem, putUpBody, 0)
	}
	s.sendUpgradeRoomClass0ToSessions(members, upgradeRoomNotiJoinSpectator, buildUpgradeRoomSpectatorNotifyBody(charID))
	return nil
}

func (s *Service) handleUpgradeRoomLeaveSpectator(session *gameSession) error {
	charID := session.selectedCharacterID
	s.upgradeRoomMu.Lock()
	reg := s.ensureUpgradeRoomRegistryLocked()
	roomID, watching := reg.bySpectator[charID]
	var members []*gameSession
	if watching {
		delete(reg.bySpectator, charID)
		if room := reg.byRoomID[roomID]; room != nil {
			delete(room.Spectators, charID)
			members = s.upgradeRoomMemberRecipientsLocked(room)
		}
	}
	s.upgradeRoomMu.Unlock()

	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketLeaveSpectatorUpgradeRoom), []byte{1}, dnfproto.DefaultChannelClassification); err != nil {
		return err
	}
	if len(members) > 0 {
		s.sendUpgradeRoomClass0ToSessions(members, upgradeRoomNotiLeaveSpectator, buildUpgradeRoomSpectatorNotifyBody(charID))
	}
	return nil
}

func (s *Service) handleUpgradeRoomGiveItemInfo(session *gameSession, body []byte) error {
	// 观众赠礼功能涉及跨角色经济转移，当前返回原生错误码 3 保持资产安全，不卡界面。
	return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUpgradeRoomGiveItemInfo), []byte{0, 3}, dnfproto.DefaultChannelClassification)
}

func (s *Service) resolveUpgradeRoomPutUpLevel(charID uint16, itemID uint32, slot uint16) byte {
	if s == nil || charID == 0 || itemID == 0 || itemID == ^uint32(0) {
		return 0
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.Inventory == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	record, found, err := repos.Inventory.Load(ctx, strconv.FormatUint(uint64(charID), 10))
	if err != nil || !found || record.Slots == nil {
		return 0
	}
	stack, exists := record.Slots[fmt.Sprintf("0:%d", slot)]
	if !exists || stack.ItemID != int64(itemID) {
		return 0
	}
	return inventory.UpgradeLevelOfStack(stack)
}

func (s *Service) handleUpgradeRoomPutUpItem(session *gameSession, body []byte) error {
	charID := session.selectedCharacterID
	if charID == 0 || len(body) < 6 {
		return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUpgradeRoomPutUpItem), []byte{0, 3}, dnfproto.DefaultChannelClassification)
	}
	itemID := binary.LittleEndian.Uint32(body[0:4])
	slot := binary.LittleEndian.Uint16(body[4:6])
	// C2S 588 的后两字节是背包槽位索引（DNF.exe 0x012034b3: [edi+8]），不是强化等级；
	// 招牌与房间状态通知 (C0/518) 需要的是该槽位装备当前的真实强化等级。
	level := s.resolveUpgradeRoomPutUpLevel(charID, itemID, slot)
	clearedItem := itemID == 0 || itemID == ^uint32(0)

	s.upgradeRoomMu.Lock()
	reg := s.ensureUpgradeRoomRegistryLocked()
	roomID, ok := reg.byMaster[charID]
	if !ok {
		s.upgradeRoomMu.Unlock()
		return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUpgradeRoomPutUpItem), []byte{0, 3}, dnfproto.DefaultChannelClassification)
	}
	room := reg.byRoomID[roomID]
	if room == nil {
		s.upgradeRoomMu.Unlock()
		return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUpgradeRoomPutUpItem), []byte{0, 3}, dnfproto.DefaultChannelClassification)
	}
	room.PutUpItemID = itemID
	if clearedItem {
		room.PutUpLevel = 0
		room.HasPutUpItem = false
		room.State = 0
	} else {
		room.PutUpLevel = level
		room.HasPutUpItem = true
		room.State = 1
	}
	putUpBody := buildUpgradeRoomPutUpItemNotifyBody(room)
	recipients := s.upgradeRoomAreaRecipients(room.ChannelID, room.TownID, room.AreaID, s.upgradeRoomMemberRecipientsLocked(room)...)
	s.upgradeRoomMu.Unlock()

	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUpgradeRoomPutUpItem), []byte{1}, dnfproto.DefaultChannelClassification); err != nil {
		return err
	}
	s.sendUpgradeRoomClass0ToSessions(recipients, upgradeRoomNotiPutUpItem, putUpBody)
	s.logPacketEvent("game-upgrade-room-put-up-item",
		"conn_id", session.connID,
		"char_id", charID,
		"room_id", roomID,
		"item_id", itemID,
		"slot", slot,
		"resolved_level", level,
		"cleared", clearedItem)
	return nil
}

func (s *Service) handleUpgradeRoomUpgradeStart(session *gameSession) error {
	charID := session.selectedCharacterID
	s.upgradeRoomMu.Lock()
	reg := s.ensureUpgradeRoomRegistryLocked()
	roomID, ok := reg.byMaster[charID]
	if !ok || reg.byRoomID[roomID] == nil {
		s.upgradeRoomMu.Unlock()
		return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUpgradeRoomUpgradeStart), []byte{0, 3}, dnfproto.DefaultChannelClassification)
	}
	room := reg.byRoomID[roomID]
	room.State = 2
	members := s.upgradeRoomMemberRecipientsLocked(room)
	s.upgradeRoomMu.Unlock()

	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUpgradeRoomUpgradeStart), []byte{1}, dnfproto.DefaultChannelClassification); err != nil {
		return err
	}
	s.sendUpgradeRoomClass0ToSessions(members, upgradeRoomNotiUpgradeStart, nil)
	return nil
}

func (s *Service) handleUpgradeRoomUpgradeCancel(session *gameSession) error {
	charID := session.selectedCharacterID
	s.upgradeRoomMu.Lock()
	reg := s.ensureUpgradeRoomRegistryLocked()
	roomID, ok := reg.byMaster[charID]
	if !ok || reg.byRoomID[roomID] == nil {
		s.upgradeRoomMu.Unlock()
		return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUpgradeRoomUpgradeCancel), []byte{0, 3}, dnfproto.DefaultChannelClassification)
	}
	room := reg.byRoomID[roomID]
	room.State = 0
	members := s.upgradeRoomMemberRecipientsLocked(room)
	s.upgradeRoomMu.Unlock()

	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUpgradeRoomUpgradeCancel), []byte{1}, dnfproto.DefaultChannelClassification); err != nil {
		return err
	}
	s.sendUpgradeRoomClass0ToSessions(members, upgradeRoomNotiUpgradeCancel, nil)
	return nil
}

func (s *Service) handleUpgradeRoomMasterMessage(session *gameSession, body []byte) error {
	charID := session.selectedCharacterID
	var msg []byte
	if len(body) >= 4 {
		n := int(binary.LittleEndian.Uint32(body[0:4]))
		if n >= 0 && 4+n <= len(body) {
			if n > upgradeRoomMaxMessageLen {
				n = upgradeRoomMaxMessageLen
			}
			msg = append([]byte(nil), body[4:4+n]...)
		}
	}

	s.upgradeRoomMu.Lock()
	reg := s.ensureUpgradeRoomRegistryLocked()
	roomID, ok := reg.byMaster[charID]
	if !ok || reg.byRoomID[roomID] == nil {
		s.upgradeRoomMu.Unlock()
		return s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUpgradeRoomMasterMessage), []byte{0, 3}, dnfproto.DefaultChannelClassification)
	}
	room := reg.byRoomID[roomID]
	room.MasterMessage = append([]byte(nil), msg...)
	members := s.upgradeRoomMemberRecipientsLocked(room)
	s.upgradeRoomMu.Unlock()

	if err := s.sendGameUpperRawClass(session, uint16(dnfenum.CmdPacketUpgradeRoomMasterMessage), []byte{1}, dnfproto.DefaultChannelClassification); err != nil {
		return err
	}
	s.sendUpgradeRoomClass0ToSessions(members, upgradeRoomNotiMasterMessage, buildUpgradeRoomMasterMessageNotifyBody(msg))
	return nil
}

// notifyUpgradeRoomUpgradeResult 在 op22 (CmdPacketUpgradeItem) 提交成功后调用：
// 若当前角色正在开强化直播，向同区域玩家（含房主及观众）广播 C0/512 直播结果。
func (s *Service) notifyUpgradeRoomUpgradeResult(session *gameSession, outcome *alignedcmd.EquipmentUpgradeOutcome) {
	if s == nil || session == nil || outcome == nil || session.selectedCharacterID == 0 {
		return
	}
	if s.upgradeRoomReplyMode() != upgradeRoomReplyNative {
		return
	}
	charID := session.selectedCharacterID
	s.upgradeRoomMu.Lock()
	if s.upgradeRooms == nil {
		s.upgradeRoomMu.Unlock()
		return
	}
	roomID, ok := s.upgradeRooms.byMaster[charID]
	if !ok {
		s.upgradeRoomMu.Unlock()
		return
	}
	room := s.upgradeRooms.byRoomID[roomID]
	if room == nil {
		s.upgradeRoomMu.Unlock()
		return
	}
	var resultType byte
	switch {
	case outcome.Succeeded:
		resultType = 0
		room.PutUpItemID = outcome.ItemID
		room.PutUpLevel = outcome.NewLevel
		room.HasPutUpItem = true
	case outcome.Destroyed:
		resultType = 2
		room.PutUpItemID = 0
		room.PutUpLevel = 0
		room.HasPutUpItem = false
	default:
		resultType = 1
		room.PutUpItemID = outcome.ItemID
		room.PutUpLevel = outcome.NewLevel
		room.HasPutUpItem = true
	}
	room.State = 2
	resultBody := buildUpgradeRoomUpgradeResultNotifyBody(room.RoomID, resultType, outcome.ItemID, outcome.NewLevel)
	recipients := s.upgradeRoomAreaRecipients(room.ChannelID, room.TownID, room.AreaID, s.upgradeRoomMemberRecipientsLocked(room)...)
	s.upgradeRoomMu.Unlock()

	s.sendUpgradeRoomClass0ToSessions(recipients, upgradeRoomNotiUpgradeResult, resultBody)
}

// projectCurrentUpgradeRoomsToNewcomer 在玩家进入城镇区域时同步本区域活跃的强化直播间列表 (C0/521)。
func (s *Service) projectCurrentUpgradeRoomsToNewcomer(session *gameSession, info *onlinePlayerInfo) {
	if s == nil || session == nil || info == nil || session.conn == nil {
		return
	}
	s.replayCurrentUpgradeRooms(session, info.TownID, info.AreaID)
}

func (s *Service) replayCurrentUpgradeRooms(session *gameSession, townID, areaID byte) {
	if s == nil || session == nil || session.conn == nil {
		return
	}
	if s.upgradeRoomReplyMode() != upgradeRoomReplyNative {
		return
	}
	channelID := currentTownPresenceChannelID(session)
	s.upgradeRoomMu.Lock()
	if s.upgradeRooms == nil || len(s.upgradeRooms.byRoomID) == 0 {
		s.upgradeRoomMu.Unlock()
		return
	}
	var matched []*upgradeRoomState
	for _, r := range s.upgradeRooms.byRoomID {
		if r.ChannelID == channelID && r.TownID == townID && r.AreaID == areaID {
			copied := *r
			matched = append(matched, &copied)
		}
	}
	s.upgradeRoomMu.Unlock()
	if len(matched) == 0 {
		return
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].RoomID < matched[j].RoomID })
	_ = s.sendGameUpperRawClass(session, upgradeRoomNotiRoomList, buildUpgradeRoomListNotifyBody(matched), 0)
}

// cleanupUpgradeRoomSession 在玩家换图、切换角色、进入副本或断线时清理其主持或观看的强化直播间。
func (s *Service) cleanupUpgradeRoomSession(session *gameSession) {
	if s == nil || session == nil || session.selectedCharacterID == 0 {
		return
	}
	charID := session.selectedCharacterID
	s.upgradeRoomMu.Lock()
	if s.upgradeRooms == nil {
		s.upgradeRoomMu.Unlock()
		return
	}
	reg := s.upgradeRooms

	var destroyBody []byte
	var destroyRecipients []*gameSession
	if roomID, isMaster := reg.byMaster[charID]; isMaster {
		if room := reg.byRoomID[roomID]; room != nil && room.MasterSession == session {
			delete(reg.byMaster, charID)
			delete(reg.byRoomID, roomID)
			for specID := range room.Spectators {
				delete(reg.bySpectator, specID)
			}
			destroyBody = buildUpgradeRoomDestroyNotifyBody(room.RoomID, room.MasterCharID)
			destroyRecipients = s.upgradeRoomAreaRecipients(room.ChannelID, room.TownID, room.AreaID, s.upgradeRoomMemberRecipientsLocked(room)...)
		}
	}

	var leaveRecipients []*gameSession
	if specRoomID, isSpec := reg.bySpectator[charID]; isSpec {
		if room := reg.byRoomID[specRoomID]; room != nil && room.Spectators[charID] == session {
			delete(reg.bySpectator, charID)
			delete(room.Spectators, charID)
			leaveRecipients = s.upgradeRoomMemberRecipientsLocked(room)
		}
	}
	s.upgradeRoomMu.Unlock()

	if len(destroyBody) > 0 {
		s.sendUpgradeRoomClass0ToSessions(destroyRecipients, upgradeRoomNotiDestroyRoom, destroyBody)
	}
	if len(leaveRecipients) > 0 {
		s.sendUpgradeRoomClass0ToSessions(leaveRecipients, upgradeRoomNotiLeaveSpectator, buildUpgradeRoomSpectatorNotifyBody(charID))
	}
}
