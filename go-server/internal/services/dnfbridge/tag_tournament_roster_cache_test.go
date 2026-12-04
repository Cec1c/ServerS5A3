package dnfbridge

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	repo "longheng.io/server/internal/modules/dnf/repository"
)

func TestTagTournamentRosterCacheProtectsOnlineAndRefreshesLRU(t *testing.T) {
	s := &Service{options: options{currentClientVersion: "official-24.9"},
		tagTournamentSentRosters: make(map[currentTagTournamentRosterCacheKey]currentTagTournamentRosterCacheEntry),
		liveGameSessions:         map[string]*gameSession{"live": {accountID: "live"}},
		gameSessions:             map[uint16]*gameSession{1: {accountID: "selected"}}}
	old := time.Now().Add(-time.Hour)
	keys := make([]currentTagTournamentRosterCacheKey, maxTagTournamentSentRosterEntries)
	for i := range keys {
		account := fmt.Sprint("offline-", i)
		if i == 0 {
			account = "live"
		}
		if i == 1 {
			account = "selected"
		}
		keys[i] = currentTagTournamentRosterCacheKey{account: account, pid: 1, server: 1}
		s.tagTournamentSentRosters[keys[i]] = currentTagTournamentRosterCacheEntry{
			rows: []repo.CharacterRecord{{CharacterID: "1", AccountID: account, Name: "owner", Slot: 0}}, sentAt: old.Add(time.Duration(i))}
	}
	p := &gameSession{accountID: keys[2].account, clientPID: 1, loginPacketSeen: true}
	before := time.Now()
	rows := s.cachedCurrentTagTournamentSentRoster(p, 1)
	if len(rows) != 1 || s.tagTournamentSentRosters[keys[2]].sentAt.Before(before) {
		t.Fatal("cache hit did not renew LRU")
	}
	rows[0].Name = "changed"
	if s.tagTournamentSentRosters[keys[2]].rows[0].Name != "owner" {
		t.Fatal("cache exposed mutable slice")
	}
	p.accountID = "new"
	s.rememberCurrentTagTournamentSentRoster(p, []repo.CharacterRecord{{CharacterID: "1", AccountID: "new", Name: "owner", Slot: 0}})
	if len(s.tagTournamentSentRosters) != maxTagTournamentSentRosterEntries {
		t.Fatal("cache escaped bound")
	}
	for _, i := range []int{0, 1, 2} {
		if _, ok := s.tagTournamentSentRosters[keys[i]]; !ok {
			t.Fatalf("protected entry %d evicted", i)
		}
	}
	if _, ok := s.tagTournamentSentRosters[keys[3]]; ok {
		t.Fatal("oldest offline entry retained")
	}
}

func TestTagTournamentRosterCacheAllActiveEvictionWarns(t *testing.T) {
	var logs bytes.Buffer
	s := &Service{options: options{currentClientVersion: "official-24.9"}, logger: slog.New(slog.NewTextHandler(&logs, nil)),
		liveGameSessions:         map[string]*gameSession{"live": {accountID: "live"}},
		tagTournamentSentRosters: make(map[currentTagTournamentRosterCacheKey]currentTagTournamentRosterCacheEntry)}
	for i := 1; i <= maxTagTournamentSentRosterEntries; i++ {
		s.tagTournamentSentRosters[currentTagTournamentRosterCacheKey{account: "live", pid: uint32(i), server: 1}] = currentTagTournamentRosterCacheEntry{sentAt: time.Unix(int64(i), 0)}
	}
	p := &gameSession{accountID: "new", clientPID: 1, loginPacketSeen: true}
	s.rememberCurrentTagTournamentSentRoster(p, []repo.CharacterRecord{{CharacterID: "1", AccountID: "new", Name: "owner", Slot: 0}})
	if _, ok := s.tagTournamentSentRosters[currentTagTournamentRosterCacheKey{account: "live", pid: 1, server: 1}]; ok {
		t.Fatal("global oldest entry retained")
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "evicted active account") {
		t.Fatal("active eviction was not observable", logs.String())
	}
}

func TestChannelSelectRosterMissingWarnsAndDisconnects(t *testing.T) {
	var logs bytes.Buffer
	s := &Service{options: options{currentClientVersion: "official-24.9"}, logger: slog.New(slog.NewTextHandler(&logs, nil))}
	p := &gameSession{accountID: "owner", loginPacketSeen: true, channelReconnect: true, clientPID: 1, connID: "missing-roster"}
	if err := s.sendUpperCSharpSelectInit(p, []byte{0, 0}); !errors.Is(err, errChannelSelectRosterMissing) {
		t.Fatalf("missing roster returned %v", err)
	}
	for _, value := range []string{"level=WARN", "request_index=0", "cache_len=0", "account_id=owner", "conn_id=missing-roster"} {
		if !strings.Contains(logs.String(), value) {
			t.Fatalf("missing %q in %s", value, logs.String())
		}
	}
	if p.selectedCharacterID != 0 {
		t.Fatal("missing roster selected a character")
	}
}
