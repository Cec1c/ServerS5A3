package dnfbridge

import (
	"context"
	"testing"
	"time"
)

func TestFiendWarUncommittedEncounterClearsSelectorOriginAndBackoffsSyncFailure(t *testing.T) {
	f, peers := r134N1Fixture(t)
	s, b := f.service, f.state.Battle
	t.Setenv("DNFBRIDGE_PARTY_NATIVE_ADMISSION", "")

	// 找一个开放且支持多人的目标区域（例如 14）以及其相邻的门外区域（例如 9）
	area := 0
	outside := 0
	for id, a := range b.FiendWar.Config.Areas {
		if a.Dungeon > 0 && b.FiendWar.AreaOpen(id) && a.MemberMax >= 2 && len(a.Next) > 0 {
			for _, nxt := range a.Next {
				if nxt != id {
					if area == 0 || id < area {
						area = id
						outside = nxt
					}
					break
				}
			}
		}
	}
	if area == 0 || outside == 0 {
		t.Fatal("missing open multi-member fiendwar area with neighbor")
	}

	// 复现线上真实形态：队长 peers[0] 从门外 outside 走进目标格 area，随行队友 peers[1] 仍在门外 outside
	r134N1Presence(t, f, peers[0], area)
	r134N1Presence(t, f, peers[1], outside)
	peers[0].townMu.Lock()
	peers[0].fiendWarPendingMove = &currentFiendWarMovePlan{
		instance:  b.InstanceID,
		character: peers[0].selectedCharacterID,
		from:      outside,
		to:        area,
		confirmed: true,
	}
	peers[0].townSelectorOriginBound = false
	peers[0].townMu.Unlock()
	peers[1].townMu.Lock()
	peers[1].townSelectorOriginBound = false
	peers[1].townMu.Unlock()

	if err := s.startGameSessionEvents(context.Background(), peers[0]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.stopGameSessionEvents(context.Background(), peers[0]) })
	if err := s.startGameSessionEvents(context.Background(), peers[1]); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.stopGameSessionEvents(context.Background(), peers[1]) })

	// 制造同步 enter(nil, &diag) 内部校验失败（模拟进入 freezeCurrentRaidDungeonGroupEntry 失败回滚）
	origChannelID := b.ChannelID
	s.raidMu.Lock()
	b.ChannelID = origChannelID + 1
	s.raidMu.Unlock()
	defer func() {
		s.raidMu.Lock()
		b.ChannelID = origChannelID
		s.raidMu.Unlock()
	}()

	diag := newCurrentFiendWarAdmissionDiagnostic(peers[0], uint32(b.FiendWar.Config.Areas[area].Dungeon))
	_ = s.callGameSession(context.Background(), peers[0], "sync-fail-encounter", func() error {
		return s.tryCurrentFiendWarEncounterWithDiagnostic(peers[0], &diag)
	})
	if diag.reason != "entry_not_committed" && diag.reason != "dungeon_entry_error" {
		t.Fatalf("expected uncommitted enter failure, got reason=%q", diag.reason)
	}

	if currentTownSelectorOriginBound(peers[0]) {
		t.Fatal("leader townSelectorOriginBound leaked after uncommitted fiendwar encounter")
	}
	if currentTownSelectorOriginBound(peers[1]) {
		t.Fatal("follower townSelectorOriginBound leaked after uncommitted fiendwar encounter")
	}

	s.raidMu.Lock()
	backoffUntil := b.FiendWarAdmissionBackoff[area]
	s.raidMu.Unlock()
	if backoffUntil.IsZero() || !backoffUntil.After(time.Now()) {
		t.Fatalf("sync uncommitted encounter failure did not set target-area backoff: %v", backoffUntil)
	}

	// 立即再次尝试应被 backoff 拦下，不再 1 秒 1 次循环建队/拆队
	diagRetry := newCurrentFiendWarAdmissionDiagnostic(peers[0], uint32(b.FiendWar.Config.Areas[area].Dungeon))
	_ = s.callGameSession(context.Background(), peers[0], "sync-backoff-check", func() error {
		return s.tryCurrentFiendWarEncounterWithDiagnostic(peers[0], &diagRetry)
	})
	if diagRetry.reason != "admission_backoff" {
		t.Fatalf("expected admission_backoff immediately after sync failure, got %q", diagRetry.reason)
	}
}
