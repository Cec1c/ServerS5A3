package dnfbridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"
	"time"

	r "longheng.io/server/internal/modules/dnf/repository"
)

type packetErrorSettings struct {
	r.SettingsRepository
	err    error
	before func()
}

func (s *packetErrorSettings) Load(ctx context.Context, key string) (r.SettingsRecord, bool, error) {
	if s.before != nil {
		s.before()
	}
	if s.err != nil {
		return r.SettingsRecord{}, false, s.err
	}
	return s.SettingsRepository.Load(ctx, key)
}

func TestGameStreamInputErrorClassification(t *testing.T) {
	for _, err := range []error{io.EOF, io.ErrUnexpectedEOF, net.ErrClosed, syscall.EPIPE, syscall.ECONNRESET,
		context.Canceled, errors.New("protocol"), &net.OpError{Op: "write", Net: "tcp", Err: context.DeadlineExceeded},
		errors.Join(context.DeadlineExceeded, io.EOF), errors.Join(context.DeadlineExceeded, &net.OpError{Op: "read", Net: "tcp", Err: io.EOF}), &net.DNSError{IsTimeout: true}, errors.Join(context.DeadlineExceeded, errors.New("decode"))} {
		if isNonFatalPacketError(context.Background(), &gameSession{}, markNonFatalPacketError(err)) {
			t.Fatalf("fatal accepted: %v", err)
		}
	}
	if isNonFatalPacketError(context.Background(), &gameSession{}, context.DeadlineExceeded) {
		t.Fatal("unmarked timeout accepted")
	}
	err := markNonFatalPacketError(fmt.Errorf("query: %w", context.DeadlineExceeded))
	if !isNonFatalPacketError(context.Background(), &gameSession{}, err) {
		t.Fatal("marked query rejected")
	}
	p := &gameSession{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !isFatalTransportOrSessionError(ctx, p, err) {
		t.Fatal("canceled parent accepted")
	}
	p.loginRevoked.Store(true)
	if !isFatalTransportOrSessionError(context.Background(), p, err) {
		t.Fatal("revoked login accepted")
	}
}

type packetPartialWriteConn struct{ *bufferConn }

func (c *packetPartialWriteConn) Write(p []byte) (int, error) {
	n, _ := c.bufferConn.Write(p[:len(p)/2])
	return n, &net.OpError{Op: "write", Net: "tcp", Err: context.DeadlineExceeded}
}
func TestGameStreamInputReadonlyFailureReplyWriteRemainsFatal(t *testing.T) {
	s, peers, repos, _ := rankingBridgeFixture(t)
	p := peers[0]
	p.conn = &packetPartialWriteConn{&bufferConn{}}
	repos.Settings = &packetErrorSettings{SettingsRepository: repos.Settings, err: context.DeadlineExceeded}
	s.repositoryProvider = func() (r.Group, bool) { return repos, true }
	err := s.handleCurrentGuildRankingBoard(p, []byte{1, 0, 1, 0})
	if err == nil || isNonFatalPacketError(context.Background(), p, err) || !hasFatalTransportError(err) {
		t.Fatal("partial failure response accepted", err)
	}
}

// Exercise framing, dispatch, complete failure response, classification, and
// the following packet over a real TCP-like stream (no handler injection).
func TestGameStreamInputReadOnlyDeadlineContinuesAndFatalCloses(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		err                   error
		cancel, revoked, keep bool
	}{
		{"deadline", context.DeadlineExceeded, false, false, true},
		{"eof", io.EOF, false, false, false}, {"closed", net.ErrClosed, false, false, false},
		{"ordinary", errors.New("query failure"), false, false, false},
		{"op_error", &net.OpError{Op: "read", Net: "tcp", Err: context.DeadlineExceeded}, false, false, false},
		{"joined", errors.Join(context.DeadlineExceeded, io.EOF), false, false, false},
		{"canceled", context.DeadlineExceeded, true, false, false},
		{"revoked", context.DeadlineExceeded, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, peers, repos, _ := rankingBridgeFixture(t)
			s.options.currentClientVersion = "official-24.9"
			t.Setenv("DNFBRIDGE_NATIVE_RESULT_DELIVERY", "off")
			server, client := net.Pipe()
			defer server.Close()
			defer client.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			p := peers[0]
			p.conn = server
			p.ctx = ctx
			repos.Settings = &packetErrorSettings{SettingsRepository: repos.Settings, err: tc.err, before: func() {
				if tc.cancel {
					cancel()
				}
				if tc.revoked {
					p.loginRevoked.Store(true)
				}
			}}
			s.repositoryProvider = func() (r.Group, bool) { return repos, true }
			done := make(chan struct{})
			go func() { defer close(done); defer server.Close(); s.handleGameStreamInput(ctx, p) }()
			_ = client.SetDeadline(time.Now().Add(3 * time.Second))
			packet := nativeResultTestPacket(1504, []byte{1, 0, 1, 0}).Data
			if _, err := client.Write(packet); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, 4096)
			n, err := client.Read(buf)
			if tc.cancel {
				if !errors.Is(err, io.EOF) {
					t.Fatal("canceled session wrote a response or stayed open", err)
				}
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("canceled stream did not exit")
				}
				return
			}
			if err != nil {
				t.Fatal("failure reply", err)
			}
			packets := splitAllCurrentGameServerUpperPackets(t, buf[:n])
			if len(packets) != 1 || packets[0].Body[0] != 0 {
				t.Fatal("missing full failure response")
			}
			if tc.keep {
				if _, err = client.Write(packet); err != nil {
					t.Fatal("next request", err)
				}
				if _, err = client.Read(buf); err != nil {
					t.Fatal("next response", err)
				}
				select {
				case <-done:
					t.Fatal("connection ended")
				default:
				}
				client.Close()
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("fatal/closed stream did not exit")
			}
		})
	}
}

func TestGameStreamInputRetryKeepsValuesAndSessionCancellation(t *testing.T) {
	cache := newPartyLoadingSnapshots()
	ctx, cancel := context.WithDeadline(context.WithValue(context.Background(), partyLoadingSnapshotKey{}, cache), time.Now().Add(-time.Second))
	defer cancel()
	parent, stop := context.WithCancel(context.Background())
	defer stop()
	err := retryPacketReadDeadline(ctx, &gameSession{ctx: parent}, context.DeadlineExceeded, func(fresh context.Context) error {
		if fresh.Err() != nil || fresh.Value(partyLoadingSnapshotKey{}) != cache {
			t.Fatal("retry lost budget or snapshot")
		}
		deadline, ok := fresh.Deadline()
		if !ok || time.Until(deadline) > time.Second {
			t.Fatal("retry unbounded")
		}
		stop()
		<-fresh.Done()
		return fresh.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
