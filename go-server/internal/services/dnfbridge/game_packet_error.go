package dnfbridge

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"
)

// Only reviewed read-only UI handlers may mark an error, after completing any
// failure response. A failed write must never be wrapped by this marker.
type nonFatalPacketError struct{ err error }

func (e *nonFatalPacketError) Error() string { return e.err.Error() }
func (e *nonFatalPacketError) Unwrap() error { return e.err }
func markNonFatalPacketError(err error) error {
	if err == nil {
		return nil
	}
	return &nonFatalPacketError{err: err}
}

// Inspect every branch, including Join. DeadlineExceeded itself implements
// net.Error; only this exact standard-library sentinel is exempt. In particular
// a net.OpError wrapping that sentinel is still a transport failure.
func isPurePacketReadDeadline(err error) bool {
	if err == context.DeadlineExceeded {
		return true
	}
	if err == nil {
		return false
	}
	if _, ok := err.(net.Error); ok {
		return false
	}
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		children := e.Unwrap()
		if len(children) == 0 {
			return false
		}
		for _, child := range children {
			if !isPurePacketReadDeadline(child) {
				return false
			}
		}
		return true
	case interface{ Unwrap() error }:
		return isPurePacketReadDeadline(e.Unwrap())
	default:
		return false
	}
}

func isNonFatalPacketError(ctx context.Context, session *gameSession, err error) bool {
	var marked *nonFatalPacketError
	return errors.As(err, &marked) && !isFatalTransportOrSessionError(ctx, session, err) && isPurePacketReadDeadline(err)
}

// isTransientRepositoryError classifies storage failures which can be retried
// by the next client packet. Transport, framing and session ownership failures
// are filtered by isTransientPacketRepositoryError before this result is used.
func isTransientRepositoryError(err error) bool {
	if err == nil || hasFatalTransportError(err) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, driver.ErrBadConn) {
		return true
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1205, 1213, 1020:
			return true
		}
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{
		"connection pool timeout", "timeout acquiring connection", "timed out waiting for connection",
		"pool exhausted", "database/sql: connection pool",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func isTransientPacketRepositoryError(ctx context.Context, session *gameSession, err error) bool {
	return isTransientRepositoryError(err) && !isFatalTransportOrSessionError(ctx, session, err)
}

func isFatalTransportOrSessionError(ctx context.Context, session *gameSession, err error) bool {
	if ctx != nil && ctx.Err() != nil || session != nil && session.loginRevoked.Load() || session != nil && session.ctx != nil && session.ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, errLoginReplaced) || hasFatalTransportError(err)
}

func hasFatalTransportError(err error) bool {
	if err == nil || err == context.DeadlineExceeded {
		return false
	}
	if _, ok := err.(net.Error); ok {
		return true
	}
	switch err {
	case io.EOF, io.ErrUnexpectedEOF, io.ErrShortWrite, io.ErrClosedPipe, net.ErrClosed, syscall.EPIPE, syscall.ECONNRESET:
		return true
	}
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		for _, child := range e.Unwrap() {
			if hasFatalTransportError(child) {
				return true
			}
		}
	case interface{ Unwrap() error }:
		return hasFatalTransportError(e.Unwrap())
	}
	return false
}

func (p *gameSession) noteTransientPacketError(now time.Time) (count int, emit bool) {
	if p == nil {
		return 0, false
	}
	p.transientPacketMu.Lock()
	defer p.transientPacketMu.Unlock()
	cutoff := now.Add(-10 * time.Second)
	kept := p.transientPacketErrors[:0]
	for _, at := range p.transientPacketErrors {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	p.transientPacketErrors = append(kept, now)
	count = len(p.transientPacketErrors)
	emit = p.transientPacketLastLog.IsZero() || now.Sub(p.transientPacketLastLog) >= time.Second
	if emit {
		p.transientPacketLastLog = now
	}
	return count, emit
}

// A local query deadline may expire without canceling the session. Keep its
// snapshot values while giving one read a fresh budget, bound to session life.
func retryPacketReadDeadline(ctx context.Context, session *gameSession, err error, retry func(context.Context) error) error {
	if !isPurePacketReadDeadline(err) {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() == context.Canceled {
		return context.Canceled
	}
	if session != nil {
		if session.loginRevoked.Load() {
			return errLoginReplaced
		}
		if session.ctx != nil && session.ctx.Err() != nil {
			return session.ctx.Err()
		}
	}
	retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if session != nil && session.ctx != nil {
		stop := context.AfterFunc(session.ctx, cancel)
		defer stop()
	}
	return retry(retryCtx)
}

func (s *Service) sceneDisplayReadError(session *gameSession, strict, hasCharacter bool, field string, err error) error {
	if err != nil && strict && hasCharacter && isPurePacketReadDeadline(err) &&
		(session == nil || !session.loginRevoked.Load() && (session.ctx == nil || session.ctx.Err() == nil)) {
		s.logWarn("dnfbridge scene display read degraded", "field", field, "error", err)
		return nil
	}
	if strict {
		return err
	}
	return nil
}
