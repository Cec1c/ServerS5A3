package experienceitem

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/pvf"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// pvpBookUseWav identifies the duel experience books
// (stackable/10093001/10093724.stk and the sibling pvp_point1..3.stk rows).
const pvpBookUseWav = "ABILITY_UP_ITEM"

// pvpBookExplainPattern matches the CN explain line of those books:
// "增加50000点决斗经验值。"
var pvpBookExplainPattern = regexp.MustCompile(`增加\s*([0-9]{1,9})\s*点决斗经验值`)

// PVP ledger stat keys, mirrored from modules/dnf/pvp.
const (
	pvpExperienceKey = "pvp_experience"
	pvpGradeKey      = "pvp_grade"
	pvpMaxGradeKey   = "pvp_max_grade"
)

// ParsePVPBook recognizes the duel experience book family.
//
// Like the classic character books these carry no [increase status type]
// section, so ENUM_CMDPACKET_INCREASE_STATUS rejected them with the generic
// unknown error. They are distinguished by [use wav] ABILITY_UP_ITEM plus an
// "增加N点决斗经验值" explain line.
func ParsePVPBook(id int64, doc *pvf.Document) (uint32, bool, error) {
	if doc == nil || id <= 0 {
		return 0, false, nil
	}
	wavTokens, found, err := uniqueSectionTokens(doc, "use wav")
	if err != nil || !found || len(wavTokens) != 1 || !isTextToken(wavTokens[0]) {
		return 0, false, nil
	}
	if !strings.EqualFold(strings.TrimSpace(wavTokens[0].Value), pvpBookUseWav) {
		return 0, false, nil
	}
	explain, _ := expBookSectionText(doc, "explain")
	match := pvpBookExplainPattern.FindStringSubmatch(explain)
	if match == nil {
		return 0, false, nil
	}
	value, err := strconv.ParseUint(match[1], 10, 32)
	if err != nil || value == 0 {
		return 0, false, nil
	}
	return uint32(value), true, nil
}

// PVPCommand describes one duel experience book use.
type PVPCommand struct {
	AccountID       string
	CharacterID     string
	SourceListType  byte
	SourceSlotIndex int16
	ItemID          int64
	Amount          uint32
	// Bounds is the PVF-derived duel grade experience ladder
	// (pvp.Catalog.ExperienceBounds); it must start at 0.
	Bounds []uint32
	Now    time.Time
}

// PVPResult describes the committed use.
type PVPResult struct {
	AccountID        string
	CharacterID      string
	SlotIndex        int16
	ItemID           int64
	RemainingCount   int64
	ExperienceBefore int64
	ExperienceAfter  int64
	GradeBefore      int64
	GradeAfter       int64
}

// UsePVPBook consumes one duel experience book inside a single
// character-settlement transaction: the item decrement and the duel
// experience/grade ledger commit together or not at all.
func (o *Owner) UsePVPBook(ctx context.Context, cmd PVPCommand) (PVPResult, error) {
	if o == nil || o.repositories.CharacterSettlement == nil {
		return PVPResult{}, ErrOwnerUnavailable
	}
	accountID := strings.TrimSpace(cmd.AccountID)
	characterID := strings.TrimSpace(cmd.CharacterID)
	if accountID == "" {
		return PVPResult{}, ErrAccountRequired
	}
	if characterID == "" {
		return PVPResult{}, ErrCharacterRequired
	}
	if cmd.ItemID <= 0 || cmd.Amount == 0 {
		return PVPResult{}, fmt.Errorf("%w: item=%d amount=%d", ErrBookInvalid, cmd.ItemID, cmd.Amount)
	}
	if len(cmd.Bounds) < 2 || cmd.Bounds[0] != 0 {
		return PVPResult{}, fmt.Errorf("%w: duel grade ladder", ErrLedgerUnavailable)
	}
	if cmd.SourceSlotIndex < 0 || cmd.SourceListType != dnfrepo.MainInventoryListType {
		return PVPResult{}, fmt.Errorf("%w: list=%d slot=%d", ErrSlotNotFound, cmd.SourceListType, cmd.SourceSlotIndex)
	}
	now := cmd.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	result := PVPResult{
		AccountID:   accountID,
		CharacterID: characterID,
		SlotIndex:   cmd.SourceSlotIndex,
		ItemID:      cmd.ItemID,
	}
	key := strconv.Itoa(int(cmd.SourceListType)) + ":" + strconv.FormatInt(int64(cmd.SourceSlotIndex), 10)
	err := o.repositories.CharacterSettlement.WithinCharacterSettlement(
		ctx,
		characterID,
		func(tx dnfrepo.Group) error {
			character, found, loadErr := tx.Character.Load(ctx, characterID)
			if loadErr != nil {
				return loadErr
			}
			if !found {
				return ErrCharacterNotFound
			}
			if strings.TrimSpace(character.AccountID) != accountID {
				return ErrCharacterOwnerMismatch
			}
			inventory, inventoryFound, loadErr := tx.Inventory.Load(ctx, characterID)
			if loadErr != nil {
				return loadErr
			}
			if !inventoryFound {
				return fmt.Errorf("%w: character=%s", ErrSlotNotFound, characterID)
			}
			stack, stackFound := inventory.Slots[key]
			if !stackFound || stack.Count <= 0 || stack.ItemID != cmd.ItemID {
				return fmt.Errorf("%w: slot=%s", ErrItemMismatch, key)
			}

			before := characterStatValue(character, pvpExperienceKey)
			if before < 0 {
				return fmt.Errorf("%w: %s=%d", ErrLedgerUnavailable, pvpExperienceKey, before)
			}
			top := int64(cmd.Bounds[len(cmd.Bounds)-1])
			after := min(before+int64(cmd.Amount), top)
			persistedGrade := characterStatValue(character, pvpGradeKey)
			gradeBefore := duelGradeFor(cmd.Bounds, before)
			gradeAfter := duelGradeFor(cmd.Bounds, after)

			remaining := stack.Count - 1
			if remaining == 0 {
				delete(inventory.Slots, key)
			} else {
				updated := stack
				updated.RawEntry = append([]byte(nil), stack.RawEntry...)
				updated.Extra = cloneStringMap(stack.Extra)
				updated.Count = remaining
				inventory.Slots[key] = updated
			}
			inventory.UpdatedAt = now
			if saveErr := dnfrepo.SaveInventoryFields(ctx, tx.Inventory, inventory, dnfrepo.InventoryFieldSlots); saveErr != nil {
				return saveErr
			}

			if character.Stats == nil {
				character.Stats = make(map[string]int64, 8)
			}
			character.Stats[pvpExperienceKey] = after
			character.Stats[pvpGradeKey] = gradeAfter
			character.Stats[pvpMaxGradeKey] = max(characterStatValue(character, pvpMaxGradeKey), persistedGrade, gradeAfter)
			character.UpdatedAt = now
			if saveErr := dnfrepo.SaveCharacterFields(ctx, tx.Character, character, dnfrepo.CharacterFieldStats); saveErr != nil {
				return saveErr
			}

			result.RemainingCount = remaining
			result.ExperienceBefore = before
			result.ExperienceAfter = after
			result.GradeBefore = gradeBefore
			result.GradeAfter = gradeAfter
			return nil
		},
	)
	if err != nil {
		return PVPResult{}, err
	}
	return result, nil
}

// duelGradeFor derives the duel grade from the PVF ladder exactly like
// modules/dnf/pvp applyRating: the grade is the highest non-terminal bound the
// experience has reached.
func duelGradeFor(bounds []uint32, experience int64) int64 {
	grade := int64(0)
	for i := len(bounds) - 1; i >= 0; i-- {
		if experience >= int64(bounds[i]) {
			grade = int64(i)
			break
		}
	}
	if grade > int64(len(bounds)-2) {
		grade = int64(len(bounds) - 2)
	}
	return grade
}
