package dnfbridge

import (
	"time"

	"longheng.io/server/internal/modules/dnf/itemtrade"
	"longheng.io/server/internal/modules/dnf/itemtransfer"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

func currentPlayerCrossAccountItemTransferAllowed(def dungeonDropItemDefinition, stack repo.ItemStack, now time.Time) bool {
	if stack.ItemID != int64(def.ItemID) || stack.Count <= 0 ||
		itemtransfer.Restricted(stack, now) ||
		currentPVFItemTargetContainer(def).PetBody || itemtransfer.Token(def.StackableType) == "quest" {
		return false
	}
	if currentTradeProductRestricted(stack) {
		return false
	}
	if def.Kind != dungeonDropItemEquipment && def.Kind != dungeonDropItemStackable {
		return false
	}
	equipment := def.Kind == dungeonDropItemEquipment
	return (!equipment || stack.Count == 1) && itemtransfer.BindingAllowed(def.AttachType, stack, equipment, false, false)
}

func currentOnlineItemTradeSourceAllowed(list byte, slot int16, itemID int64) bool {
	switch list {
	case 0:
		if expected, ok := itemtrade.TradableCrystalSlot(itemID); ok && slot == expected {
			return true
		}
		return slot >= 3 && slot <= 353 && (slot < 177 || slot > 232)
	case 1:
		return slot >= 0 && slot <= 500
	case 7:
		return slot >= currentPVFPetArtifactSlotStart && slot <= currentPVFPetArtifactSlotEnd
	}
	return false
}

func currentOnlineItemTradeAllowed(def dungeonDropItemDefinition, stack repo.ItemStack, list byte, slot int16, count int64, now time.Time) bool {
	return count > 0 && count <= stack.Count &&
		currentOnlineItemTradeSourceAllowed(list, slot, stack.ItemID) &&
		currentPlayerCrossAccountItemTransferAllowed(def, stack, now) &&
		(def.Kind != dungeonDropItemEquipment || count == 1) &&
		(list != 7 || currentPetArtifactTradeAllowed(def, stack))
}
