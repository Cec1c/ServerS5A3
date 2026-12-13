package quest

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/pvf"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func storyBookCatalog(t *testing.T) *Catalog {
	t.Helper()
	const side = "[grade] `[side]`\n[level] 1 99\n[job] `[all]`\n[reward type] `[item]`\n[reward int data] 0 0\n"
	const book = side + "[account quest] 1\n[type] `[play only]`\n"
	source := catalogTestSource{
		DefaultList:         "3100 `first.qst`\n3105 `story.qst`\n2905 `last.qst`\n50 `side.qst`\n51 `account.qst`\n",
		StoryBookList:       "[story book unit]\n[level section] 50 0\n[sequence] 3100 3105\n[/sequence]\n[/story book unit]\n[story book unit]\n[sequence] 2905\n[/sequence]\n[/story book unit]\n",
		"n_quest/first.qst": side + "[type] `[meet npc]`\n[account quest] 1\n",
		"n_quest/story.qst": book, "n_quest/last.qst": book,
		"n_quest/side.qst": side, "n_quest/account.qst": book,
	}
	idx, err := pvf.Build(t.Context(), source, pvf.BuildOptions{Lists: []string{DefaultList}, Paths: []string{StoryBookList}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := Load(t.Context(), idx)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestStoryBookQuestIsolation(t *testing.T) {
	c := storyBookCatalog(t)
	if !c.IsStoryBookQuest(3100) || !c.IsStoryBookQuest(3105) || !c.IsStoryBookQuest(2905) || c.IsStoryBookQuest(50) || c.IsStoryBookQuest(51) {
		t.Fatalf("unexpected sequence: %v", c.storyBookIDs)
	}
	ch := CharacterEligibility{Level: 90, Job: 2}
	record := repo.QuestRecord{CharacterID: "19"}
	if got := c.QuestList(ch, record).IDs; !slices.Equal(got, []int32{50, 51}) {
		t.Fatalf("locked list %v", got)
	}
	if _, err := c.PlanAccept(ch, record, 3105); !errors.Is(err, ErrQuestNotAcceptable) {
		t.Fatalf("locked accept: %v", err)
	}
	ch.StoryBooks = StoryBooks{{QuestID: 3105}, {QuestID: 3100, Cleared: true}}
	if got := c.QuestList(ch, record).IDs; !slices.Equal(got, []int32{3105, 50, 51}) {
		t.Fatalf("unlocked list %v", got)
	}
	if plan, err := c.PlanAccept(ch, record, 3105); err != nil || plan.InitTrigger != 1 {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
	result := UseClearCouponResult{Quests: record}
	_, err := c.applySelectedCouponQuests(&result, &repo.InventoryRecord{}, ch, UseClearCouponInput{Coupon: ClearCoupon{Kind: CouponSideQuests}, Now: time.Now()})
	if err != nil || !slices.Equal(result.ChangedQuestIDs, []int64{50, 51}) {
		t.Fatalf("coupon=%v err=%v", result.ChangedQuestIDs, err)
	}
}

type failStoryBookSettlement struct {
	repo.CharacterSettlementUnitOfWork
}

func (u failStoryBookSettlement) WithinCharacterSettlement(ctx context.Context, id string, apply func(repo.Group) error) error {
	return u.CharacterSettlementUnitOfWork.WithinCharacterSettlement(ctx, id, func(tx repo.Group) error {
		if err := apply(tx); err != nil {
			return err
		}
		return context.Canceled
	})
}

func TestStoryBookRollbackAndConcurrentUnlock(t *testing.T) {
	ctx := t.Context()
	c := storyBookCatalog(t)
	r := memory.NewMemoryGroup()
	if err := r.Account.Save(ctx, repo.AccountRecord{AccountID: "a", Metadata: map[string]string{"other": "keep"}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1", "2"} {
		if err := r.Character.Save(ctx, repo.CharacterRecord{CharacterID: id, AccountID: "a", Level: 90}); err != nil {
			t.Fatal(err)
		}
		if err := r.Inventory.Save(ctx, repo.InventoryRecord{CharacterID: id, Slots: map[string]repo.ItemStack{"0:87": {ItemID: 10149045, Count: 1}}}); err != nil {
			t.Fatal(err)
		}
	}
	use := func(group repo.Group, id uint16) error {
		owner, err := NewOwner(group)
		if err != nil {
			return err
		}
		_, err = owner.UseStoryBook(ctx, c, StoryBookUse{AccountID: "a", CharacterID: id, Slot: 87, ItemID: 10149045, QuestID: 3105, ServerID: 1, Now: time.Now(), Expired: finishStackExpiredAt})
		return err
	}
	fail := r
	fail.CharacterSettlement = failStoryBookSettlement{r.CharacterSettlement}
	if err := use(fail, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	inv, _, err := r.Inventory.Load(ctx, "1")
	if err != nil || inv.Slots["0:87"].Count != 1 {
		t.Fatalf("rollback inventory=%+v err=%v", inv, err)
	}
	if books, err := LoadStoryBooks(ctx, r.Account, "a"); err != nil || len(books) != 0 {
		t.Fatalf("rollback books=%v err=%v", books, err)
	}
	results := make(chan error, 2)
	for _, id := range []uint16{1, 2} {
		go func() { results <- use(r, id) }()
	}
	success := 0
	for range 2 {
		if err := <-results; err == nil {
			success++
		} else if !errors.Is(err, ErrStoryBookUnavailable) {
			t.Fatal(err)
		}
	}
	books, err := LoadStoryBooks(ctx, r.Account, "a")
	if err != nil || success != 1 || len(books) != 1 || !books.pending(3105) {
		t.Fatalf("success=%d books=%v err=%v", success, books, err)
	}
	account, _, err := r.Account.Load(ctx, "a")
	if err != nil || account.Metadata["other"] != "keep" {
		t.Fatalf("lost metadata: %v", err)
	}
	remaining := int64(0)
	for _, id := range []string{"1", "2"} {
		inv, _, err := r.Inventory.Load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		remaining += inv.Slots["0:87"].Count
	}
	if remaining != 1 {
		t.Fatalf("remaining=%d", remaining)
	}
}
