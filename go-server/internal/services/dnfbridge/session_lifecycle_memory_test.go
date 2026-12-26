package dnfbridge

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	bp "longheng.io/server/internal/modules/dnf/battlepass"
	dnfguild "longheng.io/server/internal/modules/dnf/guild"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/platform/timequeue"
)

type sessionLifecycleGCProbe struct{ value byte }
type sessionLifecycleGCProbeKey struct{}

func newMemoryLeakGameplayQueue(now time.Time) *processGameplayTimeQueue {
	return &processGameplayTimeQueue{
		queue: timequeue.New(timequeue.Options{
			Now:            func() time.Time { return now },
			StaleThreshold: 1,
		}),
		now: func() time.Time { return now },
	}
}

func attachSessionBattlePassForMemoryTest(t *testing.T, session *gameSession, queue *processGameplayTimeQueue) {
	t.Helper()
	p := &gameBattlePassPushState{
		clock:       queue,
		key:         "battlepass-memory-test",
		account:     repo.AccountRecord{AccountID: "account"},
		characters:  map[string]repo.CharacterRecord{"29": {CharacterID: "29"}},
		fatigue:     []bp.Counter{{}},
		unsubscribe: func() {},
		stopContext: func() bool { return true },
	}
	session.battlePassPush = p
	for _, name := range []string{p.key, p.key + ":boundary"} {
		if err := queue.ScheduleAfter(name, time.Hour, func(time.Time) {}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestShutdownGameSessionEventsReleasesRealSessionLifecycle(t *testing.T) {
	s, session, _ := newChannelReconnectTest(t)
	now := time.Date(2026, 12, 24, 5, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	queue := newMemoryLeakGameplayQueue(now)
	s.gameplayTimers = queue
	var finalized atomic.Bool
	// Run session setup and shutdown in a dedicated frame so no temporary
	// interface/register copy of session or session.ctx stays live on the
	// stack during the GC reclamation loop below.
	weakSession := func(session *gameSession) weak.Pointer[gameSession] {
		session.connID = "real-memory-test"
		sessionCtx, sessionCancel := context.WithCancel(context.Background())
		session.ctx = sessionCtx
		s.bindGameSessionCharacter(session, 29)
		if err := s.startGameSessionEvents(sessionCtx, session); err != nil {
			t.Fatal(err)
		}
		s.armCurrentFatigueDailyRefresh(session)
		activeGuild := &dnfguild.Guild{Benefits: map[byte]dnfguild.Benefit{
			1: {Type: 1, Value: 1, ExpiresAt: now.Add(time.Hour)},
		}}
		if err := s.scheduleCurrentGuildBenefitExpiry(session, activeGuild, now); err != nil {
			t.Fatal(err)
		}
		afterFuncDone := make(chan struct{})
		context.AfterFunc(session.ctx, func() {
			defer close(afterFuncDone)
			_ = session.connID
		})
		attachSessionBattlePassForMemoryTest(t, session, queue)
		probe := &sessionLifecycleGCProbe{value: 1}
		runtime.SetFinalizer(probe, func(*sessionLifecycleGCProbe) { finalized.Store(true) })
		session.ctx = context.WithValue(session.ctx, sessionLifecycleGCProbeKey{}, probe)
		session.currentRenameRoster = []repo.CharacterRecord{{CharacterID: "29"}}
		session.currentRenameRosterPrepared = []repo.CharacterRecord{{CharacterID: "29"}}
		session.dungeon.mu.Lock()
		setSessionDungeonRuntimeLocked(session, &runtimeDungeonState{})
		session.dungeon.mu.Unlock()
		weakSession := weak.Make(session)

		s.shutdownGameSessionEvents(session, false)
		sessionCancel()
		select {
		case <-afterFuncDone:
		case <-time.After(time.Second):
			t.Fatal("session context AfterFunc did not run")
		}
		queue.queue.RunDue(now)
		if got := queue.queue.Snapshot().Named; got != 0 {
			t.Fatalf("named timers after real shutdown=%d", got)
		}
		if session.battlePassPush != nil || session.currentRenameRoster != nil || session.currentRenameRosterPrepared != nil {
			t.Fatalf("session-owned state retained after shutdown: battlepass=%p roster=%v prepared=%v", session.battlePassPush, session.currentRenameRoster, session.currentRenameRosterPrepared)
		}
		if session.dungeon.runtime != nil || session.ctx.Err() != context.Canceled {
			t.Fatalf("runtime/context retained: runtime=%p ctx=%v", session.dungeon.runtime, session.ctx.Err())
		}
		return weakSession
	}(session)
	session = nil
	for i := 0; i < 200 && (weakSession.Value() != nil || !finalized.Load()); i++ {
		runtime.GC()
		runtime.Gosched()
		time.Sleep(5 * time.Millisecond)
	}
	if weakSession.Value() != nil || !finalized.Load() {
		t.Fatalf("real game session was retained after shutdown and context cancellation (weakNil=%v finalized=%v)", weakSession.Value() == nil, finalized.Load())
	}
}

func TestResetGameSessionForCharacterSelectStopsTimersAndBattlePass(t *testing.T) {
	s, session, _ := newChannelReconnectTest(t)
	queue := newMemoryLeakGameplayQueue(time.Date(2026, 12, 24, 5, 0, 0, 0, time.FixedZone("UTC+8", 8*3600)))
	s.gameplayTimers = queue
	session.connID = "return-select-memory-test"
	s.bindGameSessionCharacter(session, 29)
	s.armCurrentFatigueDailyRefresh(session)
	if err := s.scheduleCurrentGuildBenefitExpiry(session, &dnfguild.Guild{Benefits: map[byte]dnfguild.Benefit{1: {Type: 1, ExpiresAt: queue.Now().Add(time.Hour)}}}, queue.Now()); err != nil {
		t.Fatal(err)
	}
	attachSessionBattlePassForMemoryTest(t, session, queue)
	s.resetGameSessionForCharacterSelect(session)
	if session.battlePassPush != nil || queue.queue.Snapshot().Named != 0 {
		t.Fatalf("return-select cleanup retained state: battlepass=%p timers=%+v", session.battlePassPush, queue.queue.Snapshot())
	}
}

func TestBindGameSessionCharacterStopsTimersAndBattlePassOnSwitch(t *testing.T) {
	s, session, _ := newChannelReconnectTest(t)
	queue := newMemoryLeakGameplayQueue(time.Date(2026, 12, 24, 5, 0, 0, 0, time.FixedZone("UTC+8", 8*3600)))
	s.gameplayTimers = queue
	session.connID = "switch-memory-test"
	s.bindGameSessionCharacter(session, 29)
	s.armCurrentFatigueDailyRefresh(session)
	if err := s.scheduleCurrentGuildBenefitExpiry(session, &dnfguild.Guild{Benefits: map[byte]dnfguild.Benefit{1: {Type: 1, ExpiresAt: queue.Now().Add(time.Hour)}}}, queue.Now()); err != nil {
		t.Fatal(err)
	}
	attachSessionBattlePassForMemoryTest(t, session, queue)
	s.bindGameSessionCharacter(session, 30)
	if session.battlePassPush != nil || queue.queue.Snapshot().Named != 0 {
		t.Fatalf("character switch cleanup retained state: battlepass=%p timers=%+v", session.battlePassPush, queue.queue.Snapshot())
	}
}

func TestBattlePassPushConcurrentStopDoesNotResurrectState(t *testing.T) {
	queue := newMemoryLeakGameplayQueue(time.Now())
	s := &Service{gameplayTimers: queue}
	p := &gameBattlePassPushState{
		clock:      queue,
		key:        "battlepass-concurrent-stop",
		account:    repo.AccountRecord{AccountID: "account"},
		characters: map[string]repo.CharacterRecord{"29": {CharacterID: "29"}},
		fatigue:    []bp.Counter{{}},
	}
	writerEntered := make(chan struct{})
	writerRelease := make(chan struct{})
	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		p.dataMu.Lock()
		close(writerEntered)
		<-writerRelease
		if p.alive() {
			p.account = repo.AccountRecord{AccountID: "resurrected"}
			p.characters = map[string]repo.CharacterRecord{"29": {CharacterID: "29"}}
			p.fatigue = []bp.Counter{{}}
		}
		p.dataMu.Unlock()
	}()
	<-writerEntered
	stopDone := make(chan struct{})
	go func() {
		p.stop(s)
		close(stopDone)
	}()
	close(writerRelease)
	writer.Wait()
	<-stopDone
	if p.account.AccountID != "" || p.characters != nil || p.fatigue != nil {
		t.Fatal("concurrent data writer resurrected stopped battle pass state")
	}
}
