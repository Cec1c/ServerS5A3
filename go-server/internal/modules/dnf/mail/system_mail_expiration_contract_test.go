package mail

import (
	"context"
	"fmt"
	"strconv"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestSystemMailExpirationOpenClaimAndReplay(t *testing.T) {
	created := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	for _, age := range []time.Duration{mailboxNormalLifetime - time.Nanosecond, mailboxNormalLifetime, mailboxNormalLifetime + time.Nanosecond, 366 * 24 * time.Hour} {
		for _, kind := range []string{"unlimited", "ordinary", "explicit_deadline"} {
			t.Run(fmt.Sprintf("%s/%s", kind, age), func(t *testing.T) {
				ctx := context.Background()
				repos := memory.NewMemoryGroup()
				mustSaveCharacter(t, repos, repo.CharacterRecord{CharacterID: "77", Name: "mail-owner", Stats: map[string]int64{"gold": 0}})
				id, err := repo.AppendSystemMail(ctx, repos.Mailbox, repo.SystemMailDelivery{RecipientCharacterID: "77", Source: "test-reward", Gold: 7, CreatedAt: created})
				if err != nil {
					t.Fatal(err)
				}
				box, _, err := repos.Mailbox.Load(ctx, "77")
				if err != nil {
					t.Fatal(err)
				}
				message := box.Mails[id]
				if kind == "ordinary" {
					delete(message.Metadata, "unlimited")
				}
				// Deliberately retain the unlimited flag: an explicit deadline wins.
				if kind == "explicit_deadline" {
					message.ExpireAt = created.Add(mailboxNormalLifetime)
				}
				box.Mails[id] = message
				if err := repos.Mailbox.Save(ctx, box); err != nil {
					t.Fatal(err)
				}
				owner := NewOwner(repos)
				now := created.Add(age)
				owner.now = func() time.Time { return now }
				wantLive := kind == "unlimited" || age <= mailboxNormalLifetime
				want := 0
				if wantLive {
					want = 1
				}
				unread, err := UnreadCount(ctx, repos, "77", now)
				if err != nil || unread != want {
					t.Fatalf("unread=%d want=%d err=%v", unread, want, err)
				}
				opened, err := owner.Open(ctx, "77")
				if err != nil || opened.Total != want || opened.Claimable != want {
					t.Fatalf("open=%+v want=%d err=%v", opened, want, err)
				}
				numeric, err := strconv.ParseUint(id, 10, 32)
				if err != nil {
					t.Fatal(err)
				}
				result, err := owner.Claim(ctx, "77", ExtractRequest{MailIDs: []uint32{uint32(numeric)}})
				if !wantLive {
					if err == nil || result.Gold != 0 {
						t.Fatalf("expired mail claimed: %+v err=%v", result, err)
					}
					return
				}
				if err != nil || result.Gold != 7 {
					t.Fatalf("live mail claim=%+v err=%v", result, err)
				}
				replay, _ := owner.Claim(ctx, "77", ExtractRequest{MailIDs: []uint32{uint32(numeric)}})
				if replay.Gold != 0 {
					t.Fatalf("replayed gold=%d", replay.Gold)
				}
				character, _, err := repos.Character.Load(ctx, "77")
				if err != nil || character.Stats["gold"] != 7 {
					t.Fatalf("gold after replay=%v err=%v", character.Stats, err)
				}
				unread, err = UnreadCount(ctx, repos, "77", now)
				if err != nil || unread != 0 {
					t.Fatalf("claimed badge=%d err=%v", unread, err)
				}
			})
		}
	}
}
