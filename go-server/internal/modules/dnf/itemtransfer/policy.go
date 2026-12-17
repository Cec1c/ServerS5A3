// Package itemtransfer owns the instance and PVF binding rules shared by
// player mail and cross-account transfer endpoints.
package itemtransfer

import (
	"encoding/binary"
	"strconv"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/itemlock"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

func Token(value string) string {
	return strings.ToLower(strings.TrimSpace(strings.Trim(strings.TrimSpace(value), "[]")))
}

func FirstEquipLocked(stack repo.ItemStack) bool {
	for _, key := range []string{"seal_removed_by_first_equip", "trade_locked_by_first_equip"} {
		value := strings.TrimSpace(stack.Extra[key])
		if value != "" && value != "0" && !strings.EqualFold(value, "false") {
			return true
		}
	}
	return false
}

// Sealed follows equipment regeneration: explicit flags take precedence over
// the current 119-byte row. Bind alone never proves that an item is sealed.
func Sealed(stack repo.ItemStack) bool {
	if FirstEquipLocked(stack) {
		return false
	}
	for _, key := range []string{"seal_flag", "seal"} {
		if value, found := stack.Extra[key]; found {
			flag, err := strconv.ParseUint(strings.TrimSpace(value), 10, 8)
			return err == nil && flag == 1
		}
	}
	return len(stack.RawEntry) == 119 && stack.RawEntry[0x0d] == 1
}

// Expired checks all persisted expiry evidence; a newer projection cannot
// relax an already expired instance. Extra uses the existing unsigned/base-0
// timestamp format, and the current inventory row stores Unix time at 0x38.
func Expired(stack repo.ItemStack, now time.Time) bool {
	if !stack.ExpireAt.IsZero() && !stack.ExpireAt.After(now) {
		return true
	}
	for _, key := range []string{"expire_time", "expire_unix"} {
		value, err := strconv.ParseUint(strings.TrimSpace(stack.Extra[key]), 0, 64)
		if err == nil && value != 0 && now.Unix() >= 0 && value <= uint64(now.Unix()) {
			return true
		}
	}
	if len(stack.RawEntry) == 119 {
		value := binary.LittleEndian.Uint32(stack.RawEntry[0x38:0x3c])
		return value != 0 && int64(value) <= now.Unix()
	}
	return false
}

func Restricted(stack repo.ItemStack, now time.Time) bool {
	return itemlock.IsLockedAt(stack, now) || Expired(stack, now) ||
		strings.TrimSpace(stack.Extra["trade_restriction"]) == "1" || FirstEquipLocked(stack)
}

// BindingAllowed combines template and instance constraints. Instance metadata
// may add account or sealing requirements, but cannot remove either one or
// override a template that forbids transfer. Mail permits historically sealed
// free equipment carrying Bind=true; ordinary cross-account trade does not.
func BindingAllowed(attach string, stack repo.ItemStack, equipment, sameAccount, allowFreeSealed bool) bool {
	account, sealing := false, false
	for i, value := range []string{attach, stack.Extra["attach_type"]} {
		value = Token(value)
		if i == 1 && strings.TrimSpace(stack.Extra["attach_type"]) == "" {
			continue
		}
		switch value {
		case "free":
		case "account":
			account = true
		case "sealing":
			sealing = true
		default:
			return false
		}
	}
	if account && !sameAccount {
		return false
	}
	if sealing {
		return equipment && Sealed(stack)
	}
	if account {
		return true
	}
	return !stack.Bind || allowFreeSealed && equipment && Sealed(stack)
}
