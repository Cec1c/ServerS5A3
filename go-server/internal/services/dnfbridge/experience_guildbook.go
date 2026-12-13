package dnfbridge

import (
	"context"
	"errors"
	"strconv"

	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/experienceitem"
	dnfguild "longheng.io/server/internal/modules/dnf/guild"
	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
)

// tryCurrentGuildExperienceBook consumes one guild experience book
// (stackable/book_expguild*.stk) through ENUM_CMDPACKET_INCREASE_STATUS (op30).
//
// The rows carry no [increase status type] section and are not skill books, so
// the generic route answered 未知错误. The guild ledger lives in the guild
// registry, so the book commits the item decrement and the guild experience in
// the shared guild transaction (modules/dnf/guild.UseExperienceBook).
func (s *Service) tryCurrentGuildExperienceBook(ctx context.Context, p *gameSession, slot int16, itemID int64) (bool, error) {
	if !experienceitem.IsGuildBookItemID(itemID) {
		return false, nil
	}
	items, err := s.currentPVFItemCatalog()
	if err != nil || items == nil || items.source == nil {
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
	amount, recognized, err := experienceitem.ParseGuildBook(itemID, doc)
	if !recognized {
		return false, nil
	}
	reject := func(cause error) (bool, error) {
		return true, s.answerRejectedExperienceItem(p, slot, itemID, "guild_experience_book_rejected", cause)
	}
	if err != nil {
		return reject(err)
	}
	repositories, ok := s.repositoryGroup()
	if !ok || repositories.Inventory == nil || repositories.Character == nil || repositories.Guild == nil {
		return reject(errors.New("increase-status guild book repositories unavailable"))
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
	owner := dnfrepo.GuildOwner{CharacterID: characterID, AccountID: s.accountIDForSession(p)}
	result, err := dnfguild.UseExperienceBook(ctx, repositories.Guild, dnfguild.ExperienceBookCommand{
		Owner:           owner,
		SourceListType:  dnfrepo.MainInventoryListType,
		SourceSlotIndex: slot,
		ItemID:          itemID,
		Amount:          amount,
		Now:             now,
		ProjectStack:    projectCurrentExperienceBookStack(item, now),
	})
	if err != nil {
		return reject(err)
	}
	if err = s.sendGameUpperSuccess(p, 30, successExperienceItemBody(identity.character)); err != nil {
		return true, err
	}
	if err = s.sendSelectedIncrementalItemSlotRefreshes(p, "guild_experience_book", []alignedcmd.ItemSlotRefresh{{
		ListType:  dnfrepo.MainInventoryListType,
		SlotIndex: slot,
	}}); err != nil {
		return true, err
	}
	// The guild window shows level and experience, so refresh the account
	// projection after the commit; a delivery failure must not undo the book.
	if projectionErr := s.sendCurrentGuildAccountProjection(ctx, p); projectionErr != nil {
		s.logGameEvent(p, "game-guild-experience-book-refresh-failed",
			"msg_id", uint16(30),
			"error", projectionErr.Error())
	}
	s.logGameEvent(p, "game-guild-experience-book-committed",
		"msg_id", uint16(30),
		"slot_index", slot,
		"item_id", itemID,
		"book_amount", amount,
		"remaining", result.RemainingCount,
		"guild_id", result.GuildID,
		"guild_name", result.GuildName,
		"experience_before", result.ExperienceBefore,
		"experience_after", result.ExperienceAfter,
		"level_before", result.LevelBefore,
		"level_after", result.LevelAfter,
		"state_source", "runtime_pvf_guild_experience_book_atomic_item_and_guild_ledger")
	return true, nil
}
