package dnfbridge

import (
	"longheng.io/server/internal/modules/dnf/itemtransfer"
	r "longheng.io/server/internal/modules/dnf/repository"
)

// Both the preview and authoritative exchange resolver apply the same rule.
// Pet bodies and food remain outside this artifact-only extension.
func currentPetArtifactTradeAllowed(def dungeonDropItemDefinition, stack r.ItemStack) bool {
	if !currentPVFItemTargetContainer(def).PetArtifact || stack.ItemID != int64(def.ItemID) || stack.Count != 1 || itemtransfer.FirstEquipLocked(stack) {
		return false
	}
	switch normalizeMagicBoxPVFType(def.AttachType) {
	case "free":
		return !stack.Bind
	case "sealing":
		return itemtransfer.Sealed(stack)
	}
	return false
}
