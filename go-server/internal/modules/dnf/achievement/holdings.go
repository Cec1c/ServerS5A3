package achievement

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

var ErrTitleBookFull = errors.New("achievement title book category full")

func holdingProgress(ctx context.Context, tx repo.Group, inventory repo.InventoryRecord, def Definition, now time.Time) ([3]uint16, error) {
	var remaining [3]uint16
	if tx.Character == nil || len(def.Holdings)%2 != 0 {
		return remaining, ErrDefinitionNotFound
	}
	character, found, err := tx.Character.Load(ctx, inventory.CharacterID)
	if err != nil {
		return remaining, err
	}
	if !found || character.Level < def.MinLevel {
		return remaining, ErrCharacterRequired
	}
	var shared repo.AccountInventoryRecord
	for index := 0; index < len(def.Holdings); index += 2 {
		if _, ok := repo.AccountWarehouseSlotForItem(def.Holdings[index]); ok {
			if tx.AccountInventory == nil || character.AccountID == "" {
				return remaining, ErrInventoryNotFound
			}
			shared, _, err = tx.AccountInventory.Load(ctx, character.AccountID)
			if err != nil {
				return remaining, err
			}
			break
		}
	}
	return snapshotRemaining(character, inventory, shared, def, now)
}

func snapshotRemaining(character repo.CharacterRecord, inventory repo.InventoryRecord, shared repo.AccountInventoryRecord, def Definition, now time.Time) ([3]uint16, error) {
	var remaining [3]uint16
	if def.RequiredLevel > 0 || def.DespairFloor > 0 {
		floor := character.Stats["tower_of_despair_highest_cleared"]
		if character.Level < def.RequiredLevel || (def.DespairFloor > 0 && (floor < int64(def.DespairFloor) || floor > 100)) {
			remaining[0] = 1
		}
		return remaining, nil
	}
	if len(def.Holdings) == 0 || len(def.Holdings)%2 != 0 {
		return remaining, ErrDefinitionNotFound
	}
	for index := 0; index < len(def.Holdings); index += 2 {
		id, need := def.Holdings[index], def.Holdings[index+1]
		if id <= 0 || need <= 0 || need > 65535 {
			return remaining, ErrDefinitionNotFound
		}
		slot, account := repo.AccountWarehouseSlotForItem(id)
		slots := inventory.Slots
		if account {
			slots = shared.Slots
		}
		for key, stack := range slots {
			if stack.ItemID != id || stack.Count <= 0 || !strings.HasPrefix(key, "0:") || (!stack.ExpireAt.IsZero() && !stack.ExpireAt.After(now)) {
				continue
			}
			if account && key != repo.AccountSharedInventorySlotKey(slot) {
				continue
			}
			need -= min(need, stack.Count)
			if need == 0 {
				break
			}
		}
		channel := min(index/2, 2)
		remaining[channel] = max(remaining[channel], uint16(need))
	}
	return remaining, nil
}

func (owner *Owner) Reconcile(ctx context.Context, selected uint16, defs []Definition) ([]Definition, error) {
	if selected == 0 {
		return nil, ErrCharacterRequired
	}
	id := strconv.Itoa(int(selected))
	now := time.Now().UTC()
	var granted []Definition
	err := owner.settlements.WithinCharacterSettlement(ctx, id, func(tx repo.Group) error {
		granted = nil
		character, ok, err := tx.Character.Load(ctx, id)
		if err != nil {
			return err
		}
		if !ok || character.CharacterID != id {
			return ErrCharacterRequired
		}
		record, _, err := tx.Quest.Load(ctx, id)
		if err != nil {
			return err
		}
		record = repo.CloneQuest(record)
		record.CharacterID = id
		inventory, ok, err := tx.Inventory.Load(ctx, id)
		if err != nil {
			return err
		}
		if !ok || inventory.CharacterID != id {
			return ErrInventoryNotFound
		}
		inventory = repo.CloneInventory(inventory)
		var account repo.AccountInventoryRecord
		loaded := false
		for _, def := range defs {
			if character.Level < def.MinLevel || record.Progress[int64(def.QuestID)].Status == statusCompleted {
				continue
			}
			if len(def.Holdings) > 0 && !loaded && tx.AccountInventory != nil && character.AccountID != "" {
				account, _, err = tx.AccountInventory.Load(ctx, character.AccountID)
				if err != nil {
					return err
				}
				loaded = true
			}
			left, err := snapshotRemaining(character, inventory, account, def, now)
			if err != nil {
				return err
			}
			if left != [3]uint16{} {
				continue
			}
			if _, err := GrantQuestTitle(&inventory, &record, def, now); err != nil {
				return err
			}
			granted = append(granted, def)
		}
		if len(granted) == 0 {
			return nil
		}
		inventory.UpdatedAt = now
		record.UpdatedAt = now
		if err := repo.SaveQuestFields(ctx, tx.Quest, record, repo.QuestFieldProgress); err != nil {
			return err
		}
		return repo.SaveInventoryFields(ctx, tx.Inventory, inventory, repo.InventoryFieldSlots)
	})
	if err != nil {
		return nil, err
	}
	return granted, nil
}

func GrantQuestTitle(inventory *repo.InventoryRecord, quests *repo.QuestRecord, def Definition, now time.Time) (Result, error) {
	result := Result{CharacterID: inventory.CharacterID, QuestID: def.QuestID, Completed: true}
	if inventory.Slots == nil {
		inventory.Slots = make(map[string]repo.ItemStack)
	}
	if quests.Progress == nil {
		quests.Progress = make(map[int64]repo.QuestState)
	}
	if quests.Progress[int64(def.QuestID)].Status == statusCompleted {
		result.AlreadyCompleted = true
		return result, nil
	}
	grantTitle(inventory, def.Reward, def.QuestID, &result)
	if result.TitleItemID == 0 {
		return Result{}, ErrTitleBookFull
	}
	quests.Progress[int64(def.QuestID)] = repo.QuestState{Status: statusCompleted, UpdatedAt: now}
	return result, nil
}
