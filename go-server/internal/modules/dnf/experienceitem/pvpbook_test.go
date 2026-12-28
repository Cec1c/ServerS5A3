package experienceitem

import (
	"context"
	"longheng.io/server/internal/modules/dnf/pvp"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"reflect"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/pvf"
)

func pvpBookDocument(t *testing.T, explain string) *pvf.Document {
	t.Helper()
	doc, err := pvf.Parse("stackable/10093001/10093724.stk", "[name]\n`经验值之书 (50000点)`\n[explain]\n`"+explain+"`\n[use wav]\n`ABILITY_UP_ITEM`\n[stackable type]\n`[etc]`\t1\n")
	if err != nil {
		t.Fatalf("parse pvp book: %v", err)
	}
	return doc
}

func TestParsePVPBookAmount(t *testing.T) {
	doc := pvpBookDocument(t, "使用后， 可以增加50000点决斗经验值。")
	amount, found, err := ParsePVPBook(10093724, doc)
	if err != nil || !found {
		t.Fatalf("ParsePVPBook found=%v err=%v", found, err)
	}
	if amount != 50000 {
		t.Fatalf("amount = %d, want 50000", amount)
	}
}

func TestParsePVPBookRejectsCharacterAndGuildBooks(t *testing.T) {
	character, err := pvf.Parse("stackable/book_exp6.stk", "[name]\n`增加10000000经验值的书`\n[explain]\n`使用后， 可以增加10000000点经验值。`\n[use wav]\n`EXPERIENCE_UP_ITEM`\n")
	if err != nil {
		t.Fatalf("parse character book: %v", err)
	}
	if _, found, _ := ParsePVPBook(1232, character); found {
		t.Fatal("character book must not be recognized as a duel book")
	}
	guild := pvpBookDocument(t, "使用后， 可以增加500点公会经验值。")
	if _, found, _ := ParsePVPBook(1200, guild); found {
		t.Fatal("guild wording must not be recognized as a duel book")
	}
}

func TestDuelGradeForLadder(t *testing.T) {
	bounds := []uint32{0, 12000, 27000, 60000}
	cases := []struct{ exp, want int64 }{{0, 0}, {11999, 0}, {12000, 1}, {26999, 1}, {27000, 2}, {59_999, 2}, {60_000, 2}, {9_999_999, 2}}
	for _, c := range cases {
		if got := duelGradeFor(bounds, c.exp); got != c.want {
			t.Fatalf("duelGradeFor(%d) = %d, want %d", c.exp, got, c.want)
		}
	}
}

func TestUsePVPBookRequiresGainAndAvailableStack(t *testing.T) {
	now := time.Unix(1770000000, 0).UTC()
	for _, tc := range []struct {
		name          string
		before, after int64
		expiry        time.Time
		extra         map[string]string
		bounds        []uint32
		reject        bool
	}{
		{name: "grade advance", before: 75000, after: 125000},
		{name: "cap partial gain", before: 190000, after: 200000},
		{name: "at cap", before: 200000, reject: true},
		{name: "legacy over cap", before: 201000, reject: true},
		{name: "expired", expiry: now, reject: true},
		{name: "locked", extra: map[string]string{"equipment_lock_state": "1"}, reject: true},
		{name: "invalid ladder", bounds: []uint32{0, 100000, 100000}, reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stack := repo.ItemStack{ItemID: PVPBookItemID, Count: 2, ExpireAt: tc.expiry, Extra: tc.extra}
			stats := map[string]int64{pvp.ExperienceKey: tc.before, "pvp_max_grade": 4}
			fixture := newTestFixture(t, map[string]repo.ItemStack{"0:9": stack}, stats, repo.SkillPointState{}, false)
			beforeBag, beforeCharacter, _ := fixture.load(t)
			bounds := tc.bounds
			if bounds == nil {
				bounds = []uint32{0, 100000, 200000}
			}
			res, err := fixture.owner.UsePVPBook(context.Background(), PVPCommand{
				AccountID: testAccountID, CharacterID: testCharacterID, SourceSlotIndex: 9,
				ItemID: PVPBookItemID, Amount: 50000, Bounds: bounds, Now: now,
			})
			afterBag, afterCharacter, _ := fixture.load(t)
			if tc.reject {
				if err == nil || !reflect.DeepEqual(beforeBag.Slots, afterBag.Slots) || !reflect.DeepEqual(beforeCharacter.Stats, afterCharacter.Stats) {
					t.Fatalf("rejected use mutated state: result=%+v error=%v", res, err)
				}
				return
			}
			if err != nil || res.RemainingCount != 1 || afterBag.Slots["0:9"].Count != 1 || afterCharacter.Stats[pvp.ExperienceKey] != tc.after || afterCharacter.Stats[pvp.GradeKey] != 1 || afterCharacter.Stats["pvp_max_grade"] != 4 {
				t.Fatalf("result=%+v stats=%v stack=%+v error=%v", res, afterCharacter.Stats, afterBag.Slots["0:9"], err)
			}
		})
	}
}

func TestPVPBookAllIDsAndGradeRollback(t *testing.T) {
	for id, book := range pvpBooks {
		t.Run(book.path, func(t *testing.T) {
			stack := repo.ItemStack{ItemID: id, Count: 1}
			f := newTestFixture(t, map[string]repo.ItemStack{"0:9": stack}, map[string]int64{}, repo.SkillPointState{}, false)
			cmd := PVPCommand{AccountID: testAccountID, CharacterID: testCharacterID, ItemID: id, SourceSlotIndex: 9, Amount: book.amount + 1, Bounds: []uint32{0, 100, 200000}}
			ctx := context.Background()
			if _, err := f.owner.UsePVPBook(ctx, cmd); err == nil {
				t.Fatal("accepted mismatched amount")
			}
			cmd.Amount = book.amount
			cmd.SyncGrade = func(context.Context, repo.Group, repo.CharacterRecord, time.Time) error { return ErrLedgerUnavailable }
			if _, err := f.owner.UsePVPBook(ctx, cmd); err == nil {
				t.Fatal("ignored grade failure")
			}
			bag, ch, _ := f.load(t)
			if bag.Slots["0:9"].Count != 1 || ch.Stats[pvp.ExperienceKey] != 0 {
				t.Fatal("lost book on rollback")
			}
			cmd.SyncGrade = nil
			res, err := f.owner.UsePVPBook(ctx, cmd)
			if err != nil || res.ExperienceAfter != int64(book.amount) || res.RemainingCount != 0 {
				t.Fatalf("%+v %v", res, err)
			}
			if _, err := f.owner.UsePVPBook(ctx, cmd); err == nil {
				t.Fatal("empty stack reused")
			}
		})
	}
	if _, ok, _ := ParsePVPBook(1121, pvpBookDocument(t, "可以提升1000点决斗经验值。")); ok {
		t.Fatal("accepted wrong path")
	}
}
