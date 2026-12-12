package dnfbridge

import (
	"context"
	"errors"
	"math"
	"strconv"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/experienceitem"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// tryCurrentPVPExperienceBook consumes one duel experience book
// (stackable/10093001/*.stk, pvp_point*.stk) through op30.
//
// Those books have no [increase status type] section and are not skill books,
// so the generic INCREASE_STATUS route answered 未知错误. The duel experience
// and grade ledger live in character stats (pvp_experience / pvp_grade /
// pvp_max_grade) and are shared with the PVP rating settlement, so the book
// commits through the same character-settlement transaction.
func (s *Service) tryCurrentPVPExperienceBook(ctx context.Context, p *gameSession, slot int16, itemID int64) (bool, error) {
	items, err := s.currentPVFItemCatalog()
	if err != nil || items == nil || items.source == nil || itemID <= 0 || itemID > math.MaxUint32 {
		return false, nil
	}
	item, err := items.ResolveItem(uint32(itemID))
	if err != nil || item.Kind != dungeonDropItemStackable {
		return false, nil
	}
	doc, err := parseDungeonCardPVFDocument(items.source, item.PVFPath)
	if err != nil {
		return false, nil
	}
	amount, recognized, err := experienceitem.ParsePVPBook(itemID, doc)
	if !recognized {
		return false, nil
	}
	reject := func(cause error) (bool, error) {
		return true, s.answerRejectedExperienceItem(p, slot, itemID, "pvp_experience_book_rejected", cause)
	}
	if err != nil {
		return reject(err)
	}
	catalog, err := s.loadPVPDailyCatalog()
	if err != nil {
		return reject(err)
	}
	repositories, ok := s.repositoryGroup()
	if !ok || repositories.Inventory == nil || repositories.Character == nil || repositories.Skill == nil {
		return reject(errors.New("increase-status repositories unavailable"))
	}
	owner, err := experienceitem.NewOwner(repositories)
	if err != nil {
		return reject(err)
	}
	characterID := strconv.Itoa(int(p.selectedCharacterID))
	result, err := owner.UsePVPBook(ctx, experienceitem.PVPCommand{
		AccountID:       s.accountIDForSession(p),
		CharacterID:     characterID,
		SourceListType:  dnfrepo.MainInventoryListType,
		SourceSlotIndex: slot,
		ItemID:          itemID,
		Amount:          amount,
		Bounds:          catalog.ExperienceBounds,
		Now:             s.gameplayNow().UTC(),
	})
	if err != nil {
		return reject(err)
	}
	if err = s.sendGameUpperSuccess(p, 30, successExperienceItemBody(p.selectedCharacterID)); err != nil {
		return true, err
	}
	if err = s.sendSelectedIncrementalItemSlotRefreshes(p, "pvp_experience_book", []alignedcmd.ItemSlotRefresh{{
		ListType:  dnfrepo.MainInventoryListType,
		SlotIndex: slot,
	}}); err != nil {
		return true, err
	}
	character, characterFound, err := repositories.Character.Load(ctx, characterID)
	if err != nil {
		return true, err
	}
	skill, skillFound, err := repositories.Skill.Load(ctx, characterID)
	if err != nil {
		return true, err
	}
	if characterFound && skillFound {
		body := buildCurrentFinishLoadingCharacterStateBody(character, skill.Points)
		if len(body) == currentFinishLoadingCharacterStateBodySize {
			if err = s.sendGameUpperRawClass(p, currentDungeonCharacterStateMsgID, body, 0); err != nil {
				return true, err
			}
		}
	}
	s.logGameEvent(p, "game-pvp-experience-book-committed",
		"msg_id", uint16(30),
		"slot_index", result.SlotIndex,
		"item_id", result.ItemID,
		"book_amount", amount,
		"remaining", result.RemainingCount,
		"experience_before", result.ExperienceBefore,
		"experience_after", result.ExperienceAfter,
		"grade_before", result.GradeBefore,
		"grade_after", result.GradeAfter,
		"state_source", "runtime_pvf_pvp_experience_book_atomic_item_and_duel_ledger")
	return true, nil
}
