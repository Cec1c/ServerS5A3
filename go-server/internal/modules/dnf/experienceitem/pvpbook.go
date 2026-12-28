package experienceitem

import (
	"context"
	"fmt"
	"longheng.io/server/internal/modules/dnf/itemlock"
	"longheng.io/server/internal/modules/dnf/pvp"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/pvf"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

const PVPBookItemID = 10093724

var pvpBooks = map[int64]struct {
	path   string
	amount uint32
}{
	1121:     {"stackable/pvp_point1.stk", 1000},
	1122:     {"stackable/pvp_point2.stk", 10000},
	1123:     {"stackable/pvp_point3.stk", 100000},
	10093708: {"stackable/10093001/10093708.stk", 8000},
	10093709: {"stackable/10093001/10093709.stk", 14000},
	10093719: {"stackable/10093001/10093719.stk", 21000},
	10093720: {"stackable/10093001/10093720.stk", 28000},
	10093721: {"stackable/10093001/10093721.stk", 35000},
	10093722: {"stackable/10093001/10093722.stk", 40000},
	10093723: {"stackable/10093001/10093723.stk", 45000},
	10093724: {"stackable/10093001/10093724.stk", 50000},
}

func IsPVPBook(id int64) bool { _, ok := pvpBooks[id]; return ok }

var pvpBookExplainPattern = regexp.MustCompile(`(?:增加|提升)\s*([0-9]{1,9})\s*点决斗经验值`)

func ParsePVPBook(id int64, doc *pvf.Document) (uint32, bool, error) {
	book, ok := pvpBooks[id]
	if !ok || !matchesBookPath(doc, book.path) || !isPlainExperienceBook(doc) {
		return 0, false, nil
	}
	if !hasBookUseWav(doc, "ABILITY_UP_ITEM") {
		return 0, false, nil
	}
	amount, found := parseBookAmount(doc, pvpBookExplainPattern)
	return amount, found && amount == book.amount, nil
}

func isPlainExperienceBook(doc *pvf.Document) bool {
	stackable, found, err := uniqueSectionTokens(doc, "stackable type")
	if err != nil || !found || !isCapsuleETCVariant(stackable) {
		return false
	}
	for _, name := range []string{"action type", "increase status type"} {
		if _, found, err := uniqueSectionTokens(doc, name); found || err != nil {
			return false
		}
	}
	return true
}

func hasBookUseWav(doc *pvf.Document, expected string) bool {
	wav, found, err := uniqueSectionTokens(doc, "use wav")
	return err == nil && found && len(wav) == 1 && isTextToken(wav[0]) && strings.EqualFold(strings.TrimSpace(wav[0].Value), expected)
}

// PVPCommand describes one duel experience book use.
type PVPCommand struct {
	SyncGrade       pvp.GradeSync
	AccountID       string
	CharacterID     string
	SourceListType  byte
	SourceSlotIndex int16
	ItemID          int64
	Amount          uint32
	// Bounds is the PVF-derived duel grade experience ladder
	// (pvp.Catalog.ExperienceBounds); it must start at 0.
	Bounds       []uint32
	Now          time.Time
	ProjectStack func(dnfrepo.ItemStack) (dnfrepo.ItemStack, error)
}

// PVPResult describes the committed use.
type PVPResult struct {
	Character        dnfrepo.CharacterRecord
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
	if !IsPVPBook(cmd.ItemID) || cmd.Amount != pvpBooks[cmd.ItemID].amount {
		return PVPResult{}, fmt.Errorf("%w: item=%d amount=%d", ErrBookInvalid, cmd.ItemID, cmd.Amount)
	}
	if len(cmd.Bounds) < 2 || cmd.Bounds[0] != 0 || cmd.Bounds[len(cmd.Bounds)-1] > math.MaxInt32 {
		return PVPResult{}, fmt.Errorf("%w: duel grade ladder", ErrLedgerUnavailable)
	}
	for i := 1; i < len(cmd.Bounds); i++ {
		if cmd.Bounds[i] <= cmd.Bounds[i-1] {
			return PVPResult{}, fmt.Errorf("%w: duel grade ladder", ErrLedgerUnavailable)
		}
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
			if strings.TrimSpace(character.AccountID) != accountID || character.Stats["delete_flag"] != 0 {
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
			if !stackFound || stack.Count <= 0 || stack.Count > math.MaxInt32 || stack.ItemID != cmd.ItemID || itemlock.IsLockedAt(stack, now) || !stack.ExpireAt.IsZero() && !now.Before(stack.ExpireAt) {
				return fmt.Errorf("%w: slot=%s", ErrItemMismatch, key)
			}

			if cmd.ProjectStack != nil {
				stack, loadErr = cmd.ProjectStack(stack)
				if loadErr != nil {
					return loadErr
				}
			}
			if !stack.ExpireAt.IsZero() && !now.Before(stack.ExpireAt) {
				return ErrItemMismatch
			}

			top := int64(cmd.Bounds[len(cmd.Bounds)-1])
			before := characterStatValue(character, pvp.ExperienceKey)
			if before < 0 || before >= top {
				return fmt.Errorf("%w: %s=%d", ErrLedgerUnavailable, pvp.ExperienceKey, before)
			}
			after := min(before+int64(cmd.Amount), top)
			persistedGrade := characterStatValue(character, pvp.GradeKey)
			gradeBefore := persistedGrade
			gradeAfter := duelGradeFor(cmd.Bounds, after)
			if gradeAfter < persistedGrade {
				return ErrLedgerUnavailable
			}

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
			character.Stats[pvp.ExperienceKey] = after
			character.Stats[pvp.GradeKey] = gradeAfter
			character.Stats["pvp_max_grade"] = max(characterStatValue(character, "pvp_max_grade"), persistedGrade, gradeAfter)
			character.UpdatedAt = now
			if gradeBefore != gradeAfter && cmd.SyncGrade != nil {
				if err := cmd.SyncGrade(ctx, tx, character, now); err != nil {
					return err
				}
			}
			if saveErr := dnfrepo.SaveCharacterFields(ctx, tx.Character, character, dnfrepo.CharacterFieldStats); saveErr != nil {
				return saveErr
			}

			result.Character = dnfrepo.CloneCharacter(character)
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
