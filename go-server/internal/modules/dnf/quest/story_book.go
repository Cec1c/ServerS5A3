package quest

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

const storyBookMetadataKey = "story_books_v1"

var ErrStoryBookUnavailable = errors.New("story book unavailable")

// The account owns the collection. Character fields identify the reader who
// unlocked each entry, even when a different character completes it.
type StoryBookEntry struct {
	QuestID         int64  `json:"quest_id"`
	Cleared         bool   `json:"is_cleared"`
	ServerID        byte   `json:"server_id"`
	CharacterNumber uint32 `json:"charac_no"`
	CharacterName   string `json:"charac_name"`
}

type StoryBooks []StoryBookEntry

func (books StoryBooks) find(id int64) *StoryBookEntry {
	for i := range books {
		if books[i].QuestID == id {
			return &books[i]
		}
	}
	return nil
}

func (books StoryBooks) pending(id int64) bool {
	entry := books.find(id)
	return entry != nil && !entry.Cleared
}

func decodeStoryBooks(raw string) (StoryBooks, error) {
	books := StoryBooks{}
	if raw == "" {
		return books, nil
	}
	if err := json.Unmarshal([]byte(raw), &books); err != nil {
		return nil, err
	}
	if books == nil {
		return nil, ErrStoryBookUnavailable
	}
	seen := make(map[int64]bool, len(books))
	for _, book := range books {
		if book.QuestID <= 0 || book.QuestID > math.MaxUint16 || seen[book.QuestID] || book.CharacterNumber == 0 {
			return nil, ErrStoryBookUnavailable
		}
		seen[book.QuestID] = true
	}
	return books, nil
}

func LoadStoryBooks(ctx context.Context, accounts repo.AccountRepository, id string) (StoryBooks, error) {
	if accounts == nil || id == "" {
		return nil, ErrStoryBookUnavailable
	}
	a, found, err := repo.LoadAccountMetadataOwner(ctx, accounts, id, storyBookMetadataKey)
	if err != nil {
		return nil, err
	}
	if !found || a.AccountID != id {
		return nil, ErrStoryBookUnavailable
	}
	return decodeStoryBooks(a.Metadata[storyBookMetadataKey])
}

// Called only inside the character settlement that holds the account lock.
// Load the writable record for stores without a narrow metadata writer.
func updateStoryBooks(ctx context.Context, accounts repo.AccountRepository, id string, now time.Time, change func(StoryBooks) (StoryBooks, error)) (StoryBooks, error) {
	if accounts == nil || id == "" {
		return nil, ErrStoryBookUnavailable
	}
	a, found, err := accounts.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	if !found || a.AccountID != id {
		return nil, ErrStoryBookUnavailable
	}
	books, err := decodeStoryBooks(a.Metadata[storyBookMetadataKey])
	if err != nil {
		return nil, err
	}
	books, err = change(books)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(books)
	if err != nil {
		return nil, err
	}
	if err := repo.SaveAccountMetadataEntry(ctx, accounts, a, storyBookMetadataKey, string(raw), now); err != nil {
		return nil, err
	}
	return books, nil
}

func clearStoryBook(ctx context.Context, accounts repo.AccountRepository, id string, questID int64, now time.Time) (StoryBooks, error) {
	return updateStoryBooks(ctx, accounts, id, now, func(books StoryBooks) (StoryBooks, error) {
		book := books.find(questID)
		if book == nil || book.Cleared {
			return nil, ErrFinishQuestNotPending
		}
		book.Cleared = true
		return books, nil
	})
}

type StoryBookUse struct {
	AccountID                     string
	CharacterID                   uint16
	ServerID                      byte
	Slot                          int16
	ItemID, QuestID, MinimumLevel int64
	Now                           time.Time
	Expired                       func(repo.ItemStack, time.Time) bool
}

func (o *Owner) UseStoryBook(ctx context.Context, catalog *Catalog, in StoryBookUse) (StoryBooks, error) {
	if o.repositories.CharacterSettlement == nil || catalog == nil || !catalog.IsStoryBookQuest(in.QuestID) ||
		in.QuestID <= 0 || in.QuestID > math.MaxUint16 || in.CharacterID == 0 || in.AccountID == "" ||
		in.ItemID <= 0 || in.Slot < 0 || repo.IsAccountSharedInventorySlot(0, in.Slot) || in.Now.IsZero() || in.Expired == nil {
		return nil, ErrStoryBookUnavailable
	}
	id := strconv.Itoa(int(in.CharacterID))
	var committed StoryBooks
	err := o.repositories.CharacterSettlement.WithinCharacterSettlement(ctx, id, func(tx repo.Group) error {
		if tx.Character == nil || tx.Inventory == nil {
			return ErrOwnerUnavailable
		}
		ch, found, err := tx.Character.Load(ctx, id)
		if err != nil {
			return err
		}
		if !found || ch.CharacterID != id || ch.AccountID != in.AccountID || ch.Level <= 0 || int64(ch.Level) < in.MinimumLevel || ch.Stats["delete_flag"] != 0 {
			return ErrStoryBookUnavailable
		}
		inv, found, err := tx.Inventory.Load(ctx, id)
		if err != nil {
			return err
		}
		if !found || inv.CharacterID != id {
			return ErrStoryBookUnavailable
		}
		inv = repo.CloneInventory(inv)
		key := "0:" + strconv.Itoa(int(in.Slot))
		stack := inv.Slots[key]
		if stack.ItemID != in.ItemID || stack.Count <= 0 || stack.Count > math.MaxInt32 || in.Expired(stack, in.Now) {
			return ErrStoryBookUnavailable
		}
		committed, err = updateStoryBooks(ctx, tx.Account, in.AccountID, in.Now, func(books StoryBooks) (StoryBooks, error) {
			if books.find(in.QuestID) != nil {
				return nil, ErrStoryBookUnavailable
			}
			return append(books, StoryBookEntry{QuestID: in.QuestID, ServerID: in.ServerID, CharacterNumber: uint32(in.CharacterID), CharacterName: ch.Name}), nil
		})
		if err != nil {
			return err
		}
		stack.Count--
		if stack.Count == 0 {
			delete(inv.Slots, key)
		} else {
			inv.Slots[key] = finishStackWithUpdatedCount(stack, uint16(in.Slot), stack.ItemID, stack.Count)
		}
		inv.UpdatedAt = in.Now
		return repo.SaveInventoryFields(ctx, tx.Inventory, inv, repo.InventoryFieldSlots)
	})
	if err != nil {
		return nil, err
	}
	return committed, nil
}
