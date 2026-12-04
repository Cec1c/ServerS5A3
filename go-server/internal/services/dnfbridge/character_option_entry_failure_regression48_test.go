package dnfbridge

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"

	dnfproto "longheng.io/server/internal/modules/dnf/protocol"
)

// Locate the real write carrying op390, then fail the entire reentry batch.
// A failed encoded batch retires its connection; recovery uses a fresh login.
var errReview48Write = errors.New("review48 injected 390 write failure")

type review48CountingConn struct {
	bufferConn
	writes []int
}

func (c *review48CountingConn) Write(p []byte) (int, error) {
	n, err := c.bufferConn.Write(p)
	c.writes = append(c.writes, n)
	return n, err
}

// review48Seed 用真实 op4 选角 + 447 保存准备同一条连接上的 30(B)/29(A) 两个角色。
func review48Seed(t *testing.T, s *Service, se *gameSession) {
	t.Helper()
	seed := scope44Fresh(se, "review48-seed-B")
	scope44Select(t, s, seed, 30)
	scope44Save(t, s, seed, scope44Body(0x22))
	scope44Select(t, s, se, 29)
	scope44Save(t, s, se, scope44Body(0x11))
}

// review48Reenter 走真实 op7→op8→op4 再入场（与作者 44 批同一条链）。
func review48Reenter(t *testing.T, s *Service, se *gameSession) {
	t.Helper()
	scope44Upper(t, s, se, 7, nil)
	scope44Upper(t, s, se, 8, nil)
	scope44Select(t, s, se, 30)
}

func review48Count390(t *testing.T, raw []byte) int {
	t.Helper()
	count := 0
	for _, p := range splitAllCurrentGameServerUpperPackets(t, raw) {
		if p.Header.Classification == 0 && p.Header.MsgID == 390 {
			count++
		}
	}
	return count
}

func TestReview48FailedSceneBatchClosesAndReentersOnNewConnection(t *testing.T) {
	s, se, _ := scope44Fixture(t)
	review48Seed(t, s, se)
	base := se.conn.(*bufferConn)
	base.write.Reset()

	// ---- pass1：正常流程，定位携带 390 的写序号 k ----
	cc := &review48CountingConn{}
	se.conn = cc
	review48Reenter(t, s, se)
	k, offset := 0, 0
	raw := cc.bufferConn.write.Bytes()
	for i, n := range cc.writes {
		chunk := raw[offset : offset+n]
		offset += n
		if review48Count390(t, chunk) > 0 {
			k = i + 1 // failNthDungeonWriteConn 是 1 基
		}
	}
	if k == 0 {
		t.Fatal("normal flow emitted no 390 write to target")
	}
	t.Logf("review48 located 390 at write #%d (of %d writes)", k, len(cc.writes))

	// ---- pass2：同构新实例，在 k 处注入真实写错误 ----
	s2, se2, _ := scope44Fixture(t)
	review48Seed(t, s2, se2)
	se2.conn.(*bufferConn).write.Reset()
	fc := &review48BatchFailureConn{failNthDungeonWriteConn: failNthDungeonWriteConn{failAt: k, err: errReview48Write}}
	se2.conn = fc
	scope44Upper(t, s2, se2, 7, nil)
	scope44Upper(t, s2, se2, 8, nil)
	row := -1
	for i, c := range se2.currentRenameRoster {
		if numericCharacterID(c) == 30 {
			row = i
		}
	}
	if row < 0 {
		t.Fatal("target missing from actual selector roster")
	}
	body := make([]byte, 2)
	binary.LittleEndian.PutUint16(body, uint16(row))
	packet, err := dnfproto.BuildChannelPacket(4, body, 2, dnfproto.DefaultChannelClassification)
	if err != nil {
		t.Fatal(err)
	}
	err = s2.callGameSession(context.Background(), se2, "review48-failed-reentry", func() error {
		return s2.handleGameStreamPacket(se2, dnfproto.LatestGameStreamPacket{Kind: dnfproto.LatestGameStreamUpper, Data: packet})
	})
	if !errors.Is(err, errReview48Write) || !fc.closed {
		t.Fatalf("batch error=%v closed=%t", err, fc.closed)
	}
	if got := review48Count390(t, fc.bufferConn.write.Bytes()); got != 0 {
		t.Fatalf("failed batch published %d options", got)
	}
	// Earlier selector packets are legal; no town scene packet from the failed
	// batch may have escaped before its single flush.
	for _, packet := range splitAllCurrentGameServerUpperPackets(t, fc.bufferConn.write.Bytes()) {
		if packet.Header.Classification == 0 && (packet.Header.MsgID == 24 || packet.Header.MsgID == 19) {
			t.Fatalf("partial scene escaped: %+v", packet.Header)
		}
	}
	s2.unbindGameSession(se2)
	fresh := scope44Fresh(se2, "review48-recovered-login")
	scope44Select(t, s2, fresh, 29)
	fresh.conn.(*bufferConn).write.Reset()
	review48Reenter(t, s2, fresh)
	if got := review48Count390(t, fresh.conn.(*bufferConn).write.Bytes()); got != 1 || !fresh.characterOptionNoticeSent {
		t.Fatalf("fresh connection replay=%d gate=%t", got, fresh.characterOptionNoticeSent)
	}
}

type review48BatchFailureConn struct {
	failNthDungeonWriteConn
	closed bool
}

func (c *review48BatchFailureConn) Close() error { c.closed = true; return nil }

// Cold selection waits for the real progress36 request and writes op390 on
// its own. Its caller must leave the notice gate open when that write fails.
func TestReview48ColdNoticeWriteFailureKeepsGateOpen(t *testing.T) {
	s, seed, _ := scope44Fixture(t)
	review48Seed(t, s, seed)
	cold := scope44Fresh(seed, "review48-cold-failure")
	scope44Upper(t, s, cold, 8, nil)
	scope44Select(t, s, cold, 29)
	if cold.characterOptionNoticeSent {
		t.Fatal("cold selection replayed options before progress36")
	}
	conn := &review48ColdNoticeFailureConn{t: t}
	cold.conn = conn
	err := s.callGameSession(context.Background(), cold, "review48-cold-progress", func() error {
		return s.handleCurrentInitialTownProgress(cold, 36)
	})
	// This non-batched caller defers the notice after logging the failure.
	if err != nil || !conn.failed || conn.closed || cold.characterOptionNoticeSent {
		t.Fatalf("cold failure err=%v failed=%t closed=%t gate=%t", err, conn.failed, conn.closed, cold.characterOptionNoticeSent)
	}
	if got := review48Count390(t, conn.write.Bytes()); got != 0 {
		t.Fatalf("failed cold write published %d notices", got)
	}
	s.unbindGameSession(cold)
	fresh := scope44Fresh(seed, "review48-cold-recovery")
	scope44Upper(t, s, fresh, 8, nil)
	scope44Select(t, s, fresh, 29)
	if err := s.callGameSession(context.Background(), fresh, "review48-cold-recovery-progress", func() error {
		return s.handleCurrentInitialTownProgress(fresh, 36)
	}); err != nil {
		t.Fatal(err)
	}
	if got := review48Count390(t, fresh.conn.(*bufferConn).write.Bytes()); got != 1 || !fresh.characterOptionNoticeSent {
		t.Fatalf("cold recovery replay=%d gate=%t", got, fresh.characterOptionNoticeSent)
	}
}

type review48ColdNoticeFailureConn struct {
	bufferConn
	t      *testing.T
	failed bool
	closed bool
}

func (c *review48ColdNoticeFailureConn) Write(wire []byte) (int, error) {
	packets := splitAllCurrentGameServerUpperPackets(c.t, wire)
	for _, packet := range packets {
		if packet.Header.Classification == 0 && packet.Header.MsgID == 390 {
			if len(packets) != 1 {
				c.t.Fatal("cold notice unexpectedly belongs to a scene batch")
			}
			c.failed = true
			return 0, errReview48Write
		}
	}
	return c.bufferConn.Write(wire)
}

func (c *review48ColdNoticeFailureConn) Close() error { c.closed = true; return nil }
