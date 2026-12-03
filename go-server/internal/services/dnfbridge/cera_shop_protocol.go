package dnfbridge

import (
	"math"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
)

const (
	// Native client op64 normal-failure codes resolved by 0x02523D00 -> 0x01FC6952:
	//   0x01 -> DSTR 264  (请求购买信息错误)
	//   0x04 -> DSTR 255  (物品栏空间不足)
	//   0x14 -> DSTR 253  (无法购买的物品)
	//   0x71 -> DSTR 46035 (限制购买的物品)
	currentCeraShopPurchaseErrorInvalid       byte = 0x01
	currentCeraShopPurchaseErrorInventoryFull byte = 0x04
	currentCeraShopPurchaseErrorUnavailable   byte = 0x14
	currentCeraShopPurchaseErrorPurchaseLimit byte = 0x71
)

func (s *Service) sendCurrentCeraShopPurchaseFailure(session *gameSession) error {
	return s.sendCurrentCeraShopPurchaseFailureCode(session, currentCeraShopPurchaseErrorInventoryFull)
}

func (s *Service) sendCurrentCeraShopPurchaseFailureCode(session *gameSession, errorCode byte) error {
	return s.sendGameUpperRawClass(
		session,
		uint16(dnfenum.CmdPacketBuyCerashopItem),
		buildCurrentCeraShopPurchaseFailureBodyWithCode(errorCode),
		dnfproto.DefaultChannelClassification,
	)
}

func buildCurrentCeraShopPurchaseSuccessBody(commodityID uint32, bonuses ...currentCeraShopBonusItem) []byte {
	return buildCurrentCeraShopPurchaseSuccessBodyWithCount(commodityID, 0, bonuses...)
}

// buildCurrentCeraShopPurchaseSuccessBodyWithCount keeps the three trailing
// u32 fields zero.  2026-07-25 live evidence: writing the purchased quantity
// into the first trailing u32 hangs the result dialog (client left
// unclickable), so those fields are not the row counts.  Quantity display
// remains an open investigation; the zero shape is the proven safe one.
func buildCurrentCeraShopPurchaseSuccessBodyWithCount(commodityID uint32, count uint32, bonuses ...currentCeraShopBonusItem) []byte {
	_ = count
	var writer packetWriter
	writer.writeByte(1)
	writer.writeByte(0)
	writer.writeInt32(-1) // category=-1: current reader performs a safe full catalog lookup.
	writer.writeUint32(commodityID)
	writer.writeUint32(0)
	writer.writeUint32(0)
	writer.writeUint32(0)
	// Bonus display rows drive the dialog's right-side 商城购物奖励 panel
	// (one-plus-one IPG gifts, e.g. 充满爱慕的信 -> 泰迪礼盒 + 幸运魔锤).
	// Row layout u32 itemID + u32 count.
	writer.writeUint16(uint16(len(bonuses)))
	for _, bonus := range bonuses {
		writer.writeUint32(bonus.ItemID)
		writer.writeUint32(bonus.Count)
	}
	return writer.bytes()
}

func buildCurrentCeraShopPurchaseFailureBody() []byte {
	return buildCurrentCeraShopPurchaseFailureBodyWithCode(currentCeraShopPurchaseErrorInventoryFull)
}

// buildCurrentCeraShopPurchaseFailureBodyWithCode builds the native 23-byte
// op64 normal-failure payload: status(0) + errorCode + callbackFlag(0) +
// five trailing u32 fields read by 0x01FC6952 after 0x02523D00 consumes
// status and errorCode.
func buildCurrentCeraShopPurchaseFailureBodyWithCode(errorCode byte) []byte {
	var writer packetWriter
	writer.writeByte(0)
	writer.writeByte(errorCode)
	writer.writeByte(0)
	writer.writeInt32(-1)
	writer.writeInt32(-1)
	writer.writeUint32(0)
	writer.writeUint32(0)
	writer.writeUint32(0)
	return writer.bytes()
}

func buildCurrentCeraShopBalanceBody(cera int64) []byte {
	return buildCurrentCeraShopWalletBody(cera, 0, 0)
}
func buildCurrentCeraShopWalletBody(cera, token, happy int64) []byte {
	var w packetWriter
	w.writeByte(1)
	for _, v := range []int64{cera, token, happy} {
		if v < 0 {
			v = 0
		}
		if v > math.MaxInt32 {
			v = math.MaxInt32
		}
		w.writeInt32(int(v))
	}
	return w.bytes()
}
