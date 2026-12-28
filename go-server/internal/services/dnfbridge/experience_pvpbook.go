package dnfbridge

import (
	"context"
	"errors"
	"longheng.io/server/internal/modules/dnf/itemexpiration"
	"strconv"
	"strings"
	"time"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/experienceitem"
	dnfpvp "longheng.io/server/internal/modules/dnf/pvp"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// tryCurrentPVPExperienceBook handles the verified duel experience book on op30.
func (s *Service) tryCurrentPVPExperienceBook(ctx context.Context, p *gameSession, slot int16, itemID int64) (bool, error) {
	if !experienceitem.IsPVPBook(itemID) {
		return false, nil
	}
	reject := func(cause error) (bool, error) {
		return true, s.answerRejectedExperienceItem(p, slot, itemID, "pvp_experience_book_rejected", cause)
	}
	items, err := s.currentPVFItemCatalog()
	if err != nil || items == nil || items.source == nil {
		return reject(errors.New("duel book catalog unavailable"))
	}
	item, err := items.ResolveItem(uint32(itemID))
	if err != nil || item.Kind != dungeonDropItemStackable {
		return reject(experienceitem.ErrBookInvalid)
	}
	doc, err := parseDungeonCardPVFDocument(items.source, item.PVFPath)
	if err != nil {
		return reject(err)
	}
	amount, recognized, err := experienceitem.ParsePVPBook(itemID, doc)
	if err != nil {
		return reject(err)
	}
	if !recognized {
		return reject(experienceitem.ErrBookInvalid)
	}
	// Total Match uses a separate three-actor certification. Do not debit
	// a solo book in that mode or manufacture a partial team snapshot.
	if currentPVPMatchingGameType(p) == 7 {
		return reject(errors.New("duel book unavailable in total match"))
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
	identity, bound := s.boundGameSessionCharacterSnapshot(p)
	if !bound || identity.generation == 0 {
		return reject(errors.New("experience book character is not bound"))
	}
	release, err := s.reserveCurrentGuildParticipants(ctx, []boundGameSessionCharacter{identity})
	if err != nil {
		return reject(err)
	}
	defer release()
	now := s.gameplayNow().UTC()
	characterID := strconv.Itoa(int(identity.character))
	result, err := owner.UsePVPBook(ctx, experienceitem.PVPCommand{
		SyncGrade:       s.syncCurrentPVPRank,
		AccountID:       s.accountIDForSession(p),
		CharacterID:     characterID,
		SourceListType:  dnfrepo.MainInventoryListType,
		SourceSlotIndex: slot,
		ItemID:          itemID,
		Amount:          amount,
		Bounds:          catalog.ExperienceBounds,
		Now:             now,
		ProjectStack:    projectCurrentExperienceBookStack(item, now),
	})
	if err != nil {
		return reject(err)
	}
	if err = s.sendGameUpperSuccess(p, 30, successExperienceItemBody(identity.character)); err != nil {
		return true, err
	}
	if err = s.sendSelectedIncrementalItemSlotRefreshes(p, "pvp_experience_book", []alignedcmd.ItemSlotRefresh{{
		ListType:  dnfrepo.MainInventoryListType,
		SlotIndex: slot,
	}}); err != nil {
		return true, err
	}
	// Refresh only the committed duel ledger. Daily preparation also grants
	// mission items, which must never run as a side effect of a book.
	before := uint32(result.GradeBefore)
	body, err := buildCurrentPVPCertification(dnfpvp.Snapshot{Character: result.Character, BeforeGrade: &before}, catalog)
	if err != nil {
		return true, err
	}
	if err = s.sendGameUpperRawClass(p, 48, body, 0); err != nil {
		return true, err
	}
	if result.GradeBefore != result.GradeAfter {
		if err := s.sendCurrentPVPGradeRefresh(p, result.Character); err != nil {
			return true, err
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

func projectCurrentExperienceBookStack(item dungeonDropItemDefinition, now time.Time) func(dnfrepo.ItemStack) (dnfrepo.ItemStack, error) {
	return func(stack dnfrepo.ItemStack) (dnfrepo.ItemStack, error) {
		if path := strings.TrimSpace(stack.Extra["pvf_path"]); path != "" && !strings.EqualFold(strings.ReplaceAll(path, "\\", "/"), item.PVFPath) {
			return stack, experienceitem.ErrItemMismatch
		}
		if expiry := currentItemListStackExpire(stack); expiry != 0 && now.Unix() >= int64(expiry) {
			return stack, experienceitem.ErrItemMismatch
		}
		if item.DailyDeleteItem {
			_, _, expired, err := itemexpiration.ReconcileDailyDelete(stack, now)
			if err != nil {
				return stack, err
			}
			if expired {
				return stack, experienceitem.ErrItemMismatch
			}
		}
		stack, _ = applyCurrentPVFItemExpirationAt(stack, item, now)
		if item.UsablePeriodDays > 0 && stack.ExpireAt.IsZero() {
			return stack, experienceitem.ErrItemMismatch
		}
		return stack, nil
	}
}
