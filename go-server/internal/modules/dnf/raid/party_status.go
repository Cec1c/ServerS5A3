package raid

import (
	"encoding/binary"
	"fmt"
	"math"
)

// RaidPartyStatusMsgID 是当前 EXE 安徒恩/卢克攻坚队状况表小队列表通知
// （S2C Class-0 NOTI 0x027a = 634 -> DNF.exe 0x02001b40 -> g_RaidManager->SetPartyStatusList）。
const RaidPartyStatusMsgID uint16 = 0x027a

// PartyStatusRow 对应客户端 0x02001b40 解析的单条小队状态记录。
type PartyStatusRow struct {
	// GroupNumber 为 1-based 小队编号（1..5 对应 1队..5队）；0 表示未编队散人（客户端按 0x15 徽标显示并排在末尾）。
	GroupNumber uint16
	// MemberCharIDs 为该小队成员的 uint16 角色 ID 列表（顺序与攻坚队名册一致，首成员用于 0x01a57c50 反查当前副本）。
	MemberCharIDs []uint16
	// UsedCoinCount 为该小队本局副本已消耗的复活币数量（客户端显示 maxCoinLimit - UsedCoinCount）。
	UsedCoinCount uint32
	// RoomStage 为 0x01a66d90 的房间/阶段增益索引；-1 (0xFFFFFFFF) 表示不追加房间特化增益映射。
	RoomStage int32
	// BuffTimers 为对应增益槽的剩余秒数列表。
	BuffTimers []uint32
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
		if len(row.BuffTimers) > math.MaxUint8 {
			return nil, fmt.Errorf("raid party status row %d buff timer count %d exceeds uint8", i, len(row.BuffTimers))
		}
		size += 2 + 1 + len(row.MemberCharIDs)*2 + 4 + 4 + 1 + len(row.BuffTimers)*4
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
		body = append(body, byte(len(row.BuffTimers)))
		for _, remain := range row.BuffTimers {
			binary.LittleEndian.PutUint32(tmp4[:], remain)
			body = append(body, tmp4[:]...)
		}
	}
	return body, nil
}
