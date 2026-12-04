package dnfbridge

import (
	"context"
	"crypto/sha256"
	"fmt"
	"longheng.io/server/internal/modules/dnf/guild"
	r "longheng.io/server/internal/modules/dnf/repository"
	"sync/atomic"
	"testing"
	"time"
)

type guildPresenceWarmSettings struct {
	r.SettingsRepository
	namespace        *r.GuildSnapshotNamespace
	record           r.SettingsRecord
	entered, release chan struct{}
	loads, revisions atomic.Int32
}

func (w *guildPresenceWarmSettings) GuildSnapshotNamespace() *r.GuildSnapshotNamespace {
	return w.namespace
}
func (w *guildPresenceWarmSettings) LoadGuildSnapshotRevision(ctx context.Context) (string, bool, error) {
	w.revisions.Add(1)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(w.record.Values["state"]))), true, ctx.Err()
}
func (w *guildPresenceWarmSettings) Load(ctx context.Context, key string) (r.SettingsRecord, bool, error) {
	if key != guild.RegistryScope {
		return w.SettingsRepository.Load(ctx, key)
	}
	if w.loads.Add(1) == 1 {
		close(w.entered)
	}
	select {
	case <-w.release:
	case <-ctx.Done():
		return r.SettingsRecord{}, false, ctx.Err()
	}
	return r.CloneSettings(w.record), true, nil
}

type guildPresenceWarmUOW struct {
	r.GuildUnitOfWork
	r.GuildReadUnitOfWork
	settings *guildPresenceWarmSettings
	reads    atomic.Int32
}

func (w *guildPresenceWarmUOW) WithinGuildRead(ctx context.Context, apply func(r.GuildReadView) error) error {
	w.reads.Add(1)
	return w.GuildReadUnitOfWork.WithinGuildRead(ctx, func(view r.GuildReadView) error { view.Settings = w.settings; return apply(view) })
}
func TestGuildPresenceColdSnapshotWarmsBeforeSixteenTransactions(t *testing.T) {
	s, peers, repos := guildRosterLargeFixture(t, 16)
	record, _, err := repos.Settings.Load(context.Background(), guild.RegistryScope)
	if err != nil {
		t.Fatal(err)
	}
	w := &guildPresenceWarmSettings{SettingsRepository: repos.Settings, namespace: &r.GuildSnapshotNamespace{}, record: record, entered: make(chan struct{}), release: make(chan struct{})}
	u := &guildPresenceWarmUOW{GuildUnitOfWork: repos.Guild, GuildReadUnitOfWork: repos.Guild.(r.GuildReadUnitOfWork), settings: w}
	repos.Settings = w
	repos.Guild = u
	s.repositoryProvider = func() (r.Group, bool) { return repos, true }
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 16)
	shared := &guildPresenceReadCache{}
	for _, peer := range peers {
		source, ok := s.boundGameSessionCharacterSnapshot(peer)
		if !ok {
			t.Fatal("no source")
		}
		go func() { _, err := s.readCurrentGuildDisplayShared(ctx, source, false, false, shared); done <- err }()
	}
	waitTestSignal(t, w.entered, "no prewarm")
	deadline := time.Now().Add(time.Second)
	for w.revisions.Load() < 16 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if w.revisions.Load() < 16 || u.reads.Load() != 0 {
		t.Fatalf("cold wait entered transactions: revisions=%d tx=%d", w.revisions.Load(), u.reads.Load())
	}
	close(w.release)
	for range 16 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if w.loads.Load() != 1 || u.reads.Load() != 16 {
		t.Fatalf("loads=%d tx=%d", w.loads.Load(), u.reads.Load())
	}
}

func TestGuildPresenceRefreshCapacityCancellationAndRelease(t *testing.T) {
	s := &Service{}
	var releases []func()
	for range 8 {
		release, ok := s.tryGuildPresenceRefreshRead(context.Background())
		if !ok {
			t.Fatal("early rejection")
		}
		releases = append(releases, release)
	}
	if _, ok := s.tryGuildPresenceRefreshRead(context.Background()); ok {
		t.Fatal("exceeded capacity")
	}
	releases[0]()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := s.tryGuildPresenceRefreshRead(ctx); ok {
		t.Fatal("canceled admitted")
	}
	release, ok := s.tryGuildPresenceRefreshRead(context.Background())
	if !ok {
		t.Fatal("capacity leaked")
	}
	release()
	for _, release := range releases[1:] {
		release()
	}
	// Exhaustion preserves a dirty token without holding an event-loop thread.
	s, peers, _ := guildRosterLargeFixture(t, 1)
	for range 8 {
		release, _ := s.tryGuildPresenceRefreshRead(context.Background())
		defer release()
	}
	peer, _ := s.boundGameSessionCharacterSnapshot(peers[0])
	p := &currentGuildPresenceRefresh{peer: peer, guildID: 1, retries: 3}
	peers[0].guild.presenceRefresh = p
	if err := s.runCurrentGuildPresenceRefresh(p); err != nil {
		t.Fatal(err)
	}
	if peers[0].guild.presenceRefresh != p || p.running || p.timer != nil {
		t.Fatal("exhausted refresh did not retain bounded dirty token")
	}
	s.discardCurrentGuildPresenceRefresh(p)
}
