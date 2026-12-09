package inventory

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/mileage"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

var ErrMileageItem = errors.New("mileage item contract is invalid")

// MileageItemDefinition is trusted runtime-PVF data for [add mileage] bags,
// never client input.
type MileageItemDefinition struct {
	ItemID         int64
	PVFPath        string
	Amount         uint32
	MinimumLevel   int64
	AllowVillage   bool
	AllowSeriaRoom bool
}

type MileageItemRequest struct {
	AccountID   string
	CharacterID string
	SlotIndex   int16
	Definition  MileageItemDefinition
	// The bridge rechecks its canonical character generation and allowed scene
	// after the transaction has acquired its database locks.
	Revalidate func() bool
}

type MileageItemResult struct {
	Remaining int64
	State     mileage.State
}

// UseMileageItem consumes one physical [add mileage] bag and credits the
// account's mileage ledger in a single atomic transaction.
func (o *Owner) UseMileageItem(ctx context.Context, req MileageItemRequest, now time.Time) (MileageItemResult, error) {
	if o == nil || strings.TrimSpace(req.AccountID) == "" || strings.TrimSpace(req.CharacterID) == "" ||
		req.SlotIndex < 0 || req.Definition.ItemID <= 0 || req.Definition.ItemID > math.MaxUint32 ||
		req.Definition.Amount == 0 || strings.TrimSpace(req.Definition.PVFPath) == "" ||
		req.Definition.MinimumLevel < 0 || req.Revalidate == nil ||
		(!req.Definition.AllowVillage && !req.Definition.AllowSeriaRoom) {
		return MileageItemResult{}, ErrMileageItem
	}
	if o.rentalAssets == nil {
		return MileageItemResult{}, ErrCharacterAssetTxnRequired
	}
	var result MileageItemResult
	err := o.rentalAssets.WithinRentalAssets(ctx, req.AccountID, req.CharacterID, func(
		accounts dnfrepo.AccountRepository,
		characters dnfrepo.CharacterRepository,
		inventories dnfrepo.InventoryRepository,
		_ dnfrepo.EquipmentRepository,
	) error {
		if !req.Revalidate() {
			return ErrMileageItem
		}
		character, found, err := characters.Load(ctx, req.CharacterID)
		if err != nil {
			return err
		}
		if !found || int64(character.Level) < req.Definition.MinimumLevel {
			return ErrMileageItem
		}
		account, found, err := accounts.Load(ctx, req.AccountID)
		if err != nil {
			return err
		}
		if !found {
			return ErrAccountNotFound
		}
		if account.Metadata != nil {
			clonedMeta := make(map[string]string, len(account.Metadata))
			for k, v := range account.Metadata {
				clonedMeta[k] = v
			}
			account.Metadata = clonedMeta
		}
		record, found, err := inventories.Load(ctx, req.CharacterID)
		if err != nil {
			return err
		}
		if !found {
			return ErrInventoryNotFound
		}
		record = dnfrepo.CloneInventory(record)
		key := slotKey(dnfrepo.MainInventoryListType, req.SlotIndex)
		stack, found := record.Slots[key]
		if !found || stack.ItemID != req.Definition.ItemID || stack.Count <= 0 || stack.Count > math.MaxInt32 || (!stack.ExpireAt.IsZero() && !now.Before(stack.ExpireAt)) {
			return ErrMileageItem
		}
		if p := strings.TrimSpace(stack.Extra["pvf_path"]); p != "" && !strings.EqualFold(strings.ReplaceAll(p, "\\", "/"), req.Definition.PVFPath) {
			return ErrMileageItem
		}
		if kind := strings.TrimSpace(stack.Extra["item_kind"]); kind != "" && !strings.EqualFold(kind, "stackable") {
			return ErrMileageItem
		}
		state, err := mileage.GrantItemMileage(&account, req.Definition.Amount)
		if err != nil {
			return err
		}
		stack.Count--
		if stack.Count == 0 {
			delete(record.Slots, key)
		} else {
			updateStackRawAmount(&stack)
			record.Slots[key] = stack
		}
		record.UpdatedAt = now
		account.UpdatedAt = now
		if err := dnfrepo.SaveInventoryFields(ctx, inventories, record, dnfrepo.InventoryFieldSlots); err != nil {
			return err
		}
		if err := accounts.Save(ctx, account); err != nil {
			return err
		}
		if !req.Revalidate() {
			return ErrMileageItem
		}
		result = MileageItemResult{Remaining: stack.Count, State: state}
		return nil
	})
	if err != nil {
		return MileageItemResult{}, err
	}
	return result, nil
}
