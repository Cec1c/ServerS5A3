package dnfbridge

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/text/encoding/simplifiedchinese"
	"longheng.io/server/internal/modules/dnf/premium"
	dnfpvf "longheng.io/server/internal/modules/dnf/pvf"
	dnfpvp "longheng.io/server/internal/modules/dnf/pvp"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

const (
	colosseumActiveKey         = "pvp_colosseum_active"
	colosseumWinsKey           = "pvp_colosseum_wins"
	colosseumLossesKey         = "pvp_colosseum_losses"
	colosseumDailyPurchasesKey = "pvp_colosseum_daily_purchases"
	colosseumPurchaseDayKey    = "pvp_colosseum_purchase_day"
	colosseumRewardPendingKey  = "pvp_colosseum_reward_pending"
	colosseumSealItemID         = 10092947
	colosseumTicketPrimaryID    = 10156734
	colosseumTicketFreeID       = 10158894
	colosseumEmblemCurrencyID   = 2
	colosseumDefaultEmblemCost  = 200
)

type currentPVPColosseumTierReward struct {
	Wins      int64
	Emblems   int64
	SealCount int64
	BoxItemID int64
	BoxCount  int64
}

type currentPVPColosseumRules struct {
	TicketItemIDs           []int64
	EmblemCost              int64
	DailyPurchaseLimit      int64
	TotalDailyPurchaseLimit int64
	WinFinishCount          int64
	LossFinishCount         int64
	MinEntranceRP           int64
	Rewards                 map[int64]currentPVPColosseumTierReward
}

func defaultPVPColosseumRules() *currentPVPColosseumRules {
	return &currentPVPColosseumRules{
		TicketItemIDs:           []int64{colosseumTicketFreeID, colosseumTicketPrimaryID},
		EmblemCost:              colosseumDefaultEmblemCost,
		DailyPurchaseLimit:      10,
		TotalDailyPurchaseLimit: 15,
		WinFinishCount:          10,
		LossFinishCount:         3,
		MinEntranceRP:           0,
		Rewards: map[int64]currentPVPColosseumTierReward{
			0:  {Wins: 0, Emblems: 15, SealCount: 15, BoxItemID: 10093024, BoxCount: 1},
			1:  {Wins: 1, Emblems: 30, SealCount: 20, BoxItemID: 10093024, BoxCount: 1},
			2:  {Wins: 2, Emblems: 40, SealCount: 25, BoxItemID: 10093024, BoxCount: 1},
			3:  {Wins: 3, Emblems: 50, SealCount: 30, BoxItemID: 10093025, BoxCount: 1},
			4:  {Wins: 4, Emblems: 70, SealCount: 35, BoxItemID: 10093025, BoxCount: 1},
			5:  {Wins: 5, Emblems: 90, SealCount: 45, BoxItemID: 10093025, BoxCount: 1},
			6:  {Wins: 6, Emblems: 120, SealCount: 55, BoxItemID: 10093025, BoxCount: 1},
			7:  {Wins: 7, Emblems: 150, SealCount: 65, BoxItemID: 10093026, BoxCount: 1},
			8:  {Wins: 8, Emblems: 190, SealCount: 80, BoxItemID: 10093026, BoxCount: 1},
			9:  {Wins: 9, Emblems: 240, SealCount: 100, BoxItemID: 10093026, BoxCount: 1},
			10: {Wins: 10, Emblems: 300, SealCount: 130, BoxItemID: 10093026, BoxCount: 2},
		},
	}
}

func loadCurrentPVPColosseumRulesFromSource(source initialEquipmentTextSource) *currentPVPColosseumRules {
	rules := defaultPVPColosseumRules()
	if source == nil {
		return rules
	}
	text, err := source.ReadText("etc/pvpcolosseum.etc")
	if err != nil {
		return rules
	}
	doc, err := dnfpvf.Parse("etc/pvpcolosseum.etc", text)
	if err != nil {
		return rules
	}
	if vals := doc.Ints("daily purchase limit"); len(vals) >= 1 && vals[0] > 0 {
		rules.DailyPurchaseLimit = vals[0]
		if len(vals) >= 2 && vals[1] > 0 {
			rules.TotalDailyPurchaseLimit = vals[1]
		}
	}
	if vals := doc.Ints("finish condition"); len(vals) >= 2 && vals[0] > 0 && vals[1] > 0 {
		rules.WinFinishCount = vals[0]
		rules.LossFinishCount = vals[1]
	}
	if vals := doc.Ints("entrance info"); len(vals) >= 5 {
		var ids []int64
		for i := 1; i+1 < len(vals); i += 2 {
			if vals[i] == colosseumEmblemCurrencyID && vals[i+1] > 0 {
				rules.EmblemCost = vals[i+1]
			} else if vals[i] > 1000 {
				ids = append(ids, vals[i])
			}
		}
		if len(ids) > 0 {
			// 优先消耗带中文名称的 10158894（斗兽场入场券），避免优先扣占位符 10156734。
			ordered := make([]int64, 0, len(ids))
			for _, id := range ids {
				if id == colosseumTicketFreeID {
					ordered = append(ordered, id)
				}
			}
			for _, id := range ids {
				if id != colosseumTicketFreeID {
					ordered = append(ordered, id)
				}
			}
			rules.TicketItemIDs = ordered
		}
	}
	return rules
}

func (s *Service) loadCurrentPVPColosseumRules() *currentPVPColosseumRules {
	s.initialEquipmentMu.Lock()
	defer s.initialEquipmentMu.Unlock()
	if s.pvpColosseumRules != nil {
		return s.pvpColosseumRules
	}
	archive, err := s.initialEquipmentArchiveLocked()
	if err != nil {
		s.pvpColosseumRules = defaultPVPColosseumRules()
		return s.pvpColosseumRules
	}
	s.pvpColosseumRules = loadCurrentPVPColosseumRulesFromSource(archive)
	return s.pvpColosseumRules
}

func (s *Service) sendPVPSystemNotice(session *gameSession, msg string) {
	if session == nil || strings.TrimSpace(msg) == "" {
		return
	}
	if encoded, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(msg)); err == nil {
		_ = s.sendGameUpperRawClass(session, currentAreaChatNotifyOpcode, buildBroadcastSystemNoticeBody(encoded), 0)
	}
}

func diffMainInventoryStacks(before, after dnfrepo.InventoryRecord) map[int16]dnfrepo.ItemStack {
	changed := map[int16]dnfrepo.ItemStack{}
	for key, st := range after.Slots {
		listType, slot, ok := parseSceneInventorySlotKey(key)
		if !ok || listType != dnfrepo.MainInventoryListType || slot < 0 {
			continue
		}
		if prev, existed := before.Slots[key]; !existed || prev.ItemID != st.ItemID || prev.Count != st.Count {
			changed[slot] = st
		}
	}
	return changed
}

// sendCurrentPVPColosseumState 推送真正的原生斗兽场状态协议 op609 (0x261, class=0，18 字节)。
// 客户端 DNF.exe 0x020055F0 依次读取 u16 charID + 1v1(8B) + 车轮战(8B) 写入 CUser+0x588 / CUser+0x59C，
// 控制悬浮提示“(每日入场限制%d次 %d/%d)”与“1vs1 开始对战”按钮在买票(op526)/匹配(op520)间的切换。
func (s *Service) sendCurrentPVPColosseumState(session *gameSession, character dnfrepo.CharacterRecord) error {
	if session == nil || session.conn == nil || session.selectedCharacterID == 0 || !isPVPChannel(session.channel) || session.channel.Type != 8 {
		return nil
	}
	rules := s.loadCurrentPVPColosseumRules()
	today := premium.ServiceDayID(s.gameplayNow())
	wins := byte(0)
	losses := byte(0)
	state := byte(0)
	bought := int64(0)
	if character.Stats != nil {
		if character.Stats[colosseumActiveKey] != 0 && character.Stats[colosseumRewardPendingKey] == 0 {
			state = 1
			wins = byte(min(max(character.Stats[colosseumWinsKey], 0), 255))
			losses = byte(min(max(character.Stats[colosseumLossesKey], 0), 255))
		}
		if character.Stats[colosseumPurchaseDayKey] == today {
			bought = max(character.Stats[colosseumDailyPurchasesKey], 0)
		}
	}
	dailyCount := byte(min(max(bought, 0), 255))
	dailyLimit := uint32(max(rules.DailyPurchaseLimit, 0))
	totalLimit := uint32(max(rules.TotalDailyPurchaseLimit, 0))
	var w packetWriter
	w.writeUint16(session.selectedCharacterID)
	// 1v1 斗兽场 (CUser+0x588)
	w.writeByte(wins)
	w.writeByte(losses)
	w.writeByte(state)
	w.writeByte(dailyCount)
	w.writeUint32(dailyLimit)
	// 车轮战斗兽场 (CUser+0x59C)
	w.writeByte(0)
	w.writeByte(0)
	w.writeByte(0)
	w.writeByte(0)
	w.writeUint32(totalLimit)
	return s.sendGameUpperRawClass(session, 609, w.bytes(), 0)
}

// handleCurrentPVPColosseumPurchase 处理客户端 op526 (0x20E，点击“开始对战”购买/核验角斗场入场资格)。
// 客户端 0x01C85AA0 发送 7 字节：u8 modeFlag, u8 currencyFlag(0=自动,1=入场券,2=胜利证明), u8 gameType, u32 extra。
// 客户端 0x01C887A0 class=1 成功分支读取：u32 itemId, u32 count，回调 UI 0x10 (0x0214DA70) 提示消耗。
func (s *Service) handleCurrentPVPColosseumPurchase(session *gameSession, body []byte) error {
	if session == nil || session.selectedCharacterID == 0 {
		return nil
	}
	if !isPVPChannel(session.channel) || session.channel.Type != 8 {
		s.sendPVPSystemNotice(session, "请切换到排位决斗频道后再开启角斗场对战。")
		return s.sendGameUpperFailure(session, 526, 1)
	}
	if currentPVPStandaloneRoomRequest(session) {
		s.guideCurrentPVPPlaza(session)
		return s.sendGameUpperFailure(session, 526, 1)
	}
	if len(body) < 7 {
		return s.sendGameUpperFailure(session, 526, 1)
	}
	currencyFlag := body[1]
	rules := s.loadCurrentPVPColosseumRules()
	repos, ok := s.repositoryGroup()
	if !ok || repos.CharacterSettlement == nil {
		return s.sendGameUpperFailure(session, 526, 1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	charIDStr := strconv.Itoa(int(session.selectedCharacterID))
	now := s.gameplayNow()
	today := premium.ServiceDayID(now)

	var consumedItemID uint32
	var consumedCount uint32
	var emblemsUpdated bool
	var invEntries []currentItemListEntry
	var finalCharacter dnfrepo.CharacterRecord
	alreadyActive := false
	limitReached := false
	insufficientFee := false

	err := repos.CharacterSettlement.WithinCharacterSettlement(ctx, charIDStr, func(tx dnfrepo.Group) error {
		ch, found, err := tx.Character.Load(ctx, charIDStr)
		if err != nil || !found || ch.AccountID != session.accountID {
			return fmt.Errorf("角斗场角色不存在")
		}
		ch = dnfrepo.CloneCharacter(ch)
		if ch.Stats == nil {
			ch.Stats = map[string]int64{}
		}
		if ch.Stats[colosseumPurchaseDayKey] != today {
			ch.Stats[colosseumPurchaseDayKey] = today
			ch.Stats[colosseumDailyPurchasesKey] = 0
		}
		if ch.Stats[colosseumActiveKey] != 0 && ch.Stats[colosseumRewardPendingKey] == 0 {
			alreadyActive = true
			finalCharacter = ch
			return nil
		}
		if ch.Stats[colosseumDailyPurchasesKey] >= rules.DailyPurchaseLimit {
			limitReached = true
			return nil
		}

		paid := false
		if currencyFlag != 2 && tx.Inventory != nil {
			inv, invFound, invErr := tx.Inventory.Load(ctx, charIDStr)
			if invErr == nil && invFound {
				inv = dnfrepo.CloneInventory(inv)
				for _, tid := range rules.TicketItemIDs {
					entries, cErr := consumeColosseumInventoryItem(&inv, tid, 1)
					if cErr == nil && len(entries) > 0 {
						if saveErr := tx.Inventory.Save(ctx, inv); saveErr != nil {
							return saveErr
						}
						if tid == colosseumTicketPrimaryID {
							// 避免客户端展示未汉化的占位符 name_10156734
							consumedItemID = colosseumTicketFreeID
						} else {
							consumedItemID = uint32(tid)
						}
						consumedCount = 1
						invEntries = entries
						paid = true
						break
					}
				}
			}
		}
		emblemCost := rules.EmblemCost
		if emblemCost <= 0 {
			emblemCost = colosseumDefaultEmblemCost
		}
		if !paid && currencyFlag != 1 && ch.Stats[dnfpvp.EmblemsKey] >= emblemCost {
			ch.Stats[dnfpvp.EmblemsKey] -= emblemCost
			consumedItemID = colosseumEmblemCurrencyID
			consumedCount = uint32(emblemCost)
			emblemsUpdated = true
			paid = true
		}
		if !paid {
			insufficientFee = true
			return nil
		}

		ch.Stats[colosseumActiveKey] = 1
		ch.Stats[colosseumWinsKey] = 0
		ch.Stats[colosseumLossesKey] = 0
		ch.Stats[colosseumRewardPendingKey] = 0
		ch.Stats[colosseumDailyPurchasesKey]++
		finalCharacter = ch
		return dnfrepo.SaveCharacterFields(ctx, tx.Character, ch, dnfrepo.CharacterFieldStats)
	})
	if err != nil {
		s.logGameEvent(session, "game-pvp-colosseum-purchase-error", "error", err)
		return s.sendGameUpperFailure(session, 526, 1)
	}
	if alreadyActive {
		// 角色已购票且尚未领奖：重推 op609 同步客户端状态为 state=1，不再重复扣费或伪造 name_10156734 提示。
		_ = s.sendCurrentPVPColosseumState(session, finalCharacter)
		var failBody [4]byte
		return s.sendGameUpperRawClass(session, 526, append([]byte{0, 1}, failBody[:]...), 1)
	}
	if limitReached {
		s.sendPVPSystemNotice(session, fmt.Sprintf("今日角斗场入场次数已达上限（%d 次）。", rules.DailyPurchaseLimit))
		var failBody [4]byte
		return s.sendGameUpperRawClass(session, 526, append([]byte{0, 7}, failBody[:]...), 1)
	}
	if insufficientFee {
		s.sendPVPSystemNotice(session, fmt.Sprintf("入场费用不足：需要 1 张[斗兽场入场券]或 %d 个[胜利的证明]。", rules.EmblemCost))
		var missingID [4]byte
		binary.LittleEndian.PutUint32(missingID[:], colosseumTicketFreeID)
		return s.sendGameUpperRawClass(session, 526, append([]byte{0, 0x0A}, missingID[:]...), 1)
	}

	if len(invEntries) > 0 {
		_ = s.sendGameUpperRawClass(session, 14, buildCurrentItemUpdateBody(0, invEntries), 0)
	}
	if emblemsUpdated {
		_ = s.sendCurrentPVPTotalRewards(session, dnfpvp.TotalRewards{Character: finalCharacter})
	}
	_ = s.sendCurrentPVPColosseumState(session, finalCharacter)

	var okBody [8]byte
	binary.LittleEndian.PutUint32(okBody[0:4], consumedItemID)
	binary.LittleEndian.PutUint32(okBody[4:8], consumedCount)
	s.logGameEvent(session, "game-pvp-colosseum-purchase-ok", "item_id", consumedItemID, "count", consumedCount,
		"daily_purchases", finalCharacter.Stats[colosseumDailyPurchasesKey])
	return s.sendGameUpperSuccess(session, 526, okBody[:])
}

// handleCurrentPVPColosseumReward 处理客户端 op527 (0x20F，领取角斗场结算奖励)。
func (s *Service) handleCurrentPVPColosseumReward(session *gameSession, body []byte) error {
	if session == nil || session.selectedCharacterID == 0 {
		return nil
	}
	granted, msg, err := s.claimCurrentPVPColosseumReward(session, false)
	if err != nil {
		s.logGameEvent(session, "game-pvp-colosseum-reward-error", "error", err)
		return nil
	}
	if granted && msg != "" {
		s.sendPVPSystemNotice(session, msg)
	}
	return nil
}

func (s *Service) claimCurrentPVPColosseumReward(session *gameSession, autoFinish bool) (bool, string, error) {
	rules := s.loadCurrentPVPColosseumRules()
	repos, ok := s.repositoryGroup()
	if !ok || repos.CharacterSettlement == nil {
		return false, "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	charIDStr := strconv.Itoa(int(session.selectedCharacterID))
	now := s.gameplayNow()
	placement := s.currentPVPTaskItemPlacement(ctx, repos)

	var rewardTier currentPVPColosseumTierReward
	var updatedCharacter dnfrepo.CharacterRecord
	var grantedStacks map[int16]dnfrepo.ItemStack
	claimed := false

	err := repos.CharacterSettlement.WithinCharacterSettlement(ctx, charIDStr, func(tx dnfrepo.Group) error {
		ch, found, err := tx.Character.Load(ctx, charIDStr)
		if err != nil || !found || ch.AccountID != session.accountID {
			return nil
		}
		if ch.Stats == nil || ch.Stats[colosseumActiveKey] == 0 {
			return nil
		}
		wins := ch.Stats[colosseumWinsKey]
		losses := ch.Stats[colosseumLossesKey]
		if autoFinish && wins < rules.WinFinishCount && losses < rules.LossFinishCount {
			return nil
		}
		tier, exists := rules.Rewards[wins]
		if !exists {
			tier = rules.Rewards[min(max(wins, 0), 10)]
		}
		rewardTier = tier
		ch = dnfrepo.CloneCharacter(ch)
		ch.Stats[dnfpvp.EmblemsKey] += tier.Emblems
		ch.Stats[colosseumActiveKey] = 0
		ch.Stats[colosseumWinsKey] = 0
		ch.Stats[colosseumLossesKey] = 0
		ch.Stats[colosseumRewardPendingKey] = 0

		if tx.Inventory != nil && placement != nil {
			inv, invFound, invErr := tx.Inventory.Load(ctx, charIDStr)
			if invErr == nil && invFound {
				before := dnfrepo.CloneInventory(inv)
				next := dnfrepo.CloneInventory(inv)
				if tier.SealCount > 0 {
					if placed, pErr := placement(next, colosseumSealItemID, tier.SealCount, now); pErr == nil {
						next = placed
					}
				}
				if tier.BoxItemID > 0 && tier.BoxCount > 0 {
					if placed, pErr := placement(next, tier.BoxItemID, tier.BoxCount, now); pErr == nil {
						next = placed
					}
				}
				if saveErr := tx.Inventory.Save(ctx, next); saveErr == nil {
					grantedStacks = diffMainInventoryStacks(before, next)
				}
			}
		}
		updatedCharacter = ch
		claimed = true
		return dnfrepo.SaveCharacterFields(ctx, tx.Character, ch, dnfrepo.CharacterFieldStats)
	})
	if err != nil || !claimed {
		return false, "", err
	}
	_ = s.sendCurrentPVPTotalRewards(session, dnfpvp.TotalRewards{Character: updatedCharacter, Items: grantedStacks})
	_ = s.sendCurrentPVPColosseumState(session, updatedCharacter)
	msg := fmt.Sprintf("角斗场本轮结算完成（%d 胜）：已发放斗兽场印章 x%d、胜利证明 x%d 与奖励礼盒。",
		rewardTier.Wins, rewardTier.SealCount, rewardTier.Emblems)
	s.logGameEvent(session, "game-pvp-colosseum-reward-claimed", "wins", rewardTier.Wins, "seals", rewardTier.SealCount, "emblems", rewardTier.Emblems)
	return true, msg, nil
}

func (s *Service) advanceCurrentPVPColosseumAfterMatch(session *gameSession, won, draw bool) {
	if session == nil || session.selectedCharacterID == 0 || draw {
		return
	}
	rules := s.loadCurrentPVPColosseumRules()
	repos, ok := s.repositoryGroup()
	if !ok || repos.CharacterSettlement == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	charIDStr := strconv.Itoa(int(session.selectedCharacterID))

	var updated dnfrepo.CharacterRecord
	finished := false
	active := false
	_ = repos.CharacterSettlement.WithinCharacterSettlement(ctx, charIDStr, func(tx dnfrepo.Group) error {
		ch, found, err := tx.Character.Load(ctx, charIDStr)
		if err != nil || !found || ch.AccountID != session.accountID || ch.Stats == nil || ch.Stats[colosseumActiveKey] == 0 {
			return nil
		}
		ch = dnfrepo.CloneCharacter(ch)
		if won {
			ch.Stats[colosseumWinsKey]++
		} else {
			ch.Stats[colosseumLossesKey]++
		}
		if ch.Stats[colosseumWinsKey] >= rules.WinFinishCount || ch.Stats[colosseumLossesKey] >= rules.LossFinishCount {
			ch.Stats[colosseumRewardPendingKey] = 1
			finished = true
		}
		active = true
		updated = ch
		return dnfrepo.SaveCharacterFields(ctx, tx.Character, ch, dnfrepo.CharacterFieldStats)
	})
	if !active {
		return
	}
	_ = s.sendCurrentPVPColosseumState(session, updated)
	if finished {
		if granted, msg, err := s.claimCurrentPVPColosseumReward(session, true); err == nil && granted && msg != "" {
			s.sendPVPSystemNotice(session, msg)
		}
	}
}

// grantCurrentPVPWarmupRewards 按 etc/pvp_ref.etc 的 [reward item by warm up step] 与 [pvp warmup reward]
// 在定位赛阶段（1..20场）与完成定级时发放阶段奖励及对应 RP 档位定级礼盒（10093710..10093718）。
func (s *Service) grantCurrentPVPWarmupRewards(session *gameSession, catalog *dnfpvp.Catalog, beforeCert, afterCert, rp int64) {
	if session == nil || catalog == nil || afterCert <= beforeCert {
		return
	}
	var toGrant [][2]int64
	if step, ok := catalog.WarmupStepRewards[afterCert]; ok && step.ItemID > 0 && step.Count > 0 {
		toGrant = append(toGrant, [2]int64{step.ItemID, step.Count})
	}
	warmupTarget := int64(10)
	if catalog.RatingRules != nil && catalog.RatingRules.WarmupGames > 0 {
		warmupTarget = catalog.RatingRules.WarmupGames
	}
	if beforeCert < warmupTarget && afterCert >= warmupTarget {
		if boxID, ok := catalog.WarmupBoxForRP(rp); ok && boxID > 0 {
			toGrant = append(toGrant, [2]int64{boxID, 1})
		}
	}
	if len(toGrant) == 0 {
		return
	}
	repos, ok := s.repositoryGroup()
	if !ok || repos.CharacterSettlement == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	charIDStr := strconv.Itoa(int(session.selectedCharacterID))
	now := s.gameplayNow()
	placement := s.currentPVPTaskItemPlacement(ctx, repos)
	if placement == nil {
		return
	}
	var updatedCharacter dnfrepo.CharacterRecord
	var grantedStacks map[int16]dnfrepo.ItemStack
	err := repos.CharacterSettlement.WithinCharacterSettlement(ctx, charIDStr, func(tx dnfrepo.Group) error {
		ch, found, err := tx.Character.Load(ctx, charIDStr)
		if err != nil || !found || ch.AccountID != session.accountID {
			return nil
		}
		inv, invFound, invErr := tx.Inventory.Load(ctx, charIDStr)
		if invErr != nil || !invFound {
			return invErr
		}
		before := dnfrepo.CloneInventory(inv)
		next := dnfrepo.CloneInventory(inv)
		anyPlaced := false
		for _, pair := range toGrant {
			if placed, pErr := placement(next, pair[0], pair[1], now); pErr == nil {
				next = placed
				anyPlaced = true
			}
		}
		if !anyPlaced {
			return nil
		}
		if err := tx.Inventory.Save(ctx, next); err != nil {
			return err
		}
		grantedStacks = diffMainInventoryStacks(before, next)
		updatedCharacter = ch
		return nil
	})
	if err == nil && len(grantedStacks) > 0 {
		_ = s.sendCurrentPVPTotalRewards(session, dnfpvp.TotalRewards{Character: updatedCharacter, Items: grantedStacks})
		if beforeCert < warmupTarget && afterCert >= warmupTarget {
			s.sendPVPSystemNotice(session, fmt.Sprintf("决斗场定级赛已完成（当前 RP %d），已发放对应段位定级奖励礼盒！", rp))
		}
	}
}

var errColosseumInventoryItemInsufficient = errors.New("insufficient colosseum inventory item")

func consumeColosseumInventoryItem(inv *dnfrepo.InventoryRecord, itemID int64, need int64) ([]currentItemListEntry, error) {
	if inv == nil || itemID <= 0 || need <= 0 {
		return nil, errColosseumInventoryItemInsufficient
	}
	type slotHit struct {
		key   string
		slot  int16
		stack dnfrepo.ItemStack
	}
	hits := make([]slotHit, 0, 4)
	var avail int64
	for key, stack := range inv.Slots {
		listType, slot, ok := parseSceneInventorySlotKey(key)
		if !ok || listType != dnfrepo.MainInventoryListType || slot < 0 || dnfrepo.IsAccountSharedInventorySlot(listType, slot) {
			continue
		}
		if stack.ItemID != itemID || stack.Count <= 0 {
			continue
		}
		hits = append(hits, slotHit{key: key, slot: slot, stack: stack})
		avail += stack.Count
	}
	if avail < need {
		return nil, errColosseumInventoryItemInsufficient
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].slot < hits[j].slot })
	changed := make([]currentItemListEntry, 0, len(hits))
	rem := need
	for _, h := range hits {
		if rem <= 0 {
			break
		}
		take := h.stack.Count
		if take > rem {
			take = rem
		}
		rem -= take
		h.stack.Count -= take
		if h.stack.Count <= 0 {
			delete(inv.Slots, h.key)
			var removed currentItemListEntry
			removed.patchCore(h.slot, math.MaxUint32, 0)
			changed = append(changed, removed)
		} else {
			entry := currentItemListEntryFromStack(dnfrepo.MainInventoryListType, h.slot, h.stack)
			h.stack.RawEntry = append([]byte(nil), entry.data[:]...)
			inv.Slots[h.key] = h.stack
			changed = append(changed, entry)
		}
	}
	return changed, nil
}
