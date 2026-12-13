package guild

import (
	"context"
	"errors"
	"fmt"
	"longheng.io/server/internal/modules/dnf/itemlock"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

var (
	// ErrExperienceBookRejected is returned when the book cannot be consumed.
	ErrExperienceBookRejected = errors.New("guild experience book was rejected")
	// ErrExperienceBookMaxLevel is returned when the guild already sits at the
	// top of the ladder and the granted experience would be wasted.
	ErrExperienceBookMaxLevel = errors.New("guild experience is already at the maximum level")
	// ErrExperienceBookItemMismatch is returned when the source slot does not
	// hold the exact stackable the request claims.
	ErrExperienceBookItemMismatch = errors.New("guild experience book source row does not match the request")
)

const guildLevelLadderEnv = "DNFBRIDGE_GUILD_LEVEL_LADDER"

func guildLevelLadder() ([]uint32, error) {
	parts := strings.Split(os.Getenv(guildLevelLadderEnv), ",")
	if len(parts) < 2 || len(parts) > math.MaxUint16 {
		return nil, ErrExperienceBookRejected
	}
	ladder := make([]uint32, 0, len(parts))
	for i, part := range parts {
		value, err := strconv.ParseUint(strings.TrimSpace(part), 10, 32)
		if err != nil || i == 0 && value != 0 || i > 0 && uint32(value) <= ladder[i-1] {
			return nil, ErrExperienceBookRejected
		}
		ladder = append(ladder, uint32(value))
	}
	return ladder, nil
}

func guildLevelForExperience(experience uint32, ladder []uint32) uint16 {
	return uint16(sort.Search(len(ladder), func(i int) bool { return ladder[i] > experience }))
}

// ExperienceBookCommand describes one guild experience book use.
type ExperienceBookCommand struct {
	Owner           dnfrepo.GuildOwner
	SourceListType  byte
	SourceSlotIndex int16
	ItemID          int64
	Amount          uint32
	Now             time.Time
	ProjectStack    func(dnfrepo.ItemStack) (dnfrepo.ItemStack, error)
}

// ExperienceBookResult reports the committed guild ledger movement.
type ExperienceBookResult struct {
	GuildID          uint32
	GuildName        string
	RemainingCount   int64
	ExperienceBefore uint32
	ExperienceAfter  uint32
	LevelBefore      uint16
	LevelAfter       uint16
}

// UseExperienceBook consumes one guild experience book and adds its value to
// the member's guild ledger inside the shared guild transaction. The item
// decrement, the guild experience and the derived level commit atomically; a
// guild that already reached the ladder top is rejected before the item is
// touched so nothing is silently wasted.
func UseExperienceBook(ctx context.Context, uow dnfrepo.GuildUnitOfWork, cmd ExperienceBookCommand) (ExperienceBookResult, error) {
	var result ExperienceBookResult
	inventoryUOW, ok := uow.(dnfrepo.GuildInventoryUnitOfWork)
	if !ok || inventoryUOW == nil {
		return result, dnfrepo.ErrGuildTransaction
	}
	command := cmd.Owner
	if command.CharacterID == "" || command.AccountID == "" || cmd.ItemID < 1200 || cmd.ItemID > 1202 || cmd.Amount == 0 || cmd.Now.IsZero() || cmd.SourceListType != dnfrepo.MainInventoryListType || cmd.SourceSlotIndex < 0 {
		return result, ErrExperienceBookRejected
	}
	ladder, err := guildLevelLadder()
	if err != nil {
		return result, err
	}
	now := cmd.Now.UTC()
	slotKey := strconv.Itoa(int(cmd.SourceListType)) + ":" + strconv.FormatInt(int64(cmd.SourceSlotIndex), 10)

	err = inventoryUOW.WithinGuildInventory(ctx, command, func(tx dnfrepo.Group) error {
		actor, found, err := tx.Character.Load(ctx, command.CharacterID)
		if err != nil {
			return err
		}
		if !found || actor.CharacterID != command.CharacterID || actor.AccountID != command.AccountID || actor.Stats["delete_flag"] != 0 {
			return ErrCharacterNotFound
		}
		registry, err := Load(ctx, tx.Settings)
		if err != nil {
			return err
		}
		g, _, memberFound := registry.GuildForOwner(command)
		if !memberFound {
			return ErrNotMember
		}
		if g.Experience >= ladder[len(ladder)-1] {
			return ErrExperienceBookMaxLevel
		}
		if g.Level != guildLevelForExperience(g.Experience, ladder) {
			return ErrExperienceBookRejected
		}
		inventory, inventoryFound, err := tx.Inventory.Load(ctx, command.CharacterID)
		if err != nil {
			return err
		}
		if !inventoryFound {
			return fmt.Errorf("%w: character=%s", ErrExperienceBookRejected, command.CharacterID)
		}
		stack, stackFound := inventory.Slots[slotKey]
		if !stackFound || stack.Count <= 0 || stack.Count > math.MaxInt32 || stack.ItemID != cmd.ItemID || itemlock.IsLockedAt(stack, now) || !stack.ExpireAt.IsZero() && !now.Before(stack.ExpireAt) {
			return fmt.Errorf("%w: slot=%s", ErrExperienceBookItemMismatch, slotKey)
		}

		if cmd.ProjectStack != nil {
			stack, err = cmd.ProjectStack(stack)
			if err != nil {
				return err
			}
		}
		if !stack.ExpireAt.IsZero() && !now.Before(stack.ExpireAt) {
			return ErrExperienceBookItemMismatch
		}

		before := g.Experience
		after := uint32(min(uint64(before)+uint64(cmd.Amount), uint64(ladder[len(ladder)-1])))
		levelBefore := g.Level
		levelAfter := guildLevelForExperience(after, ladder)

		remaining := stack.Count - 1
		if remaining == 0 {
			delete(inventory.Slots, slotKey)
		} else {
			updated := stack
			updated.RawEntry = append([]byte(nil), stack.RawEntry...)
			updated.Extra = cloneStringMap(stack.Extra)
			updated.Count = remaining
			inventory.Slots[slotKey] = updated
		}
		inventory.UpdatedAt = now
		if err = dnfrepo.SaveInventoryFields(ctx, tx.Inventory, inventory, dnfrepo.InventoryFieldSlots); err != nil {
			return err
		}

		g.Experience = after
		g.Level = levelAfter
		g.UpdatedAt = now
		if err = Save(ctx, tx.Settings, registry, now); err != nil {
			return err
		}
		result = ExperienceBookResult{
			GuildID:          g.ID,
			GuildName:        g.Name,
			RemainingCount:   remaining,
			ExperienceBefore: before,
			ExperienceAfter:  after,
			LevelBefore:      levelBefore,
			LevelAfter:       levelAfter,
		}
		return nil
	})
	if err != nil {
		return ExperienceBookResult{}, err
	}
	return result, nil
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
