package mail

import (
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/itemtransfer"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

func validateSendAttachment(senderAccount, recipientAccount string, req SendAttachment, stack repo.ItemStack, res alignedcmd.MailboxItemResolution, now time.Time) error {
	allowedSource := false
	switch req.ListType {
	case 0:
		allowedSource = req.SlotIndex >= 3 && req.SlotIndex <= 353 && (req.SlotIndex < 177 || req.SlotIndex > 232)
	case 1:
		allowedSource = req.SlotIndex >= 0 && req.SlotIndex <= 500
	case 7:
		allowedSource = req.SlotIndex >= 140
	}
	if !allowedSource || req.Count == 0 || stack.Count <= 0 || itemtransfer.Restricted(stack, now) ||
		itemtransfer.Token(res.StackableType) == "quest" || res.PetBody {
		return ErrMailboxAssetMismatch
	}
	if repo.IsPVPPrivateInitialEquipmentSource(stack.Extra["source"]) {
		return ErrMailboxAssetMismatch
	}
	for _, content := range res.ImpossibleContents {
		if token := itemtransfer.Token(content); token == "mail" || token == "post" {
			return ErrMailboxAssetMismatch
		}
	}
	equipment := res.Kind == "equipment"
	if equipment && (req.Count != 1 || stack.Count != 1) {
		return ErrMailboxAssetMismatch
	}
	senderAccount, recipientAccount = strings.TrimSpace(senderAccount), strings.TrimSpace(recipientAccount)
	sameAccount := senderAccount != "" && senderAccount == recipientAccount
	if !itemtransfer.BindingAllowed(res.AttachType, stack, equipment, sameAccount, true) {
		return ErrMailboxAssetMismatch
	}
	return nil
}
