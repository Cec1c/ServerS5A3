package raid

import (
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"strings"

	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
)

// RaidBuffStatusMsgID 对应客户端 S2C NOTI 633 (0x0279, handler 0x02001810 -> 0x01a636f0)。
// 写入 [g_RaidManager + 0x17c] 攻坚队技能增益/冷却表，供状况表图标/冷却显示及副本内 0x01872ab0 自动挂载增益。
const RaidBuffStatusMsgID uint16 = 0x0279

// 与 DNF.exe 0x018bc14c (RaidBuffAppendage::OnStart) 及 0x01a66b30 (IsBuffPartyTarget) 一致的枚举值。
const (
	RaidBuffIncreaseTime byte = 0 // [INCREASE TIME] [RAID]  延长攻坚时间
	RaidBuffAttackBonus  byte = 1 // [ATTACK BONUS]  [RAID]  全团攻击力强化
	RaidBuffInvincible   byte = 2 // [INVINCIBLE]    [PARTY] 单队无敌
	RaidBuffRestore      byte = 3 // [RESTORE]       [PARTY] 单队持续恢复 HP/MP
	RaidBuffIncreaseCoin byte = 4 // [INCREASE COIN] [PARTY] 单队增加复活币上限/恢复已用复活币
)

// RaidBuffAllGroups 为 DNF.exe 0x01a591a3 (cmp esi, 0xffff) 识别的全团匹配通配符。
const RaidBuffAllGroups uint16 = 0xFFFF

type RaidBuffSpec struct {
	Type            byte
	PartyScoped     bool
	CooldownSeconds uint32
	DurationSeconds uint32
	Value           uint32
}

// DefaultRaidBuffSpecs 与官方 PVF etc/raid/anton.etc.buff 及 etc/raid/luke/luke.etc.buff 保持一致。
func DefaultRaidBuffSpecs() map[byte]RaidBuffSpec {
	return map[byte]RaidBuffSpec{
		RaidBuffIncreaseTime: {Type: RaidBuffIncreaseTime, PartyScoped: false, CooldownSeconds: 7200, DurationSeconds: 10, Value: 300},
		RaidBuffAttackBonus:  {Type: RaidBuffAttackBonus, PartyScoped: false, CooldownSeconds: 420, DurationSeconds: 30, Value: 15},
		RaidBuffInvincible:   {Type: RaidBuffInvincible, PartyScoped: true, CooldownSeconds: 360, DurationSeconds: 30, Value: 0},
		RaidBuffRestore:      {Type: RaidBuffRestore, PartyScoped: true, CooldownSeconds: 240, DurationSeconds: 60, Value: 7},
		RaidBuffIncreaseCoin: {Type: RaidBuffIncreaseCoin, PartyScoped: true, CooldownSeconds: 300, DurationSeconds: 10, Value: 4},
	}
}

// LoadRaidBuffSpecs 从 PVF（如 etc/raid/anton.etc.buff、etc/raid/luke/luke.etc.buff）读取攻坚队技能冷却、持续时间与效果数值。
func LoadRaidBuffSpecs(source dnfpvf.Source, path string) (map[byte]RaidBuffSpec, error) {
	if source == nil {
		return nil, fmt.Errorf("raid buff config source unavailable")
	}
	text, err := source.ReadText(path)
	if err != nil {
		return nil, err
	}
	doc, err := dnfpvf.Parse(path, text)
	if err != nil {
		return nil, err
	}
	specs := map[byte]RaidBuffSpec{}
	inList, inBuff := false, false
	hasType, hasScope := false, false
	var current RaidBuffSpec
	for _, section := range doc.Sections {
		name := strings.ToUpper(strings.TrimSpace(section.Name))
		values := sectionValues(doc, section)
		switch name {
		case "RAID BUFF LIST":
			inList = true
		case "/RAID BUFF LIST":
			inList = false
		case "BUFF":
			if !inList {
				continue
			}
			inBuff = true
			hasType, hasScope = false, false
			current = RaidBuffSpec{}
		case "/BUFF":
			if !inList || !inBuff {
				continue
			}
			if !hasType || !hasScope {
				return nil, fmt.Errorf("incomplete raid buff entry in %s", path)
			}
			specs[current.Type] = current
			inBuff = false
		case "INCREASE TIME":
			if inBuff {
				current.Type = RaidBuffIncreaseTime
				hasType = true
			}
		case "ATTACK BONUS":
			if inBuff {
				current.Type = RaidBuffAttackBonus
				hasType = true
			}
		case "INVINCIBLE":
			if inBuff {
				current.Type = RaidBuffInvincible
				hasType = true
			}
		case "RESTORE":
			if inBuff {
				current.Type = RaidBuffRestore
				hasType = true
			}
		case "INCREASE COIN":
			if inBuff {
				current.Type = RaidBuffIncreaseCoin
				hasType = true
			}
		case "RAID", "PARTY":
			if !inBuff {
				continue
			}
			if len(values) < 3 || values[0].Kind != dnfpvf.TokenInt || values[1].Kind != dnfpvf.TokenInt || values[2].Kind != dnfpvf.TokenInt ||
				values[0].Int < 0 || values[0].Int > math.MaxUint32 ||
				values[1].Int < 0 || values[1].Int > math.MaxUint32 ||
				values[2].Int < 0 || values[2].Int > math.MaxUint32 {
				return nil, fmt.Errorf("invalid raid buff timing in %s", path)
			}
			current.PartyScoped = name == "PARTY"
			current.CooldownSeconds = uint32(values[0].Int)
			current.DurationSeconds = uint32(values[1].Int)
			current.Value = uint32(values[2].Int)
			hasScope = true
		}
	}
	if len(specs) == 0 {
		return nil, fmt.Errorf("raid buff list empty in %s", path)
	}
	return specs, nil
}

// RaidBuffSystemRequest 对应客户端 C2S 694 (0x02b6, ENUM_CMDPACKET_RAID_BUFF_SYSTEM)。
// 线协议（0x0188daab..0x0188db41）：u8 buffType + u16 targetGroup + u16 targetFirstCharID。
type RaidBuffSystemRequest struct {
	BuffType     byte
	TargetGroup  uint16
	TargetCharID uint16
}

func DecodeRaidBuffSystemRequest(body []byte) (RaidBuffSystemRequest, error) {
	if len(body) != 5 && len(body) != 3 {
		return RaidBuffSystemRequest{}, fmt.Errorf("raid buff system body length invalid: %d", len(body))
	}
	req := RaidBuffSystemRequest{
		BuffType:    body[0],
		TargetGroup: binary.LittleEndian.Uint16(body[1:3]),
	}
	if len(body) == 5 {
		req.TargetCharID = binary.LittleEndian.Uint16(body[3:5])
	}
	if req.BuffType > RaidBuffIncreaseCoin {
		return RaidBuffSystemRequest{}, fmt.Errorf("raid buff type out of range: %d", req.BuffType)
	}
	return req, nil
}

// RaidBuffEntry 对应 NOTI 633 单条增益/冷却记录（0x020018d6..0x0200191f）。
type RaidBuffEntry struct {
	GroupNumber     uint16
	TargetCharID    uint16
	ActiveEndUnix   uint32
	CooldownEndUnix uint32
}

type RaidBuffBucket struct {
	BuffType byte
	Entries  []RaidBuffEntry
}

// BuildRaidBuffStatusBody 按客户端 0x02001810 严格顺序编码 S2C NOTI 633 (0x0279)：
//
//	u8 bucketCount
//	for each bucket:
//	  u8  buffType
//	  u8  entryCount
//	  for each entry:
//	    u16 groupNumber
//	    u16 targetCharID
//	    u32 activeEndUnix
//	    u32 cooldownEndUnix
func BuildRaidBuffStatusBody(buckets []RaidBuffBucket) ([]byte, error) {
	if len(buckets) > 255 {
		return nil, fmt.Errorf("raid buff bucket count exceeds native limit: %d", len(buckets))
	}
	ordered := append([]RaidBuffBucket(nil), buckets...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].BuffType < ordered[j].BuffType })

	var w packetWriter
	w.writeByte(byte(len(ordered)))
	for _, bucket := range ordered {
		if len(bucket.Entries) > 255 {
			return nil, fmt.Errorf("raid buff entry count exceeds native limit: %d", len(bucket.Entries))
		}
		w.writeByte(bucket.BuffType)
		w.writeByte(byte(len(bucket.Entries)))
		for _, entry := range bucket.Entries {
			w.writeUint16(entry.GroupNumber)
			w.writeUint16(entry.TargetCharID)
			w.writeUint32(entry.ActiveEndUnix)
			w.writeUint32(entry.CooldownEndUnix)
		}
	}
	return w.bytes(), nil
}
