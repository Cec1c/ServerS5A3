package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/channelcatalog"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
	"longheng.io/server/internal/platform/config"
)

// 强化直播（576 家族）测试夹具：客户端发送 u16 posX(2937=0x0b79) + u16 posY(176=0x00b0)。
var currentUpgradeRoomCreateRoomBody = []byte{0x79, 0x0b, 0xb0, 0x00}

func TestUpgradeRoomFamilyIsRegisteredAsBlockedMigration(t *testing.T) {
	for _, opcode := range upgradeRoomFamilyCommands {
		if _, ok := dnfenum.LookupAlignedCommand(uint16(opcode)); ok {
			t.Fatalf("opcode %d must not be treated as a reusable aligned command", opcode)
		}
		blocked, ok := dnfenum.LookupBlockedMigration(uint16(opcode))
		if !ok {
			t.Fatalf("opcode %d is missing from the blocked-migration registry", opcode)
		}
		if blocked.Domain != dnfenum.AlignedDomainPackage {
			t.Fatalf("opcode %d domain = %q, want %q", opcode, blocked.Domain, dnfenum.AlignedDomainPackage)
		}
	}
	if !isUpgradeRoomCommand(uint16(dnfenum.CmdPacketCreateUpgradeRoom)) {
		t.Fatal("type 576（强化直播建房）must be recognized by isUpgradeRoomCommand")
	}
	if isUpgradeRoomCommand(uint16(dnfenum.CmdPacketMoveItemspace)) {
		t.Fatal("op19 must not be classified as the upgrade-room family")
	}
}

func TestUpgradeRoomNativeLifecycleEndToEnd(t *testing.T) {
	online := newOnlinePlayerManager()
	repos := memory.NewMemoryGroup()
	rawPlus11 := make([]byte, 0x3c)
	rawPlus11[0x0A] = 11
	if err := repos.Inventory.Save(context.Background(), dnfrepo.InventoryRecord{
		CharacterID: "3",
		Slots: map[string]dnfrepo.ItemStack{
			"0:46": {ItemID: 100300001, Count: 1, RawEntry: rawPlus11},
			"0:33": {ItemID: 100300002, Count: 1},
		},
	}); err != nil {
		t.Fatal(err)
	}
	service := &Service{
		onlinePlayers: online,
		repositoryProvider: func() (dnfrepo.Group, bool) {
			return repos, true
		},
		options: options{
			accountID:            "dnf:1",
			gameUpperHeader:      gameUpperHeaderServer16,
			gameUpperBodyCodec:   gameUpperBodyCodecPlain,
			upgradeRoomReplyMode: upgradeRoomReplyNative,
		},
	}
	masterConn := &bufferConn{}
	master := &gameSession{
		conn:                masterConn,
		connID:              "upgrade-room-master",
		channel:             channelcatalog.Channel{ID: 11},
		selectedCharacterID: 3,
	}
	specConn := &bufferConn{}
	spectator := &gameSession{
		conn:                specConn,
		connID:              "upgrade-room-spectator",
		channel:             channelcatalog.Channel{ID: 11},
		selectedCharacterID: 7,
	}
	online.EnterArea(&onlinePlayerInfo{CharacterID: 3, ChannelID: 11, TownID: 2, AreaID: 1, PositionX: 2937, PositionY: 176, Session: master})
	online.EnterArea(&onlinePlayerInfo{CharacterID: 7, ChannelID: 11, TownID: 2, AreaID: 1, PositionX: 2900, PositionY: 176, Session: spectator})

	// 1. Master clicks Kiri -> 强化直播 (576)
	handled, err := service.handleUpgradeRoomCommand(master, uint16(dnfenum.CmdPacketCreateUpgradeRoom), currentUpgradeRoomCreateRoomBody)
	if err != nil || !handled {
		t.Fatalf("create room handled=%t err=%v", handled, err)
	}
	masterPkts := splitAllGameServerUpperPackets(t, masterConn.write.Bytes())
	if len(masterPkts) != 4 {
		t.Fatalf("master create packet count = %d, want 4 (C1/576, C0/524, C0/511, C0/516)", len(masterPkts))
	}
	if masterPkts[0].Header.Classification != 1 || masterPkts[0].Header.MsgID != 576 || !bytes.Equal(masterPkts[0].Body, []byte{0, 0, 0, 1}) {
		t.Fatalf("unexpected C1/576 ACK: header=%+v body=%x", masterPkts[0].Header, masterPkts[0].Body)
	}
	if masterPkts[1].Header.Classification != 0 || masterPkts[1].Header.MsgID != upgradeRoomNotiCreateRoom {
		t.Fatalf("expected C0/524 create notify, got %+v", masterPkts[1].Header)
	}
	createBody := masterPkts[1].Body[3:]
	roomID := binary.LittleEndian.Uint16(createBody[0:2])
	if roomID == 0 || binary.LittleEndian.Uint16(createBody[2:4]) != 3 || createBody[4] != 2 || createBody[5] != 1 ||
		binary.LittleEndian.Uint16(createBody[6:8]) != 2937 || binary.LittleEndian.Uint16(createBody[8:10]) != 176 {
		t.Fatalf("unexpected C0/524 payload: %x", createBody)
	}
	if masterPkts[2].Header.Classification != 0 || masterPkts[2].Header.MsgID != upgradeRoomNotiRoomInfo {
		t.Fatalf("expected C0/511 room info, got %+v", masterPkts[2].Header)
	}
	if masterPkts[3].Header.Classification != 0 || masterPkts[3].Header.MsgID != upgradeRoomNotiDonateItemList {
		t.Fatalf("expected C0/516 donate list, got %+v", masterPkts[3].Header)
	}
	// Spectator in same area should have received C0/524 create notify.
	specPkts := splitAllGameServerUpperPackets(t, specConn.write.Bytes())
	if len(specPkts) != 1 || specPkts[0].Header.MsgID != upgradeRoomNotiCreateRoom {
		t.Fatalf("spectator should receive C0/524 on create, got %d packets", len(specPkts))
	}

	// 2. Master puts up a +11 item sitting in inventory slot 46 (588 sends itemID + slot, NOT level)
	masterConn.write.Reset()
	specConn.write.Reset()
	putUpReq := make([]byte, 6)
	binary.LittleEndian.PutUint32(putUpReq[0:4], 100300001)
	binary.LittleEndian.PutUint16(putUpReq[4:6], 46)
	if _, err := service.handleUpgradeRoomCommand(master, uint16(dnfenum.CmdPacketUpgradeRoomPutUpItem), putUpReq); err != nil {
		t.Fatal(err)
	}
	masterPkts = splitAllGameServerUpperPackets(t, masterConn.write.Bytes())
	if len(masterPkts) != 2 || masterPkts[0].Header.MsgID != 588 || masterPkts[1].Header.MsgID != upgradeRoomNotiPutUpItem {
		t.Fatalf("unexpected put-up responses: %d", len(masterPkts))
	}
	putUpNotify := masterPkts[1].Body[3:]
	if len(putUpNotify) != 9 || binary.LittleEndian.Uint32(putUpNotify[4:8]) != 100300001 || putUpNotify[8] != 11 {
		t.Fatalf("put-up C0/518 must carry resolved item upgrade level 11 (not slot 46), got %x", putUpNotify)
	}

	// 2b. Master switches to a +0 item sitting in slot 33 -> must report level 0 (not 33), then back to +11 in slot 46
	masterConn.write.Reset()
	specConn.write.Reset()
	binary.LittleEndian.PutUint32(putUpReq[0:4], 100300002)
	binary.LittleEndian.PutUint16(putUpReq[4:6], 33)
	if _, err := service.handleUpgradeRoomCommand(master, uint16(dnfenum.CmdPacketUpgradeRoomPutUpItem), putUpReq); err != nil {
		t.Fatal(err)
	}
	masterPkts = splitAllGameServerUpperPackets(t, masterConn.write.Bytes())
	if len(masterPkts) != 2 || masterPkts[1].Body[3+8] != 0 {
		t.Fatalf("put-up +0 item in slot 33 must report level 0, got %x", masterPkts[1].Body)
	}
	masterConn.write.Reset()
	specConn.write.Reset()
	binary.LittleEndian.PutUint32(putUpReq[0:4], 100300001)
	binary.LittleEndian.PutUint16(putUpReq[4:6], 46)
	if _, err := service.handleUpgradeRoomCommand(master, uint16(dnfenum.CmdPacketUpgradeRoomPutUpItem), putUpReq); err != nil {
		t.Fatal(err)
	}

	// 3. Spectator joins (578)
	masterConn.write.Reset()
	specConn.write.Reset()
	joinReq := make([]byte, 4)
	binary.LittleEndian.PutUint16(joinReq[0:2], roomID)
	binary.LittleEndian.PutUint16(joinReq[2:4], 3)
	if _, err := service.handleUpgradeRoomCommand(spectator, uint16(dnfenum.CmdPacketJoinSpectatorUpgradeRoom), joinReq); err != nil {
		t.Fatal(err)
	}
	specPkts = splitAllGameServerUpperPackets(t, specConn.write.Bytes())
	if len(specPkts) < 4 || specPkts[0].Header.MsgID != 578 || specPkts[1].Header.MsgID != upgradeRoomNotiRoomInfo {
		t.Fatalf("spectator join responses unexpected: count=%d", len(specPkts))
	}

	// 4. Master starts upgrade (589) -> C0/519 to master and spectator
	masterConn.write.Reset()
	specConn.write.Reset()
	if _, err := service.handleUpgradeRoomCommand(master, uint16(dnfenum.CmdPacketUpgradeRoomUpgradeStart), nil); err != nil {
		t.Fatal(err)
	}
	if pkts := splitAllGameServerUpperPackets(t, specConn.write.Bytes()); len(pkts) != 1 || pkts[0].Header.MsgID != upgradeRoomNotiUpgradeStart {
		t.Fatalf("spectator missing C0/519 upgrade start")
	}

	// 5. Committed op22 result -> C0/512 broadcast to area
	masterConn.write.Reset()
	specConn.write.Reset()
	service.notifyUpgradeRoomUpgradeResult(master, &alignedcmd.EquipmentUpgradeOutcome{
		Mode: "reinforce", ItemID: 100300001, OldLevel: 11, NewLevel: 12, Succeeded: true,
	})
	specPkts = splitAllGameServerUpperPackets(t, specConn.write.Bytes())
	if len(specPkts) != 1 || specPkts[0].Header.MsgID != upgradeRoomNotiUpgradeResult {
		t.Fatalf("spectator missing C0/512 upgrade result")
	}
	resBody := specPkts[0].Body[3:]
	if len(resBody) != 8 || binary.LittleEndian.Uint16(resBody[0:2]) != roomID || resBody[2] != 0 ||
		binary.LittleEndian.Uint32(resBody[3:7]) != 100300001 || resBody[7] != 12 {
		t.Fatalf("unexpected C0/512 body: %x", resBody)
	}

	// 6. Newcomer entering area receives C0/521 room list
	newcomerConn := &bufferConn{}
	newcomer := &gameSession{conn: newcomerConn, channel: channelcatalog.Channel{ID: 11}, selectedCharacterID: 9}
	service.replayCurrentUpgradeRooms(newcomer, 2, 1)
	if pkts := splitAllGameServerUpperPackets(t, newcomerConn.write.Bytes()); len(pkts) != 1 || pkts[0].Header.MsgID != upgradeRoomNotiRoomList {
		t.Fatalf("newcomer missing C0/521 room list")
	}

	// 7. Master destroys room (577) -> C1/577 + C0/525
	masterConn.write.Reset()
	specConn.write.Reset()
	if _, err := service.handleUpgradeRoomCommand(master, uint16(dnfenum.CmdPacketDestroyUpgradeRoom), nil); err != nil {
		t.Fatal(err)
	}
	if pkts := splitAllGameServerUpperPackets(t, specConn.write.Bytes()); len(pkts) != 1 || pkts[0].Header.MsgID != upgradeRoomNotiDestroyRoom {
		t.Fatalf("spectator missing C0/525 destroy notify")
	}
}

func TestUpgradeRoomReferenceDropModeSendsNothing(t *testing.T) {
	connection := &bufferConn{}
	service := &Service{
		options: options{
			accountID:          "dnf:1",
			gameUpperHeader:    gameUpperHeaderServer16,
			gameUpperBodyCodec: gameUpperBodyCodecPlain,
			upgradeRoomReplyMode: normalizeUpgradeRoomReplyMode(
				upgradeRoomReplyReferenceDrop,
			),
		},
	}
	session := &gameSession{
		conn:                connection,
		connID:              "upgrade-room-reference-drop",
		channel:             channelcatalog.Channel{ID: 253},
		selectedCharacterID: 3,
	}
	handled, err := service.handleUpgradeRoomCommand(
		session,
		uint16(dnfenum.CmdPacketCreateUpgradeRoom),
		append([]byte(nil), currentUpgradeRoomCreateRoomBody...),
	)
	if err != nil {
		t.Fatalf("handleUpgradeRoomCommand error = %v", err)
	}
	if !handled {
		t.Fatal("type 576 must be handled by the registered upgrade-room owner")
	}
	if got := connection.write.Bytes(); len(got) != 0 {
		t.Fatalf("reference drop must not write a packet, wrote %x", got)
	}
}

func TestUpgradeRoomEchoFailureIsOptInAndBounded(t *testing.T) {
	connection := &bufferConn{}
	service := &Service{
		options: options{
			accountID:          "dnf:1",
			gameUpperHeader:    gameUpperHeaderServer16,
			gameUpperBodyCodec: gameUpperBodyCodecPlain,
			upgradeRoomReplyMode: normalizeUpgradeRoomReplyMode(
				upgradeRoomReplyEchoFailure,
			),
		},
	}
	session := &gameSession{
		conn:                connection,
		connID:              "upgrade-room-echo-failure",
		channel:             channelcatalog.Channel{ID: 253},
		selectedCharacterID: 3,
	}
	handled, err := service.handleUpgradeRoomCommand(
		session,
		uint16(dnfenum.CmdPacketCreateUpgradeRoom),
		append([]byte(nil), currentUpgradeRoomCreateRoomBody...),
	)
	if err != nil {
		t.Fatalf("handleUpgradeRoomCommand error = %v", err)
	}
	if !handled {
		t.Fatal("type 576 must be handled")
	}
	packet, rest := splitGameServerUpperPacket(t, connection.write.Bytes())
	if len(rest) != 0 {
		t.Fatalf("echo failure must write exactly one packet, trailing=%x", rest)
	}
	if packet.Header.MsgID != uint16(dnfenum.CmdPacketCreateUpgradeRoom) ||
		packet.Header.Classification != dnfproto.DefaultChannelClassification {
		t.Fatalf("echo failure header=%+v", packet.Header)
	}
	const codecPrefix = 3
	if len(packet.Body) != codecPrefix+1 || !bytes.Equal(packet.Body[:codecPrefix], []byte{0, 0, 0}) ||
		packet.Body[codecPrefix] != currentUpgradeRoomFailureCode {
		t.Fatalf("echo failure body=%x, want codec prefix + 0x%02X", packet.Body, currentUpgradeRoomFailureCode)
	}
}

func TestUpgradeRoomDefaultModeIsReferenceDropAndSendsNothing(t *testing.T) {
	t.Setenv(upgradeRoomReplyModeEnv, "")
	defaultOpts := optionsFromConfig(config.ServiceConfig{})
	if defaultOpts.upgradeRoomReplyMode != upgradeRoomReplyReferenceDrop {
		t.Fatalf("default optionsFromConfig upgradeRoomReplyMode = %q, want %q", defaultOpts.upgradeRoomReplyMode, upgradeRoomReplyReferenceDrop)
	}

	connection := &bufferConn{}
	service := &Service{
		options: options{
			accountID:          "dnf:1",
			gameUpperHeader:    gameUpperHeaderServer16,
			gameUpperBodyCodec: gameUpperBodyCodecPlain,
		},
	}
	if got := service.upgradeRoomReplyMode(); got != upgradeRoomReplyReferenceDrop {
		t.Fatalf("zero-value service.upgradeRoomReplyMode() = %q, want %q", got, upgradeRoomReplyReferenceDrop)
	}
	session := &gameSession{
		conn:                connection,
		connID:              "upgrade-room-default-off",
		channel:             channelcatalog.Channel{ID: 253},
		selectedCharacterID: 3,
	}
	handled, err := service.handleUpgradeRoomCommand(
		session,
		uint16(dnfenum.CmdPacketCreateUpgradeRoom),
		append([]byte(nil), currentUpgradeRoomCreateRoomBody...),
	)
	if err != nil {
		t.Fatalf("handleUpgradeRoomCommand error = %v", err)
	}
	if !handled {
		t.Fatal("type 576 must be handled by the registered upgrade-room owner")
	}
	if got := connection.write.Bytes(); len(got) != 0 {
		t.Fatalf("default reference_drop mode must not write a packet, wrote %x", got)
	}

	t.Setenv(upgradeRoomReplyModeEnv, "native")
	nativeOpts := optionsFromConfig(config.ServiceConfig{})
	if nativeOpts.upgradeRoomReplyMode != upgradeRoomReplyNative {
		t.Fatalf("explicit native optionsFromConfig upgradeRoomReplyMode = %q, want %q", nativeOpts.upgradeRoomReplyMode, upgradeRoomReplyNative)
	}
}

func TestUpgradeRoomReplyModeNormalization(t *testing.T) {
	for _, test := range []struct {
		value string
		want  string
	}{
		{value: "", want: upgradeRoomReplyReferenceDrop},
		{value: "unknown", want: upgradeRoomReplyReferenceDrop},
		{value: "reference_drop", want: upgradeRoomReplyReferenceDrop},
		{value: "off", want: upgradeRoomReplyReferenceDrop},
		{value: "native", want: upgradeRoomReplyNative},
		{value: "ON", want: upgradeRoomReplyNative},
		{value: "echo_failure", want: upgradeRoomReplyEchoFailure},
		{value: "ACK", want: upgradeRoomReplyEchoFailure},
	} {
		if got := normalizeUpgradeRoomReplyMode(test.value); got != test.want {
			t.Fatalf("normalizeUpgradeRoomReplyMode(%q) = %q, want %q", test.value, got, test.want)
		}
	}
}

func TestEquipRefreshSwitchNormalization(t *testing.T) {
	for _, test := range []struct {
		value string
		want  string
	}{
		{value: "", want: equipMoveContainerRefreshSuppressed},
		{value: "suppressed", want: equipMoveContainerRefreshSuppressed},
		{value: "full", want: equipMoveContainerRefreshFull},
		{value: "legacy", want: equipMoveContainerRefreshFull},
	} {
		if got := normalizeEquipMoveContainerRefreshMode(test.value); got != test.want {
			t.Fatalf("normalizeEquipMoveContainerRefreshMode(%q) = %q, want %q", test.value, got, test.want)
		}
	}
	for _, test := range []struct {
		value string
		want  string
	}{
		{value: "", want: equipAppearanceRefreshMode0},
		{value: "mode0", want: equipAppearanceRefreshMode0},
		{value: "legacy", want: equipAppearanceRefreshMode0},
		{value: "scene_object", want: equipAppearanceRefreshMode0},
		{value: "mode1", want: equipAppearanceRefreshMode1},
		{value: "userinfo", want: equipAppearanceRefreshMode1},
		{value: "mode_1", want: equipAppearanceRefreshMode1},
	} {
		if got := normalizeEquipAppearanceRefreshMode(test.value); got != test.want {
			t.Fatalf("normalizeEquipAppearanceRefreshMode(%q) = %q, want %q", test.value, got, test.want)
		}
	}
}

// TestEquipAppearanceSlotGateSwitchNormalization 钉住外观相关性闸门开关的 env 解析：
// 默认/空/未知 = on（修复档，只在真正改变 mode0 纸娃娃外观的穿脱上补外观刷新），
// 只有显式 off（及别名）才回退到"每次穿脱都无条件发"。options 零值必须保持修复档。
func TestEquipAppearanceSlotGateSwitchNormalization(t *testing.T) {
	for _, test := range []struct {
		value string
		want  string
	}{
		{value: "", want: equipAppearanceSlotGateOn},
		{value: "on", want: equipAppearanceSlotGateOn},
		{value: "1", want: equipAppearanceSlotGateOn},
		{value: "true", want: equipAppearanceSlotGateOn},
		{value: "garbage", want: equipAppearanceSlotGateOn},
		{value: "off", want: equipAppearanceSlotGateOff},
		{value: "OFF", want: equipAppearanceSlotGateOff},
		{value: "0", want: equipAppearanceSlotGateOff},
		{value: "false", want: equipAppearanceSlotGateOff},
		{value: "legacy", want: equipAppearanceSlotGateOff},
		{value: "disabled", want: equipAppearanceSlotGateOff},
	} {
		if got := normalizeEquipAppearanceSlotGateMode(test.value); got != test.want {
			t.Fatalf("normalizeEquipAppearanceSlotGateMode(%q) = %q, want %q", test.value, got, test.want)
		}
	}

	zero := &Service{}
	if zero.equipAppearanceSlotGateOffRequested() {
		t.Fatal("zero-value Service must keep the appearance-slot gate on (fixed)")
	}
	if got := zero.equipAppearanceSlotGateMode(); got != equipAppearanceSlotGateOn {
		t.Fatalf("zero-value gate mode = %q, want %q", got, equipAppearanceSlotGateOn)
	}
	rolled := &Service{options: options{equipAppearanceSlotGateOff: true}}
	if !rolled.equipAppearanceSlotGateOffRequested() {
		t.Fatal("equipAppearanceSlotGateOff=true must report the gate as off")
	}
	if got := rolled.equipAppearanceSlotGateMode(); got != equipAppearanceSlotGateOff {
		t.Fatalf("rolled gate mode = %q, want %q", got, equipAppearanceSlotGateOff)
	}
}
