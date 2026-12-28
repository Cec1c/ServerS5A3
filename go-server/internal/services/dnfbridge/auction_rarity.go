package dnfbridge

import (
	"regexp"
	"strconv"
)

// 拍卖行品级下拉框（DNF.exe 0x032FB584..0x032FB7AE）与 op187 body[7] 约定：
//   7 / 0xFF = 全部（不过滤）
//   0 = 普通，1 = 高级，2 = 稀有，4 = 传承&圣物（非史诗！），3 = 神器，6 = 传说
// 与 PVF etc/iteminfo.dat 第 2 列品级码完全一致。
const currentAuctionRarityAllCode = uint8(7)

var auctionItemInfoRowPattern = regexp.MustCompile("(?m)(-?[0-9]+)\\s+([0-9]+)\\s+([0-9]+)\\s+`([^`]*)`\\s+`([^`]*)`\\s+([0-9]+)")

// currentAuctionRarityRequestCode 读取 op187 body[7] 的品级筛选码。
// 长度不足时回退为全部(7)，避免短包误滤。
func currentAuctionRarityRequestCode(body []byte) uint8 {
	if len(body) < 8 {
		return currentAuctionRarityAllCode
	}
	return body[7]
}

// parseCurrentAuctionItemInfoRarity 解析 PVF etc/iteminfo.dat 中的 itemID -> 拍卖行品级映射。
// 正 ID 优先；若仅存在负 ID（魔法封印条目），则用 abs(id) 作为补全映射。
func parseCurrentAuctionItemInfoRarity(text string) map[uint32]uint8 {
	matches := auctionItemInfoRowPattern.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	exact := make(map[uint32]uint8, len(matches))
	fallback := make(map[uint32]uint8)
	for _, row := range matches {
		rawID, err1 := strconv.ParseInt(row[1], 10, 64)
		rawRarity, err2 := strconv.ParseUint(row[2], 10, 8)
		if err1 != nil || err2 != nil || rawID == 0 {
			continue
		}
		if rawID > 0 {
			exact[uint32(rawID)] = uint8(rawRarity)
		} else {
			fallback[uint32(-rawID)] = uint8(rawRarity)
		}
	}
	for id, r := range fallback {
		if _, exists := exact[id]; !exists {
			exact[id] = r
		}
	}
	return exact
}

func (s *Service) currentAuctionItemInfoRarityMap() (map[uint32]uint8, error) {
	if s == nil {
		return nil, nil
	}
	s.auctionItemInfoOnce.Do(func() {
		s.initialEquipmentMu.Lock()
		archive, err := s.initialEquipmentArchiveLocked()
		s.initialEquipmentMu.Unlock()
		if err != nil || archive == nil {
			s.auctionItemInfoErr = err
			return
		}
		text, err := archive.ReadText("etc/iteminfo.dat")
		if err != nil {
			s.auctionItemInfoErr = err
			return
		}
		s.auctionItemInfoRarity = parseCurrentAuctionItemInfoRarity(text)
	})
	return s.auctionItemInfoRarity, s.auctionItemInfoErr
}

// currentAuctionRarityEligible 判断道具是否匹配 op187 body[7] 指定的拍卖行品级。
// 权威来源为 PVF etc/iteminfo.dat（确保 4=传承&圣物 与客户端下拉框完全一致）；
// 未收录于 iteminfo.dat 的自定义道具回退到 PVF 道具目录的 [rarity] 字段。
// 纯内存无 PVF 单测环境保留不过滤回退，避免破坏不挂载 PVF 的分类/分页单测。
func (s *Service) currentAuctionRarityEligible(rarity uint8, itemID uint32) bool {
	if rarity == currentAuctionRarityAllCode || rarity == 0xFF {
		return true
	}
	if s != nil && s.auctionRarityItem != nil {
		return s.auctionRarityItem(rarity, itemID)
	}
	if s == nil || itemID == 0 {
		return false
	}
	if table, err := s.currentAuctionItemInfoRarityMap(); err == nil && len(table) > 0 {
		if itemRarity, found := table[itemID]; found {
			return itemRarity == rarity
		}
	}
	catalog, err := s.currentPVFItemCatalog()
	if err != nil || catalog == nil {
		return true
	}
	definition, err := catalog.ResolveItem(itemID)
	if err != nil {
		return false
	}
	return definition.Rarity == int64(rarity)
}
