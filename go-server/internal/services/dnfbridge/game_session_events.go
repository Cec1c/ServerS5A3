package dnfbridge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"longheng.io/server/internal/platform/eventloop"
)

const (
	gameSessionEventQueueSizeEnv = "DNFBRIDGE_EVENT_QUEUE_SIZE"
	gameSessionEventQueueSize    = 512
	gameSessionEventQueueMinSize = 32
	gameSessionEventQueueMaxSize = 2048
	gameSessionShutdownWait      = 2 * createWriteTimeout
)

func currentGameSessionEventQueueSizes() (eventCap, callbackCap int) {
	queueSize := currentGameSessionEventQueueSize()
	callbackQueueSize := queueSize
	if strings.TrimSpace(os.Getenv(gameSessionEventQueueSizeEnv)) != "" {
		callbackQueueSize = queueSize / 2
		if callbackQueueSize < 32 {
			callbackQueueSize = 32
		}
	}
	return queueSize, callbackQueueSize
}

func currentGameSessionEventQueueSize() int {
	raw := strings.TrimSpace(os.Getenv(gameSessionEventQueueSizeEnv))
	if raw == "" {
		return gameSessionEventQueueSize
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return gameSessionEventQueueSize
	}
	if n < gameSessionEventQueueMinSize {
		return gameSessionEventQueueMinSize
	}
	if n > gameSessionEventQueueMaxSize {
		return gameSessionEventQueueMaxSize
	}
	return n
}

// gameSessionEventSlowThresholdEnv 覆盖会话事件循环的慢事件告警阈值（毫秒）。
//
// 默认 3000 = createWriteTimeout = 今天的阈值（`game_session_events.go:77` 原本直接
// 用 createWriteTimeout）。⚠️ 3 秒阈值意味着 **2.9 秒的卡顿不留痕**：2026-09-27
// 23:30 那 7 条 `exceeded slow threshold` 之外，当天/次日更小的卡顿全都看不见。
// 临时调到 300 就能把 <3 秒的慢事件也抓出来（排查期开关，量级大）。
const (
	gameSessionEventSlowThresholdEnv       = "DNFBRIDGE_EVENT_SLOW_THRESHOLD_MS"
	gameSessionEventSlowThresholdMaxMillis = 600000 // 10 分钟；再大就等于没有告警。
)

// currentGameSessionEventSlowThreshold 解析阈值：只接受正整数毫秒，超上限截断，
// 其它一切（未设置/空/非数字/<=0）回落 createWriteTimeout（= 今天的行为）。
func currentGameSessionEventSlowThreshold() time.Duration {
	raw := strings.TrimSpace(os.Getenv(gameSessionEventSlowThresholdEnv))
	if raw == "" {
		return createWriteTimeout
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed <= 0 {
		return createWriteTimeout
	}
	if parsed > gameSessionEventSlowThresholdMaxMillis {
		parsed = gameSessionEventSlowThresholdMaxMillis
	}
	return time.Duration(parsed) * time.Millisecond
}

// currentGameSessionEventSlowThresholdMillis 供启动回显使用。
func currentGameSessionEventSlowThresholdMillis() int {
	return int(currentGameSessionEventSlowThreshold() / time.Millisecond)
}

var errInvalidGameSessionEvent = errors.New("dnf game session event is invalid")

type gameSessionEvents struct {
	loop   *eventloop.Loop
	active atomic.Bool
}

type gameSessionEventTask struct {
	source              string
	characterID         uint16
	characterGeneration uint64
	async               bool
	run                 func() error
	discard             func()
}

func (s *Service) startGameSessionEvents(ctx context.Context, session *gameSession) error {
	if s == nil || session == nil {
		return errInvalidGameSessionEvent
	}
	if session.events != nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if session.characterGeneration == 0 {
		session.characterGeneration = 1
		session.visualCharacter.Store(1)
	}
	queueSize, callbackQueueSize := currentGameSessionEventQueueSizes()
	events := &gameSessionEvents{}
	events.loop = eventloop.New(
		"dnf-game-session-"+session.connID,
		eventloop.ProcessorFunc(func(_ context.Context, event eventloop.Event) (result eventloop.Result) {
			started := s.performanceStart()
			session.performanceEventQueuedAt = event.SentAt
			defer func() { session.performanceEventQueuedAt = time.Time{} }()
			if s.performance != nil && !event.SentAt.IsZero() {
				s.performance.record(perfEventQueue, started.Sub(event.SentAt), false)
			}
			defer func() { s.performanceEventEnd(event.Type, started, result.Err) }()
			task, ok := event.Data.(gameSessionEventTask)
			if !ok || task.run == nil {
				return eventloop.Result{Err: errInvalidGameSessionEvent}
			}
			ran := false
			defer func() {
				if !ran && task.discard != nil {
					task.discard()
				}
				if task.source != "game-session-shutdown" {
					session.guild.eventLoopCompletedSeq.Add(1)
					s.resumePendingGuildMembershipRefresh(session)
				}
			}()
			if session.loginRevoked.Load() && task.source != "game-session-shutdown" {
				if task.async {
					return eventloop.Result{}
				}
				return eventloop.Result{Err: errLoginReplaced}
			}
			if task.async {
				if !events.active.Load() {
					return eventloop.Result{}
				}
				if task.characterGeneration != 0 &&
					(task.characterGeneration != session.characterGeneration ||
						task.characterID == 0 ||
						task.characterID != session.selectedCharacterID) {
					s.logGameEvent(session, "game-session-event-stale",
						"source", task.source,
						"event_char_id", task.characterID,
						"selected_char_id", session.selectedCharacterID,
						"event_generation", task.characterGeneration,
						"current_generation", session.characterGeneration,
						"reason", "selected_character_or_generation_changed")
					return eventloop.Result{}
				}
			}
			ran = true
			if task.source != "game-session-shutdown" {
				s.drainPartyDeathVisuals(session)
			}
			err := task.run()
			if task.source != "game-session-shutdown" {
				s.flushCurrentFiendWarClearLife(session)
				s.drainPartyDeathVisuals(session)
				s.captureLauncherContext(session, false)
			}
			return eventloop.Result{Err: err}
		}),
		eventloop.Options{
			QueueSize:         queueSize,
			CallbackQueueSize: callbackQueueSize,
			CallbackTimeout:   gameSessionShutdownWait,
			SlowThreshold:     currentGameSessionEventSlowThreshold(),
			Logger:            s.logger,
		},
	)
	if err := events.loop.Start(ctx); err != nil {
		return err
	}
	events.active.Store(true)
	session.events = events
	s.logGameEvent(session, "game-session-events-started",
		"character_generation", session.characterGeneration,
		"queue_size", queueSize)
	return nil
}

func (s *Service) beginGameSessionClose(session *gameSession) {
	if session != nil {
		session.partyMonsterExperience.discardAll()
	}
	resetPartyRoomMove(session, true)
	resetCurrentRaidTableReturn(session, true)
	resetCurrentRaidRefresh(session, true)
	resetCurrentGuildPresenceRefresh(session, true)
	session.stopGameTransport()
	if session == nil || session.events == nil {
		return
	}
	session.events.active.Store(false)
}

func (s *Service) stopGameSessionEvents(ctx context.Context, session *gameSession) error {
	resetPartyRoomMove(session, true)
	resetCurrentRaidTableReturn(session, true)
	resetCurrentRaidRefresh(session, true)
	resetCurrentGuildPresenceRefresh(session, true)
	if session == nil || session.events == nil || session.events.loop == nil {
		return nil
	}
	session.events.active.Store(false)
	if ctx == nil {
		ctx = context.Background()
	}
	return session.events.loop.Stop(ctx)
}

func (s *Service) callGameSession(
	ctx context.Context,
	session *gameSession,
	source string,
	run func() error,
) error {
	if run == nil {
		return errInvalidGameSessionEvent
	}
	if session == nil {
		return errInvalidGameSessionEvent
	}
	if session.loginRevoked.Load() && source != "game-session-shutdown" {
		return errLoginReplaced
	}
	if session.events == nil || session.events.loop == nil {
		return run()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	callback := make(chan eventloop.Result, 1)
	event := eventloop.Event{
		Type:     source,
		Data:     gameSessionEventTask{source: source, run: run},
		Priority: eventloop.PriorityMedium,
		Callback: callback,
		Context:  ctx,
	}
	if err := session.events.loop.SubmitBlocking(ctx, event); err != nil {
		return err
	}
	select {
	case result := <-callback:
		return result.Err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) postGameSessionCharacterEvent(
	session *gameSession,
	source string,
	characterID uint16,
	characterGeneration uint64,
	run func() error,
) error {
	if run == nil {
		return errInvalidGameSessionEvent
	}
	if session == nil {
		return errInvalidGameSessionEvent
	}
	if session.loginRevoked.Load() && source != "game-session-shutdown" {
		return errLoginReplaced
	}
	if session.events == nil || session.events.loop == nil {
		return run()
	}
	ctx := session.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return session.events.loop.SubmitBlocking(ctx, eventloop.Event{
		Type: source,
		Data: gameSessionEventTask{
			source:              source,
			characterID:         characterID,
			characterGeneration: characterGeneration,
			async:               true,
			run:                 run,
		},
		Priority: eventloop.PriorityMedium,
		Context:  ctx,
	})
}

// tryPostGameSessionCharacterEvent never waits for queue capacity. Cross-session
// fanout must not deadlock two owners when both destination queues are full.
func (s *Service) tryPostGameSessionCharacterEvent(session *gameSession, source string, characterID uint16, generation uint64, run func() error) error {
	return s.tryPostGameSessionCharacterEventWithDiscard(session, source, characterID, generation, run, nil)
}

func (s *Service) tryPostGameSessionCharacterEventWithDiscard(session *gameSession, source string, characterID uint16, generation uint64, run func() error, discard func()) error {
	if session == nil || run == nil {
		return errInvalidGameSessionEvent
	}
	if session.loginRevoked.Load() {
		return errLoginReplaced
	}
	if session.events == nil || session.events.loop == nil {
		return run()
	}
	ctx := session.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return session.events.loop.Submit(eventloop.Event{
		Type: source, Context: ctx, Priority: eventloop.PriorityMedium,
		Data: gameSessionEventTask{source: source, characterID: characterID, characterGeneration: generation, async: true, run: run, discard: discard},
	})
}

func (s *Service) shutdownGameSessionEvents(session *gameSession, closeDproto bool) {
	if session == nil {
		return
	}
	s.beginGameSessionClose(session)

	ctx, cancel := context.WithTimeout(context.Background(), gameSessionShutdownWait)
	defer cancel()
	var cleanupCompleted atomic.Bool
	cleanup := func() error {
		s.captureLauncherContext(session, true)
		s.stopCurrentFatigueDailyRefresh(session)
		s.stopCurrentGuildBenefitExpiry(session)
		if p := session.battlePassPush; p != nil {
			p.stop(s)
			session.battlePassPush = nil
		}
		session.currentRenameRoster = nil
		session.currentRenameRosterPrepared = nil
		session.clearTownDisplayPeers()
		s.retireCurrentLukeSessionRun(session)
		s.releaseCurrentRaidParticipationSession(session)
		s.cancelCurrentDayDungeonCatalogRefresh(session)
		s.cancelQuestMaterialRecovery(session)
		s.cancelCurrentMonthlyAttendanceTick(session)
		s.cancelCurrentWeeklyAttendanceTick(session)
		s.cancelCurrentOrdinaryAttendanceTick(session)
		s.cancelCurrentSemesterCumulativeTick(session)
		if closeDproto {
			s.closeGameDprotoSession(session)
		}
		s.cleanupOnlinePlayer(session)
		retiring, wasCanonical := s.boundGameSessionCharacterSnapshot(session)
		s.unbindGameSession(session)
		if wasCanonical {
			s.noteCurrentRaidDisconnect(retiring)
		}
		cleanupCompleted.Store(true)
		return nil
	}
	cleanupErr := s.callGameSession(ctx, session, "game-session-shutdown", cleanup)
	stopErr := s.stopGameSessionEvents(ctx, session)
	if !cleanupCompleted.Load() && stopErr == nil {
		cleanupErr = errors.Join(cleanupErr, cleanup())
	}
	if stopErr == nil && cleanupCompleted.Load() {
		s.releaseAccountEditAdmission(session)
		s.accountLogins.finished(session)
	}
	if stopErr != nil && s.accountLogins.tracked(session) {
		// An in-flight transaction may outlive the transport's bounded wait.
		// Complete logout after the owner stops, then admit the new launch.
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			if err := s.stopGameSessionEvents(context.Background(), session); err != nil {
				return
			}
			if !cleanupCompleted.Load() {
				_ = cleanup()
			}
			s.releaseAccountEditAdmission(session)
			s.accountLogins.finished(session)
			s.logInfo("dnfbridge deferred session cleanup completed", "conn_id", session.connID)
		}()
	}
	if cleanupErr != nil || stopErr != nil {
		s.logGameEvent(session, "game-session-events-shutdown-failed",
			"cleanup_error", cleanupErr,
			"stop_error", stopErr)
		return
	}
	s.logGameEvent(session, "game-session-events-stopped",
		"character_generation", session.characterGeneration)
}

func advanceGameSessionCharacterGeneration(session *gameSession) uint64 {
	if session == nil {
		return 0
	}
	resetCurrentGuildPresenceRefresh(session, false)
	resetPartyRoomMove(session, false)
	resetCurrentRaidTableReturn(session, false)
	resetCurrentRaidRefresh(session, false)
	session.characterGeneration++
	if session.characterGeneration == 0 {
		session.characterGeneration++
	}
	session.visualCharacter.Store(session.characterGeneration)
	return session.characterGeneration
}

func gameSessionCharacterEventIdentity(session *gameSession, characterID uint16) (uint16, uint64, error) {
	if session == nil || characterID == 0 || characterID != session.selectedCharacterID {
		return 0, 0, fmt.Errorf("%w: selected character changed", errInvalidGameSessionEvent)
	}
	return characterID, session.characterGeneration, nil
}

func isClosedGameSessionEventError(err error) bool {
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, eventloop.ErrClosed) ||
		errors.Is(err, eventloop.ErrDraining) ||
		errors.Is(err, eventloop.ErrNotStarted)
}
