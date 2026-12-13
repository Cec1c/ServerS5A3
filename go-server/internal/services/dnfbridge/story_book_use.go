package dnfbridge

import (
	"context"
	"encoding/binary"
	"math"
	"strconv"
	"strings"

	"golang.org/x/text/encoding/simplifiedchinese"
	"longheng.io/server/internal/modules/dnf/alignedcmd"
	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/inventory"
	"longheng.io/server/internal/modules/dnf/pvf"
	"longheng.io/server/internal/modules/dnf/quest"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

const (
	storyBookAction    = 138
	storyBookInfoMsgID = 703
)

// NOTI 703 replaces the entire collection. The native reader copies each
// 48-byte struct verbatim and reads a NUL-terminated CP936 name at +16.
func buildCurrentStoryBookInfo(books quest.StoryBooks) []byte {
	body := make([]byte, 4+48*len(books))
	binary.LittleEndian.PutUint32(body, uint32(len(books)))
	for i, book := range books {
		row := body[4+i*48 : 4+(i+1)*48]
		if book.Cleared {
			row[0] = 1
		}
		binary.LittleEndian.PutUint32(row[4:], uint32(book.QuestID))
		row[8] = book.ServerID
		binary.LittleEndian.PutUint32(row[12:], book.CharacterNumber)
		name, _, _ := strings.Cut(book.CharacterName, "\x00")
		// Transform stops before the first code point that will not fit.
		simplifiedchinese.GBK.NewEncoder().Transform(row[16:47], []byte(name), true)
	}
	return body
}

func (s *Service) sendCurrentStoryBooks(session *gameSession, books quest.StoryBooks) error {
	return s.sendGameUpperRawClass(session, storyBookInfoMsgID, buildCurrentStoryBookInfo(books), 0)
}

func (s *Service) handleCurrentStoryBookUse(session *gameSession, body []byte) (bool, error) {
	if len(body) < 11 || binary.LittleEndian.Uint32(body[7:]) != storyBookAction {
		return false, nil
	}
	op := uint16(dnfenum.CmdPacketUseStackableAction)
	slot := int16(binary.LittleEndian.Uint16(body))
	reject := func(reason any) (bool, error) {
		s.logGameEvent(session, "game-story-book-rejected", "slot", slot, "reason", reason)
		return true, s.sendGameUpperRawClass(session, op, inventory.BuildStackableActionFailure(slot, body[2], storyBookAction, 1), 1)
	}
	quick := slot >= currentDungeonPickupQuickSlotStart && slot <= currentDungeonPickupQuickSlotEnd
	if len(body) != 19 || body[2] != repo.MainInventoryListType || binary.LittleEndian.Uint32(body[3:]) != 0 ||
		binary.LittleEndian.Uint32(body[15:]) != 0 || (!quick && (slot < currentPVFMainConsumableStart || slot > currentPVFMainConsumableEnd)) {
		return reject("invalid_envelope")
	}
	questID := int64(binary.LittleEndian.Uint32(body[11:]))
	identity, bound := s.boundGameSessionCharacterSnapshot(session)
	if !bound || identity.generation == 0 {
		return reject("unbound_character")
	}
	ctx, cancel := context.WithTimeout(context.Background(), createWriteTimeout)
	defer cancel()
	books, err := s.useCurrentStoryBook(ctx, identity, slot, questID)
	if err != nil {
		return reject(err)
	}
	if !s.boundGameSessionCharacterCurrent(identity) {
		return true, nil
	}
	// The op515 success callback looks up questID in the map installed by 703.
	if err := s.sendCurrentStoryBooks(session, books); err != nil {
		return true, err
	}
	if err := s.sendGameUpperRawClass(session, op, inventory.BuildStackableActionAck(slot, 0, storyBookAction), 1); err != nil {
		return true, err
	}
	return true, s.sendSelectedIncrementalItemSlotRefreshes(session, "story_book_after_ack", []alignedcmd.ItemSlotRefresh{{ListType: 0, SlotIndex: slot}})
}

func (s *Service) useCurrentStoryBook(ctx context.Context, identity boundGameSessionCharacter, slot int16, questID int64) (quest.StoryBooks, error) {
	repos, ok := s.repositoryGroup()
	if !ok || repos.Inventory == nil {
		return nil, quest.ErrOwnerUnavailable
	}
	catalog, err := s.loadQuestCatalog(ctx)
	if err != nil {
		return nil, err
	}
	if !catalog.IsStoryBookQuest(questID) {
		return nil, quest.ErrStoryBookUnavailable
	}
	characterID := strconv.Itoa(int(identity.character))
	key := "0:" + strconv.Itoa(int(slot))
	inv, found, err := repo.LoadInventorySlotKeys(ctx, repos.Inventory, characterID, []string{key}, nil)
	if err != nil {
		return nil, err
	}
	stack := inv.Slots[key]
	if !found || inv.CharacterID != characterID || stack.ItemID <= 0 || stack.ItemID > math.MaxUint32 {
		return nil, quest.ErrStoryBookUnavailable
	}
	items, err := s.currentPVFItemCatalog()
	if err != nil {
		return nil, err
	}
	item, err := items.ResolveItem(uint32(stack.ItemID))
	if err != nil {
		return nil, err
	}
	if item.Kind != dungeonDropItemStackable || !strings.EqualFold(item.ActionType, "[story book]") {
		return nil, quest.ErrStoryBookUnavailable
	}
	doc, err := parseDungeonCardPVFDocument(items.source, item.PVFPath)
	if err != nil {
		return nil, err
	}
	action, _ := doc.Section("action type")
	minimum, _ := doc.Int("minimum level")
	if len(action) != 2 || action[1].Kind != pvf.TokenInt || action[1].Int != questID || minimum < 0 {
		return nil, quest.ErrStoryBookUnavailable
	}
	owner, err := quest.NewOwner(repos)
	if err != nil {
		return nil, err
	}
	session := identity.session
	account := s.accountIDForSession(session)
	reservation, err := s.reserveCurrentCharacterAssets(ctx, identity, account)
	if err != nil {
		return nil, err
	}
	defer s.releaseCurrentCharacterAssets(reservation)
	// A scene transition may already be waiting on the asset reservation.
	if !session.townMu.TryLock() {
		return nil, quest.ErrStoryBookUnavailable
	}
	defer session.townMu.Unlock()
	if session.townSceneReadyCharacterID != identity.character || !session.dungeon.mu.TryLock() {
		return nil, quest.ErrStoryBookUnavailable
	}
	inDungeon := session.dungeon.runtime != nil
	session.dungeon.mu.Unlock()
	now := s.gameplayNow()
	server := s.channelServerID()
	if inDungeon || server > math.MaxUint8 || (!item.ExpirationDate.IsZero() && !item.ExpirationDate.After(now)) {
		return nil, quest.ErrStoryBookUnavailable
	}
	return owner.UseStoryBook(ctx, catalog, quest.StoryBookUse{
		AccountID: account, CharacterID: identity.character, ServerID: byte(server), Slot: slot,
		ItemID: stack.ItemID, QuestID: questID, MinimumLevel: minimum, Now: now, Expired: currentDungeonDiscardStackExpired,
	})
}
