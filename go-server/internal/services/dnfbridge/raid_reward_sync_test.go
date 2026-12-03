package dnfbridge

import (
	"encoding/binary"
	"reflect"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/raid"
)

type antonSyncDecodedCard struct {
	owner     uint16
	cardIndex byte
	itemCount int
}

type antonSyncWireSummary struct {
	noti599 int
	acks659 int
	acks660 int
	states  []byte
	kind1   [][]antonSyncDecodedCard
	kind0   [][]antonSyncDecodedCard
	kind3   [][]antonSyncDecodedCard
}

func decodeAntonSyncWire(t *testing.T, stream []byte) antonSyncWireSummary {
	t.Helper()
	var out antonSyncWireSummary
	for len(stream) > 0 {
		pkt, rest := splitGameServerUpperPacket(t, stream)
		stream = rest
		if pkt.Header.Classification == 1 {
			switch pkt.Header.MsgID {
			case 659:
				out.acks659++
			case 660:
				out.acks660++
			}
			continue
		}
		switch pkt.Header.MsgID {
		case 599:
			out.noti599++
		case 587:
			if len(pkt.Body) == 2 && pkt.Body[1] == 0 {
				out.states = append(out.states, pkt.Body[0])
			}
		case 600:
			if len(pkt.Body) < 2 {
				t.Fatalf("short NOTI600: %x", pkt.Body)
			}
			kind, count, off := pkt.Body[0], int(pkt.Body[1]), 2
			cards := make([]antonSyncDecodedCard, 0, count)
			for i := 0; i < count; i++ {
				if off+4 > len(pkt.Body) {
					t.Fatalf("truncated NOTI600 card: %x", pkt.Body)
				}
				owner := binary.LittleEndian.Uint16(pkt.Body[off:])
				cardIndex := pkt.Body[off+2]
				itemCount := int(pkt.Body[off+3])
				off += 4 + itemCount*8
				if off > len(pkt.Body) {
					t.Fatalf("truncated NOTI600 items: %x", pkt.Body)
				}
				cards = append(cards, antonSyncDecodedCard{owner: owner, cardIndex: cardIndex, itemCount: itemCount})
			}
			switch kind {
			case 0:
				out.kind0 = append(out.kind0, cards)
			case 1:
				out.kind1 = append(out.kind1, cards)
			case 3:
				out.kind3 = append(out.kind3, cards)
			}
		}
	}
	return out
}

func TestAntonSyncClockAndBoundaries(t *testing.T) {
	t0 := time.Unix(1000, 0)
	f := &currentAntonRewardFlow{
		Mode:          1,
		Phase:         0,
		Single:        false,
		CompletedAt:   t0,
		Configuration: raid.AntonFlowConfiguration{PhaseBreakSeconds: 600, MovieEndSeconds: [4]uint32{20, 20, 20, 20}},
		PartyOpenAt:   t0.Add(2 * time.Second),
		Recipients:    []currentAntonRewardRecipient{{CharacterID: 1}, {CharacterID: 2}},
		Party:         map[uint16]*currentAntonRewardCard{},
		Squad:         map[uint16]*currentAntonRewardCard{},
	}
	// 未收到牌面的人，自动翻牌时刻对齐在 PartyOpenAt + 15s。
	if got := currentRaidOwnerPartySelectAt(f, 2); !got.Equal(f.PartyOpenAt.Add(15 * time.Second)) {
		t.Fatalf("fallback select at=%v want %v", got, f.PartyOpenAt.Add(15*time.Second))
	}
	// 1 号翻完、2 号未翻：双方都不能提前进入团队牌，团队奖励也不落库。
	f.Party[1] = &currentAntonRewardCard{Card: 0}
	markCurrentRaidCardCommitted(f.Party[1], t0.Add(5*time.Second), true)
	if currentRaidTeamRewardGrantReady(f, t0.Add(5*time.Second)) {
		t.Fatal("team grant started before all party cards committed")
	}
	if currentRaidOwnerSquadReady(f, 1, t0.Add(5*time.Second)) {
		t.Fatal("owner 1 entered team stage before peer finished party card")
	}
	// 2 号也翻完：立刻允许团队奖励后台落库，但还要停满 3 秒才切团队牌显示。
	commitAt := t0.Add(7 * time.Second)
	f.Party[2] = &currentAntonRewardCard{Card: 2}
	markCurrentRaidCardCommitted(f.Party[2], commitAt, true)
	markCurrentAntonPartyCommittedLocked(f, commitAt)
	if !currentRaidTeamRewardGrantReady(f, commitAt) {
		t.Fatal("team grant did not start once all party cards committed")
	}
	if currentRaidOwnerSquadReady(f, 1, commitAt.Add(2*time.Second)) || currentRaidOwnerSquadReady(f, 2, commitAt.Add(2*time.Second)) {
		t.Fatal("team display opened before 3s hold elapsed")
	}
	if !currentRaidOwnerSquadReady(f, 1, commitAt.Add(3*time.Second)) || !currentRaidOwnerSquadReady(f, 2, commitAt.Add(3*time.Second)) {
		t.Fatal("team display did not open together after 3s hold")
	}
	if got := currentRaidTeamDisplayWindow(f); got != 8*time.Second {
		t.Fatalf("team display window=%v want 8s", got)
	}
}

func TestRealPVFAntonSyncFullFlowPhase0AndPhase1(t *testing.T) {
	for _, phase := range []string{"anton_phase0", "anton_phase1"} {
		t.Run(phase, func(t *testing.T) {
			f, sessions := r195MovieStageFixture(t, phase)
			warmAntonRewardQuestFixture(t, f)
			ensureRaidRewardAccount(t, f, "account-20")
			pA, pB := sessions[0], sessions[1]
			b := f.state.Battle
			flow := b.RewardFlow[b.Phase]
			if phase == "anton_phase0" {
				now := time.Now()
				b.PhaseCompletedAt = now
				flow.CompletedAt = now
				flow.AutoSelectAt = now.Add(2 * currentAntonMovieWindow(flow))
				flow.PartyShownAt = time.Time{}
				flow.PartySelectAfter = nil
			} else {
				flow.PartyShownAt = time.Time{}
				flow.PartySelectAfter = nil
			}
			for _, p := range sessions {
				p.conn.(*bufferConn).write.Reset()
			}

			// 1) A 按 ESC（659(0)）：必须立即回 659 ACK + NOTI599 弹出确认框，且不释放跳过、不开翻牌；
			// 1 秒内连按只回 ACK，不重复发 NOTI599。
			dispatchAntonCardRequest(t, f, pA, 659, []byte{0})
			dispatchAntonCardRequest(t, f, pA, 659, []byte{0})
			wA := decodeAntonSyncWire(t, pA.conn.(*bufferConn).write.Bytes())
			if wA.acks659 != 2 || wA.noti599 != 1 || len(wA.states) != 0 {
				t.Fatalf("ESC must immediately open prompt once without opening cards: %+v", wA)
			}
			if !b.MovieSkipReleased[b.Phase].IsZero() || !flow.PartyOpenAt.IsZero() {
				t.Fatal("659(0) must not release movie skip or open party screen")
			}

			// 2) A 在确认框点【确定】（659(1)）：仅 1 票 < 2，只回 659 ACK，绝不发 587 state4，A 留在动画内等待。
			pA.conn.(*bufferConn).write.Reset()
			pB.conn.(*bufferConn).write.Reset()
			dispatchAntonCardRequest(t, f, pA, 659, []byte{1})
			if err := f.service.sendCurrentAntonRewardFlowProjection(pA, cloneRuntimeRaidState(*f.state)); err != nil {
				t.Fatal(err)
			}
			wA = decodeAntonSyncWire(t, pA.conn.(*bufferConn).write.Bytes())
			if wA.acks659 != 1 || wA.noti599 != 0 || len(wA.states) != 0 || len(wA.kind1) != 0 {
				t.Fatalf("first confirmer must be held in movie: %+v", wA)
			}
			if !b.MovieSkipReleased[b.Phase].IsZero() || !flow.PartyOpenAt.IsZero() {
				t.Fatal("single 659(1) vote prematurely released movie skip or opened party screen")
			}
			if pB.conn.(*bufferConn).write.Len() != 0 {
				t.Fatal("first confirmer must not push anything to peer B")
			}

			// 3) B 按 ESC（659(0)）正常弹出确认框 -> B 点【确定】（659(1)）：凑满 2 票！
			// 立刻开放 PartyOpenAt，B 当帧收到 659 ACK + 587 state4，A 通过广播立刻收到 587 state4（无假占位卡）。
			pA.conn.(*bufferConn).write.Reset()
			pB.conn.(*bufferConn).write.Reset()
			dispatchAntonCardRequest(t, f, pB, 659, []byte{0})
			wBPrompt := decodeAntonSyncWire(t, pB.conn.(*bufferConn).write.Bytes())
			if wBPrompt.acks659 != 1 || wBPrompt.noti599 != 1 {
				t.Fatalf("B ESC did not receive prompt: %+v", wBPrompt)
			}
			pB.conn.(*bufferConn).write.Reset()
			dispatchAntonCardRequest(t, f, pB, 659, []byte{1})
			if b.MovieSkipReleased[b.Phase].IsZero() || flow.PartyOpenAt.IsZero() {
				t.Fatal("second 659(1) vote did not immediately release skip and open party screen")
			}
			if err := f.service.deliverHeldCurrentAntonPartyScreen(pA, cloneRuntimeRaidState(*f.state)); err != nil {
				t.Fatal(err)
			}
			wA = decodeAntonSyncWire(t, pA.conn.(*bufferConn).write.Bytes())
			wB := decodeAntonSyncWire(t, pB.conn.(*bufferConn).write.Bytes())
			if !reflect.DeepEqual(wA.states, []byte{4}) || len(wA.kind1) != 0 || len(wA.kind0) != 0 || wA.noti599 != 0 {
				t.Fatalf("A must receive only state4 without placeholder cards or NOTI599: %+v", wA)
			}
			if wB.acks659 != 1 || !reflect.DeepEqual(wB.states, []byte{4}) || len(wB.kind1) != 0 || len(wB.kind0) != 0 {
				t.Fatalf("B must receive ACK + state4 without placeholder cards: %+v", wB)
			}

			// 3b) 开页后迟到的 659(0) / 659(1) 只回 ACK，绝不重发 NOTI599 或 587 state4。
			pA.conn.(*bufferConn).write.Reset()
			dispatchAntonCardRequest(t, f, pA, 659, []byte{0})
			dispatchAntonCardRequest(t, f, pA, 659, []byte{1})
			wALate := decodeAntonSyncWire(t, pA.conn.(*bufferConn).write.Bytes())
			if wALate.acks659 != 2 || wALate.noti599 != 0 || len(wALate.states) != 0 {
				t.Fatalf("late 659 after party open must only ACK: %+v", wALate)
			}

			// 4) A 先点击 1 号牌：A 收到自己的 1 号牌；
			// 关键（已翻牌门禁）：B 尚未点牌（可能还在 stage=1），绝不提前给 B 推 NOTI600 kind=1！
			pA.conn.(*bufferConn).write.Reset()
			pB.conn.(*bufferConn).write.Reset()
			dispatchAntonCardRequest(t, f, pA, 660, []byte{1, 1})
			if err := f.service.sendCurrentAntonRewardFlowProjection(pB, cloneRuntimeRaidState(*f.state)); err != nil {
				t.Fatal(err)
			}
			wA = decodeAntonSyncWire(t, pA.conn.(*bufferConn).write.Bytes())
			wB = decodeAntonSyncWire(t, pB.conn.(*bufferConn).write.Bytes())
			if len(wA.kind1) != 1 || len(wA.kind1[0]) != 1 || wA.kind1[0][0].owner != 19 || wA.kind1[0][0].cardIndex != 1 || wA.kind1[0][0].itemCount == 0 {
				t.Fatalf("A own card reveal invalid: %+v", wA)
			}
			if len(wB.kind1) != 0 || len(wB.kind0) != 0 || len(wB.kind3) != 0 || len(wB.states) != 0 {
				t.Fatalf("uncommitted B must NOT receive peer kind=1 before B commits (prevents stage=1 reset lock): %+v", wB)
			}

			// 5) B 点击 0 号牌：
			//   - B 在 660 回复当帧即一次性收到完整两张牌 [A@1, B@0]；
			//   - 紧随其后的 projection 对 B 零重复发包；
			//   - 已翻牌的 A 通过 projection 立即收到完整两张牌 [A@1, B@0]；
			//   - 双方都尚未切团队牌。
			pA.conn.(*bufferConn).write.Reset()
			pB.conn.(*bufferConn).write.Reset()
			dispatchAntonCardRequest(t, f, pB, 660, []byte{1, 0})
			wBDirect := decodeAntonSyncWire(t, pB.conn.(*bufferConn).write.Bytes())
			if len(wBDirect.kind1) != 1 || len(wBDirect.kind1[0]) != 2 ||
				wBDirect.kind1[0][0].owner != 19 || wBDirect.kind1[0][0].cardIndex != 1 || wBDirect.kind1[0][0].itemCount == 0 ||
				wBDirect.kind1[0][1].owner != 20 || wBDirect.kind1[0][1].cardIndex != 0 || wBDirect.kind1[0][1].itemCount == 0 {
				t.Fatalf("B 660 reply must reveal both [19@1, 20@0] immediately: %+v", wBDirect)
			}
			pB.conn.(*bufferConn).write.Reset()
			if err := f.service.sendCurrentAntonRewardFlowProjection(pB, cloneRuntimeRaidState(*f.state)); err != nil {
				t.Fatal(err)
			}
			if pB.conn.(*bufferConn).write.Len() != 0 {
				t.Fatalf("B projection duplicated identical kind=1 list: %+v", decodeAntonSyncWire(t, pB.conn.(*bufferConn).write.Bytes()))
			}
			if err := f.service.sendCurrentAntonRewardFlowProjection(pA, cloneRuntimeRaidState(*f.state)); err != nil {
				t.Fatal(err)
			}
			wA = decodeAntonSyncWire(t, pA.conn.(*bufferConn).write.Bytes())
			if len(wA.kind1) != 1 || len(wA.kind1[0]) != 2 ||
				wA.kind1[0][0].owner != 19 || wA.kind1[0][0].cardIndex != 1 ||
				wA.kind1[0][1].owner != 20 || wA.kind1[0][1].cardIndex != 0 {
				t.Fatalf("A did not receive both real cards [19@1, 20@0]: %+v", wA)
			}
			if len(wA.kind3) != 0 || len(wBDirect.kind3) != 0 {
				t.Fatal("team card sent before 3s hold")
			}

			// 6) 后台推进：全团普通牌已提交 -> 团队奖励立即静默落库，2 秒后仍未展示；满 3 秒全团同时切团队牌。
			commitAt := flow.PartyCommittedAt
			if _, errs := f.service.advanceCurrentAntonRewardFlows(commitAt.Add(2*time.Second), zeroAntonRoll); len(errs) != 0 {
				t.Fatal(errs)
			}
			if flow.Squad[19] == nil || !flow.Squad[19].Committed || flow.Squad[20] == nil || !flow.Squad[20].Committed {
				t.Fatal("squad pool did not commit for both owners during 3s hold")
			}
			if !flow.SquadShownAt.IsZero() {
				t.Fatal("SquadShownAt opened before 3s hold")
			}
			if _, errs := f.service.advanceCurrentAntonRewardFlows(commitAt.Add(3*time.Second), zeroAntonRoll); len(errs) != 0 {
				t.Fatal(errs)
			}
			if flow.SquadShownAt.IsZero() || !flow.FinishedAt.IsZero() {
				t.Fatalf("expected SquadShownAt set and FinishedAt still pending: shown=%v finished=%v", flow.SquadShownAt, flow.FinishedAt)
			}
			pA.conn.(*bufferConn).write.Reset()
			pB.conn.(*bufferConn).write.Reset()
			if err := f.service.sendCurrentAntonRewardFlowProjection(pA, cloneRuntimeRaidState(*f.state)); err != nil {
				t.Fatal(err)
			}
			if err := f.service.sendCurrentAntonRewardFlowProjection(pB, cloneRuntimeRaidState(*f.state)); err != nil {
				t.Fatal(err)
			}
			wA = decodeAntonSyncWire(t, pA.conn.(*bufferConn).write.Bytes())
			wB = decodeAntonSyncWire(t, pB.conn.(*bufferConn).write.Bytes())
			if len(wA.kind3) != 1 || len(wA.kind3[0]) != 2 || len(wB.kind3) != 1 || len(wB.kind3[0]) != 2 {
				t.Fatalf("both members must receive full team reward list together: A=%+v B=%+v", wA, wB)
			}
			if len(wA.states) != 0 || len(wB.states) != 0 || len(wA.kind1) != 0 || len(wB.kind1) != 0 {
				t.Fatalf("team stage must not resend state4 or duplicate kind1: A=%+v B=%+v", wA, wB)
			}

			// 7) 团队牌展示 7 秒不结束，满 8 秒一阶段进入休整（可开二阶段）、二阶段标记 FinishedAt。
			if _, errs := f.service.advanceCurrentAntonRewardFlows(flow.SquadShownAt.Add(7*time.Second), zeroAntonRoll); len(errs) != 0 || !flow.FinishedAt.IsZero() {
				t.Fatalf("finished before 8s team display window: finished=%v errs=%v", flow.FinishedAt, errs)
			}
			if _, errs := f.service.advanceCurrentAntonRewardFlows(flow.SquadShownAt.Add(8*time.Second), zeroAntonRoll); len(errs) != 0 || flow.FinishedAt.IsZero() {
				t.Fatalf("did not finish after 8s team display window: finished=%v errs=%v", flow.FinishedAt, errs)
			}
			if b.Phase == 0 {
				if flow.BreakUntil.IsZero() || !currentRaidRewardFlowSettlementReady(flow, flow.FinishedAt) {
					t.Fatal("phase 0 did not enter break ready for phase 1")
				}
			}
		})
	}
}

func TestRealPVFAntonSyncNonSkipperGetsState4AndSameSlotCollision(t *testing.T) {
	f, sessions, _ := phase0RewardFlowWithGroups(t, []byte{1, 1, 2})
	ensureRaidRewardAccount(t, f, "account-20")
	ensureRaidRewardAccount(t, f, "account-21")
	pA, pB, pC := sessions[0], sessions[1], sessions[2]
	r195RewardParty(t, f.service, 19, 20)

	b := f.state.Battle
	flow := b.RewardFlow[0]
	now := time.Now()
	b.PhaseCompletedAt = now
	flow.CompletedAt = now
	flow.AutoSelectAt = now.Add(2 * currentAntonMovieWindow(flow))
	flow.PartyShownAt = time.Time{}
	flow.PartySelectAfter = nil
	for _, p := range []*gameSession{pA, pB, pC} {
		p.conn = &bufferConn{}
		if err := f.service.sendCurrentAntonTerminalResult(p, cloneRuntimeRaidState(*f.state)); err != nil {
			t.Fatal(err)
		}
		p.conn.(*bufferConn).write.Reset()
	}
	f.conn = pA.conn.(*bufferConn)

	// A、B 两人点确定跳过，C 从未按过 ESC：C 必须立刻收到 587 state4（异步广播或同步补发二选一且严格仅 1 次）！
	dispatchAntonCardRequest(t, f, pA, 659, []byte{1})
	if !flow.PartyOpenAt.IsZero() {
		t.Fatal("1 of 3 opened party screen prematurely")
	}
	for _, p := range []*gameSession{pA, pB, pC} {
		p.conn.(*bufferConn).write.Reset()
	}
	dispatchAntonCardRequest(t, f, pB, 659, []byte{1})
	if flow.PartyOpenAt.IsZero() {
		t.Fatal("2 of 3 did not open party screen immediately")
	}
	for _, p := range []*gameSession{pA, pC} {
		if err := f.service.deliverHeldCurrentAntonPartyScreen(p, cloneRuntimeRaidState(*f.state)); err != nil {
			t.Fatal(err)
		}
		var raw []byte
		_ = f.service.withGameWire(p, func() error {
			raw = append([]byte(nil), p.conn.(*bufferConn).write.Bytes()...)
			return nil
		})
		w := decodeAntonSyncWire(t, raw)
		if !reflect.DeepEqual(w.states, []byte{4}) || len(w.kind1) != 0 {
			t.Fatalf("char %d must receive state4 immediately when 2 peers confirm skip: %+v", p.selectedCharacterID, w)
		}
	}

	// 同牌位撞车避让：A 先翻 1 号牌，B（门禁下未提前看到 A）也点击 1 号牌 ->
	// 服务端自动将 B 放入 0 号空位，并在 B 的 660 回复中一次性下发 [A@1, B@0]；
	// 独立组队的 C 点 0 号牌只看到自己 [C@0]，与 A/B 互不串队。
	pA.conn.(*bufferConn).write.Reset()
	pB.conn.(*bufferConn).write.Reset()
	pC.conn.(*bufferConn).write.Reset()
	dispatchAntonCardRequest(t, f, pA, 660, []byte{1, 1})
	dispatchAntonCardRequest(t, f, pB, 660, []byte{1, 1})
	wB := decodeAntonSyncWire(t, pB.conn.(*bufferConn).write.Bytes())
	if len(wB.kind1) != 1 || len(wB.kind1[0]) != 2 ||
		wB.kind1[0][0].owner != 19 || wB.kind1[0][0].cardIndex != 1 ||
		wB.kind1[0][1].owner != 20 || wB.kind1[0][1].cardIndex != 0 {
		t.Fatalf("same-slot collision must reassign B to free slot 0 and return [19@1, 20@0]: %+v", wB)
	}
	dispatchAntonCardRequest(t, f, pC, 660, []byte{1, 0})
	wC := decodeAntonSyncWire(t, pC.conn.(*bufferConn).write.Bytes())
	if len(wC.kind1) != 1 || len(wC.kind1[0]) != 1 || wC.kind1[0][0].owner != 21 || wC.kind1[0][0].cardIndex != 0 {
		t.Fatalf("solo C must only see own card [21@0]: %+v", wC)
	}
}

func TestRealPVFAntonSyncUnattendedAutoFlipAndDeadlineFallback(t *testing.T) {
	f, sessions := r195MovieStageFixture(t, "anton_phase0")
	warmAntonRewardQuestFixture(t, f)
	ensureRaidRewardAccount(t, f, "account-20")
	pA, pB := sessions[0], sessions[1]
	b := f.state.Battle
	flow := b.RewardFlow[0]
	now := time.Now()
	b.PhaseCompletedAt = now
	flow.CompletedAt = now
	flow.AutoSelectAt = now.Add(2 * currentAntonMovieWindow(flow))
	flow.PartyShownAt = time.Time{}
	flow.PartySelectAfter = nil
	for _, p := range sessions {
		p.conn.(*bufferConn).write.Reset()
	}

	// 仅 A 点确定（1 票 < 2），B 一直看动画不跳过 -> 24 秒不提前开放，满 25 秒（20+5）兜底开放。
	dispatchAntonCardRequest(t, f, pA, 659, []byte{1})
	if _, errs := f.service.advanceCurrentAntonRewardFlows(now.Add(24*time.Second), zeroAntonRoll); len(errs) != 0 || !flow.PartyOpenAt.IsZero() {
		t.Fatalf("opened before 25s movie deadline: open=%v errs=%v", flow.PartyOpenAt, errs)
	}
	openAt := now.Add(25 * time.Second)
	if _, errs := f.service.advanceCurrentAntonRewardFlows(openAt, zeroAntonRoll); len(errs) != 0 || flow.PartyOpenAt.IsZero() {
		t.Fatalf("deadline fallback did not open party screen: open=%v errs=%v", flow.PartyOpenAt, errs)
	}
	for _, p := range sessions {
		p.conn.(*bufferConn).write.Reset()
		if err := f.service.deliverHeldCurrentAntonPartyScreen(p, cloneRuntimeRaidState(*f.state)); err != nil {
			t.Fatal(err)
		}
	}

	// A 选 0 号牌，B 一直挂机不点：在 B 自动代翻前，绝不提前给 B 发 A 的 kind=1。
	dispatchAntonCardRequest(t, f, pA, 660, []byte{1, 0})
	pB.conn.(*bufferConn).write.Reset()
	if err := f.service.sendCurrentAntonRewardFlowProjection(pB, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	if pB.conn.(*bufferConn).write.Len() != 0 {
		t.Fatalf("unattended B received peer card before auto-flip: %+v", decodeAntonSyncWire(t, pB.conn.(*bufferConn).write.Bytes()))
	}
	autoAt := currentRaidOwnerPartySelectAt(flow, 20)
	if _, errs := f.service.advanceCurrentAntonRewardFlows(autoAt.Add(-time.Second), zeroAntonRoll); len(errs) != 0 {
		t.Fatal(errs)
	}
	if flow.Party[20] != nil && flow.Party[20].Committed {
		t.Fatal("B auto-flipped before 15s deadline")
	}

	// 到 B 15 秒截止时刻：服务端替 B 自动翻牌进空位（1 号），团队奖励落库，且此时 B 通过 projection 一次性看到 [A@0, B@1]。
	if _, errs := f.service.advanceCurrentAntonRewardFlows(autoAt, zeroAntonRoll); len(errs) != 0 {
		t.Fatal(errs)
	}
	if flow.Party[20] == nil || !flow.Party[20].Committed || flow.Party[20].Card == 0 {
		t.Fatalf("B did not auto-flip into a free slot: %+v", flow.Party[20])
	}
	if flow.Squad[19] == nil || !flow.Squad[19].Committed || flow.Squad[20] == nil || !flow.Squad[20].Committed {
		t.Fatal("both owners' squad rewards did not commit together")
	}
	pB.conn.(*bufferConn).write.Reset()
	if err := f.service.sendCurrentAntonRewardFlowProjection(pB, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	wBAuto := decodeAntonSyncWire(t, pB.conn.(*bufferConn).write.Bytes())
	if len(wBAuto.kind1) != 1 || len(wBAuto.kind1[0]) != 2 ||
		wBAuto.kind1[0][0].owner != 19 || wBAuto.kind1[0][0].cardIndex != 0 ||
		wBAuto.kind1[0][1].owner != 20 || wBAuto.kind1[0][1].cardIndex != 1 {
		t.Fatalf("auto-flipped B did not receive full party cards [19@0, 20@1]: %+v", wBAuto)
	}
	// 再停 3 秒全团进团队牌，再停 8 秒进入休整。
	if _, errs := f.service.advanceCurrentAntonRewardFlows(autoAt.Add(3*time.Second), zeroAntonRoll); len(errs) != 0 || flow.SquadShownAt.IsZero() {
		t.Fatalf("team stage did not open at +3s: shown=%v errs=%v", flow.SquadShownAt, errs)
	}
	if _, errs := f.service.advanceCurrentAntonRewardFlows(autoAt.Add(11*time.Second), zeroAntonRoll); len(errs) != 0 || flow.FinishedAt.IsZero() || flow.BreakUntil.IsZero() {
		t.Fatalf("break did not open at +8s: finished=%v break=%v errs=%v", flow.FinishedAt, flow.BreakUntil, errs)
	}
}

func TestRealPVFAntonSyncSingleOnlineAndDisconnectQuorum(t *testing.T) {
	t.Run("single_online_skips_immediately", func(t *testing.T) {
		f, sessions := r195MovieStageFixture(t, "anton_phase0")
		warmAntonRewardQuestFixture(t, f)
		ensureRaidRewardAccount(t, f, "account-20")
		pA := sessions[0]
		now := time.Now()
		f.state.Battle.PhaseCompletedAt = now
		f.state.Battle.RewardFlow[0].CompletedAt = now
		// 模拟 20 号掉线：全团仅剩 1 人在线，1 票 659(1) 即可立即开放翻牌，绝不被掉线者锁死。
		f.service.mu.Lock()
		delete(f.service.gameSessions, 20)
		f.service.mu.Unlock()
		pA.conn.(*bufferConn).write.Reset()
		dispatchAntonCardRequest(t, f, pA, 659, []byte{0})
		wPrompt := decodeAntonSyncWire(t, pA.conn.(*bufferConn).write.Bytes())
		if wPrompt.acks659 != 1 || wPrompt.noti599 != 1 || len(wPrompt.states) != 0 {
			t.Fatalf("single online ESC prompt failed: %+v", wPrompt)
		}
		pA.conn.(*bufferConn).write.Reset()
		dispatchAntonCardRequest(t, f, pA, 659, []byte{1})
		if f.state.Battle.MovieSkipReleased[0].IsZero() || f.state.Battle.RewardFlow[0].PartyOpenAt.IsZero() {
			t.Fatal("single online 659(1) did not immediately open party screen")
		}
		wOpen := decodeAntonSyncWire(t, pA.conn.(*bufferConn).write.Bytes())
		if wOpen.acks659 != 1 || !reflect.DeepEqual(wOpen.states, []byte{4}) {
			t.Fatalf("single online 659(1) wire invalid: %+v", wOpen)
		}
	})

	t.Run("peer_disconnects_after_first_vote", func(t *testing.T) {
		f, sessions := r195MovieStageFixture(t, "anton_phase0")
		warmAntonRewardQuestFixture(t, f)
		ensureRaidRewardAccount(t, f, "account-20")
		pA := sessions[0]
		now := time.Now()
		f.state.Battle.PhaseCompletedAt = now
		f.state.Battle.RewardFlow[0].CompletedAt = now
		pA.conn.(*bufferConn).write.Reset()

		// 2 人在线时 A 先点确定，被扣住；随后 B 掉线，下一次时钟立刻按最新在线人数 1 放行。
		dispatchAntonCardRequest(t, f, pA, 659, []byte{1})
		if !f.state.Battle.RewardFlow[0].PartyOpenAt.IsZero() {
			t.Fatal("first vote opened while peer B was still online")
		}
		f.service.mu.Lock()
		delete(f.service.gameSessions, 20)
		f.service.mu.Unlock()
		states, errs := f.service.advanceCurrentRaidClocks(now.Add(2 * time.Second))
		if len(errs) != 0 || len(states) == 0 || f.state.Battle.RewardFlow[0].PartyOpenAt.IsZero() {
			t.Fatalf("clock did not release held vote after peer disconnected: states=%d errs=%v open=%v", len(states), errs, f.state.Battle.RewardFlow[0].PartyOpenAt)
		}
	})
}
