package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"sync/atomic"
	"testing"

	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

type countingEquipmentRepo struct {
	repo.EquipmentRepository
	loads atomic.Int64
}

func (r *countingEquipmentRepo) Load(ctx context.Context, id string) (repo.EquipmentRecord, bool, error) {
	r.loads.Add(1)
	return r.EquipmentRepository.Load(ctx, id)
}

func TestPrivateCombatSnapshotCacheReducesRepeatedReadQueriesAndInvalidatesOnWrite(t *testing.T) {
	ctx := context.Background()
	g := memory.NewMemoryGroup()
	eqCounter := &countingEquipmentRepo{EquipmentRepository: g.Equipment}
	g.Equipment = eqCounter
	if err := g.Character.Save(ctx, repo.CharacterRecord{CharacterID: "77", AccountID: "acc-77", Name: "Tester", Level: 90}); err != nil {
		t.Fatal(err)
	}
	conn := &bufferConn{}
	p := &gameSession{conn: conn, selectedCharacterID: 77}
	s := &Service{
		repositoryProvider: func() (repo.Group, bool) { return g, true },
		gameSessions:       map[uint16]*gameSession{77: p},
	}

	sendReq := func(action byte, seq uint32, val uint32) []byte {
		t.Helper()
		conn.write.Reset()
		q := make([]byte, 24)
		copy(q, "CFQ1")
		binary.LittleEndian.PutUint16(q[4:], 2)
		q[6] = action
		q[7] = 1
		binary.LittleEndian.PutUint32(q[8:], seq)
		binary.LittleEndian.PutUint32(q[12:], 55)
		binary.LittleEndian.PutUint32(q[16:], val)
		if err := s.handlePrivateClientFeatures(p, 1, q); err != nil {
			t.Fatal(err)
		}
		pkt, rest := splitGameServerUpperPacket(t, conn.write.Bytes())
		if pkt.Header.MsgID != privateClientFeaturesOpcode || len(rest) != 0 {
			t.Fatalf("unexpected response msg=%d rest=%d", pkt.Header.MsgID, len(rest))
		}
		return pkt.Body
	}

	b1 := sendReq(0, 101, 0)
	b2 := sendReq(0, 102, 0)
	b3 := sendReq(0, 103, 0)
	if eqCounter.loads.Load() != 1 {
		t.Fatalf("expected 1 equipment DB load for 3 rapid polls, got %d", eqCounter.loads.Load())
	}
	if binary.LittleEndian.Uint32(b2[8:]) != 102 || binary.LittleEndian.Uint32(b3[8:]) != 103 {
		t.Fatalf("request echo seq not preserved on cache hit: b2=%d b3=%d", binary.LittleEndian.Uint32(b2[8:]), binary.LittleEndian.Uint32(b3[8:]))
	}
	if !bytes.Equal(b1[16:], b2[16:]) {
		t.Fatalf("cached response payload diverged from fresh response")
	}

	// 写入热键必须立即失效缓存，后续只读轮询应重新读库并看到新值。
	_ = sendReq(5, 104, 0x20041)
	b4 := sendReq(0, 105, 0)
	if binary.LittleEndian.Uint32(b4[384+1*4:]) != 0x20041 {
		t.Fatalf("expected updated hotkey after write invalidation, got %x", binary.LittleEndian.Uint32(b4[384+1*4:]))
	}
	if eqCounter.loads.Load() != 3 {
		t.Fatalf("expected load count=3 (poll1 + write + post-write poll), got %d", eqCounter.loads.Load())
	}

	// 非 CFQ1 的装备/宠物/称号/切角变更经 invalidateTownMode0Actor 必须立即失效缓存。
	s.invalidateTownMode0Actor(p)
	_ = sendReq(0, 106, 0)
	if eqCounter.loads.Load() != 4 {
		t.Fatalf("expected invalidateTownMode0Actor to bust combat snapshot cache, loads=%d want=4", eqCounter.loads.Load())
	}
	s.invalidateTownMode0Character(77)
	_ = sendReq(0, 107, 0)
	if eqCounter.loads.Load() != 5 {
		t.Fatalf("expected invalidateTownMode0Character to bust combat snapshot cache, loads=%d want=5", eqCounter.loads.Load())
	}
}

func TestNoteLoginMode1SendReleasesOlderBodiesAndBoundsTrace(t *testing.T) {
	s := &Service{}
	session := &gameSession{connID: "c1", selectedCharacterID: 77}

	// 非装备帧不保留 Body。
	nonEquip := make([]byte, 64)
	s.noteLoginMode1Send(session, nonEquip, "non-equip")
	if len(session.loginMode1Trace) != 1 || session.loginMode1Trace[0].Body != nil {
		t.Fatalf("expected non-equipment frame to drop body, got %+v", session.loginMode1Trace)
	}

	// 大量发送时总条目受 maxLoginMode1TraceEntries 约束。
	for i := 0; i < 150; i++ {
		s.noteLoginMode1Send(session, nonEquip, "loop")
	}
	if len(session.loginMode1Trace) > maxLoginMode1TraceEntries {
		t.Fatalf("trace grew unbounded: %d > %d", len(session.loginMode1Trace), maxLoginMode1TraceEntries)
	}
}
