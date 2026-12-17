package raid

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"
)

// RaidPartyStatusMsgID 是当前 EXE 安徒恩/卢克攻坚队状况表小队列表通知
// （S2C Class-0 NOTI 0x027a = 634 -> DNF.exe 0x02001b40 -> g_RaidManager->SetPartyStatusList）。
const RaidPartyStatusMsgID uint16 = 0x027a

// RaidMonsterStatusReportMsgID 是客户端上报攻坚队副本内精英怪/领主血量百分比的请求
// （C2S Class-0 0x02b7 = 695, ENUM_CMDPACKET_RAID_MONSTER_HP）。
const RaidMonsterStatusReportMsgID uint16 = 0x02b7

// MaxRaidMonsterStatusCount 为单条小队状态允许上报的最大精英怪/领主血条数量。
const MaxRaidMonsterStatusCount = 32

// MonsterStatusReport 对应 C2S 695 (0x02b7) 携带的当前副本路线/阶段与精英怪血量百分比（0..100）。
type MonsterStatusReport struct {
	// RoomStage 为 0x01a66d90 的路线/阶段索引（例如 0 表示常规路线，-1 表示未上报）。
	RoomStage int32
	// MonsterHPs 按客户端 0x01a66c00 + 0x01a66d90 顺序记录各精英怪/领主剩余血量百分比（0..100）。
	MonsterHPs []uint32
}

// Clone 返回 MonsterStatusReport 的深拷贝。
func (r MonsterStatusReport) Clone() MonsterStatusReport {
	return MonsterStatusReport{
		RoomStage:  r.RoomStage,
		MonsterHPs: slices.Clone(r.MonsterHPs),
	}
}

// Equal 判断两份怪物血量上报是否完全一致，用于去重避免重复广播。
func (r MonsterStatusReport) Equal(other MonsterStatusReport) bool {
	return r.RoomStage == other.RoomStage && slices.Equal(r.MonsterHPs, other.MonsterHPs)
}

// DecodeMonsterStatusReport 按 DNF.exe 0x0110ee6a / 0x01878efc / 0x01879360 精确字节布局解码 C2S 695 (0x02b7)：
// [0..4) int32 RoomStage, [4] uint8 count, [5..) count * uint32 MonsterHP (0..100)。
func DecodeMonsterStatusReport(body []byte) (MonsterStatusReport, error) {
	if len(body) < 5 {
		return MonsterStatusReport{}, fmt.Errorf("raid monster status body too short: %d", len(body))
	}
	roomStage := int32(binary.LittleEndian.Uint32(body[0:4]))
	count := int(body[4])
	if count > MaxRaidMonsterStatusCount {
		return MonsterStatusReport{}, fmt.Errorf("raid monster status count %d exceeds max %d", count, MaxRaidMonsterStatusCount)
	}
	wantLen := 5 + count*4
	if len(body) != wantLen {
		return MonsterStatusReport{}, fmt.Errorf("raid monster status body len %d != expected %d (count=%d)", len(body), wantLen, count)
	}
	hps := make([]uint32, count)
	off := 5
	for i := 0; i < count; i++ {
		hp := binary.LittleEndian.Uint32(body[off : off+4])
		if hp > 100 {
			hp = 100
		}
		hps[i] = hp
		off += 4
	}
	return MonsterStatusReport{
		RoomStage:  roomStage,
		MonsterHPs: hps,
	}, nil
}

// PartyStatusRow 对应客户端 0x02001b40 解析的单条小队状态记录。
type PartyStatusRow struct {
	// GroupNumber 为 1-based 小队编号（1..5 对应 1队..5队）；0 表示未编队散人（客户端按 0x15 徽标显示并排在末尾）。
	GroupNumber uint16
	// MemberCharIDs 为该小队成员的 uint16 角色 ID 列表（顺序与攻坚队名册一致，首成员用于 0x01a57c50 反查当前副本）。
	MemberCharIDs []uint16
	// UsedCoinCount 为该小队本局副本已消耗的复活币数量（客户端显示 maxCoinLimit - UsedCoinCount）。
	UsedCoinCount uint32
	// RoomStage 为 0x01a66d90 的副本路线/阶段索引；-1 (0xFFFFFFFF) 表示未追加路线特化怪物列表。
	RoomStage int32
	// MonsterHPs 按 0x01a66c00 + 0x01a66d90 顺序写入每个精英怪/领主的剩余血量百分比（0..100，写至客户端条目的 +8 偏移）。
	MonsterHPs []uint32
}

// BuildPartyStatusBody 按 DNF.exe 0x02001b40 精确字节布局编码 S2C Class-0 NOTI 634 (0x027a)。
func BuildPartyStatusBody(rows []PartyStatusRow) ([]byte, error) {
	if len(rows) > math.MaxUint8 {
		return nil, fmt.Errorf("raid party status count %d exceeds uint8", len(rows))
	}
	size := 1
	for i, row := range rows {
		if len(row.MemberCharIDs) > math.MaxUint8 {
			return nil, fmt.Errorf("raid party status row %d member count %d exceeds uint8", i, len(row.MemberCharIDs))
		}
		if len(row.MonsterHPs) > math.MaxUint8 {
			return nil, fmt.Errorf("raid party status row %d monster hp count %d exceeds uint8", i, len(row.MonsterHPs))
		}
		size += 2 + 1 + len(row.MemberCharIDs)*2 + 4 + 4 + 1 + len(row.MonsterHPs)*4
	}
	body := make([]byte, 0, size)
	body = append(body, byte(len(rows)))
	var tmp2 [2]byte
	var tmp4 [4]byte
	for _, row := range rows {
		binary.LittleEndian.PutUint16(tmp2[:], row.GroupNumber)
		body = append(body, tmp2[:]...)
		body = append(body, byte(len(row.MemberCharIDs)))
		for _, charID := range row.MemberCharIDs {
			binary.LittleEndian.PutUint16(tmp2[:], charID)
			body = append(body, tmp2[:]...)
		}
		binary.LittleEndian.PutUint32(tmp4[:], row.UsedCoinCount)
		body = append(body, tmp4[:]...)
		binary.LittleEndian.PutUint32(tmp4[:], uint32(row.RoomStage))
		body = append(body, tmp4[:]...)
		body = append(body, byte(len(row.MonsterHPs)))
		for _, hp := range row.MonsterHPs {
			binary.LittleEndian.PutUint32(tmp4[:], hp)
			body = append(body, tmp4[:]...)
		}
	}
	return body, nil
}
