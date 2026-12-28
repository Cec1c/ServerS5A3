package dnfbridge

import (
	"context"
	"database/sql/driver"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func TestIsTransientRepositoryErrorClassifiesStorageFailuresOnly(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		want bool
	}{
		{"deadline", context.DeadlineExceeded, true},
		{"bad connection", driver.ErrBadConn, true},
		{"lock wait", &mysql.MySQLError{Number: 1205}, true},
		{"deadlock", &mysql.MySQLError{Number: 1213}, true},
		{"record changed", &mysql.MySQLError{Number: 1020}, true},
		{"pool timeout", errors.New("connection pool timeout while acquiring connection"), true},
		{"closed socket", net.ErrClosed, false},
		{"eof", errors.New("EOF"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := isTransientRepositoryError(test.err); got != test.want {
				t.Fatalf("isTransientRepositoryError(%v)=%t want %t", test.err, got, test.want)
			}
		})
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if isTransientPacketRepositoryError(context.Background(), &gameSession{ctx: canceled}, context.DeadlineExceeded) {
		t.Fatal("canceled session accepted transient error")
	}
}

func TestTransientPacketErrorWindowTripsAtTwenty(t *testing.T) {
	p := &gameSession{}
	now := time.Unix(100, 0)
	for i := 1; i <= 19; i++ {
		count, _ := p.noteTransientPacketError(now)
		if count != i {
			t.Fatalf("count=%d want %d", count, i)
		}
	}
	count, _ := p.noteTransientPacketError(now)
	if count != 20 {
		t.Fatalf("circuit count=%d want 20", count)
	}
	count, _ = p.noteTransientPacketError(now.Add(11 * time.Second))
	if count != 1 {
		t.Fatalf("expired window count=%d want 1", count)
	}
}
