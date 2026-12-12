package guild

import (
	"context"
	"errors"
	"fmt"
	"os"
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

// guildLevelLadderEnv optionally overrides the cumulative experience ladder.
// Value is a comma separated list of cumulative thresholds starting at the
// first level (always 0), e.g. "0,50000,200000,450000".
const guildLevelLadderEnv = "DNFBRIDGE_GUILD_LEVEL_LADDER"

// guildExperienceStep is the per-level growth of the built-in ladder:
// threshold(level) = step * (level-1)², so level 2 needs 1,000 and the
// seventeenth level needs 256,000 cumulative experience.
const guildExperienceStep = 1000

// GuildMaxLevel is the built-in ladder depth. The runtime PVF has no guild
// level table, so the server owns this number and it stays configurable
// through DNFBRIDGE_GUILD_LEVEL_LADDER.
const GuildMaxLevel = uint16(17)

var defaultGuildLevelLadder = buildGuildLevelLadder(GuildMaxLevel)

func buildGuildLevelLadder(max uint16) []uint32 {
	ladder := make([]uint32, 0, max)
	for level := uint16(1); level <= max; level++ {
		step := int64(level) - 1
		ladder = append(ladder, uint32(int64(guildExperienceStep)*step*step))
	}
	return ladder
}

// GuildLevelLadder returns the cumulative experience thresholds (index 0 is
// level 1). DNFBRIDGE_GUILD_LEVEL_LADDER overrides the built-in ladder when it
// parses as a strictly increasing list that starts at 0.
func GuildLevelLadder() []uint32 {
	raw := strings.TrimSpace(os.Getenv(guildLevelLadderEnv))
	if raw == "" {
		return defaultGuildLevelLadder
	}
	parts := strings.Split(raw, ",")
	if len(parts) < 2 {
		return defaultGuildLevelLadder
	}
	ladder := make([]uint32, 0, len(parts))
	for _, part := range parts {
		value, err := strconv.ParseUint(strings.TrimSpace(part), 10, 32)
		if err != nil {
			return defaultGuildLevelLadder
		}
		if len(ladder) > 0 && uint32(value) <= ladder[len(ladder)-1] {
			return defaultGuildLevelLadder
		}
		ladder = append(ladder, uint32(value))
	}
	if ladder[0] != 0 {
		return defaultGuildLevelLadder
	}
	return ladder
}

// LevelForExperience returns the level reached by the given cumulative guild
// experience. The level never exceeds the ladder depth.
func LevelForExperience(experience uint32, ladder []uint32) uint16 {
	if len(ladder) == 0 {
		ladder = defaultGuildLevelLadder
	}
	level := uint16(0)
	for i := len(ladder) - 1; i >= 0; i-- {
		if experience >= ladder[i] {
			level = uint16(i) + 1
			break
		}
	}
	if level == 0 {
		level = 1
	}
	return level
}

// LevelFloor returns the cumulative experience that opens the given level.
func LevelFloor(level uint16, ladder []uint32) uint32 {
	if len(ladder) == 0 {
		ladder = defaultGuildLevelLadder
	}
	if level < 1 {
		level = 1
	}
	if int(level) > len(ladder) {
		level = uint16(len(ladder))
	}
	return ladder[level-1]
}

// ExperienceBookCommand describes one guild experience book use.
type ExperienceBookCommand struct {
	Owner           dnfrepo.GuildOwner
	AccountID       string
	CharacterID     string
	SourceListType  byte
	SourceSlotIndex int16
	ItemID          int64
	Amount          uint32
	Now             time.Time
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
	Ladder           []uint32
}

// UseExperienceBook consumes one guild experience book and adds its value to
// the member's guild ledger inside the shared guild transaction. The item
// decrement, the guild experience and the derived level commit atomically; a
// guild that already reached the ladder top is rejected before the item is
// touched so nothing is silently wasted.
func UseExperienceBook(ctx context.Context, uow dnfrepo.GuildUnitOfWork, cmd ExperienceBookCommand) (ExperienceBookResult, error) {
	var result ExperienceBookResult
	if uow == nil {
		return result, ErrRepositoryUnavailable
	}
	var command dnfrepo.GuildOwner
	if cmd.Owner.CharacterID == "" || cmd.Owner.AccountID == "" || cmd.ItemID <= 0 || cmd.Amount == 0 || cmd.Now.IsZero() {
		return result, ErrExperienceBookRejected
	}
	command = cmd.Owner
	if strings.TrimSpace(cmd.AccountID) != strings.TrimSpace(command.AccountID) {
		return result, ErrExperienceBookRejected
	}
	if strings.TrimSpace(cmd.CharacterID) != strings.TrimSpace(command.CharacterID) {
		return result, ErrExperienceBookRejected
	}
	ladder := GuildLevelLadder()
	now := cmd.Now.UTC()
	slotKey := strconv.Itoa(int(cmd.SourceListType)) + ":" + strconv.FormatInt(int64(cmd.SourceSlotIndex), 10)

	err := Update(ctx, uow, []dnfrepo.GuildOwner{command}, now, func(tx dnfrepo.Group, r *Registry) error {
		actor, found, err := tx.Character.Load(ctx, command.CharacterID)
		if err != nil {
			return err
		}
		if !found || actor.AccountID != command.AccountID || actor.Stats["delete_flag"] != 0 {
			return ErrCharacterNotFound
		}
		g, member, memberFound := r.GuildForOwner(command)
		if !memberFound {
			return ErrNotMember
		}
		if member.AccountID != command.AccountID {
			return ErrNotMember
		}
		if g.Level >= uint16(len(ladder)) && g.Experience >= ladder[len(ladder)-1] {
			return ErrExperienceBookMaxLevel
		}
		inventory, inventoryFound, err := tx.Inventory.Load(ctx, command.CharacterID)
		if err != nil {
			return err
		}
		if !inventoryFound {
			return fmt.Errorf("%w: character=%s", ErrExperienceBookRejected, command.CharacterID)
		}
		stack, stackFound := inventory.Slots[slotKey]
		if !stackFound || stack.Count <= 0 || stack.ItemID != cmd.ItemID {
			return fmt.Errorf("%w: slot=%s", ErrExperienceBookItemMismatch, slotKey)
		}

		before := g.Experience
		ceiling := ladder[len(ladder)-1]
		after := before
		if cmd.Amount > 0 {
			if uint64(before)+uint64(cmd.Amount) > uint64(ceiling) {
				after = ceiling
			} else {
				after = before + cmd.Amount
			}
		}
		levelBefore := LevelForExperience(before, ladder)
		levelAfter := LevelForExperience(after, ladder)
		if g.Level > levelBefore {
			levelBefore = g.Level
		}
		if levelAfter < levelBefore {
			levelAfter = levelBefore
		}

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
		result = ExperienceBookResult{
			GuildID:          g.ID,
			GuildName:        g.Name,
			RemainingCount:   remaining,
			ExperienceBefore: before,
			ExperienceAfter:  after,
			LevelBefore:      levelBefore,
			LevelAfter:       levelAfter,
			Ladder:           ladder,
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
