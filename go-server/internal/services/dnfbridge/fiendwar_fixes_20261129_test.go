package dnfbridge

import (
	"context"
	"encoding/binary"
	"reflect"
	"strconv"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/dnfenum"
	"longheng.io/server/internal/modules/dnf/raid/fiendwar"
	repo "longheng.io/server/internal/modules/dnf/repository"
)

func decodeFiendWar1491Symbols(t *testing.T, wire []byte) map[uint32]uint32 {
	t.Helper()
	got := map[uint32]uint32{}
	for len(wire) > 0 {
		packet, rest := splitGameServerUpperPacket(t, wire)
		wire = rest
		if packet.Header.MsgID != currentFiendWarSymbol || packet.Header.Classification != 0 {
			continue
		}
		body := packet.Body
		if len(body) == 0 || len(body) != 1+8*int(body[0]) {
			t.Fatalf("invalid 1491 body %x", body)
		}
		for off := 1; off < len(body); off += 8 {
			got[binary.LittleEndian.Uint32(body[off:])] = binary.LittleEndian.Uint32(body[off+4:])
		}
	}
	return got
}

// Regression for Fiend War Rosen instant death right after the 4th minigame
// (3+1 split): CNTownModule::onEnterModule wipes [g_FiendWarMgr+0x34] (92..96)
// on dungeon->town return. Both town-return projection invalidation AND
// coupled boss HP emission on boss state/pattern deltas must guarantee that
// the 1491 frame delivering state=9 carries top/bot boss hp = 100.
func TestFiendWarBossThreePlusOneEmitsBossHPWithStateNineAfterTownWipe(t *testing.T) {
	f, peers, runs, conns := r195BossLiveFixture(t)
	b := f.state.Battle.FiendWar
	topHPKey := b.Config.Symbols["top boss hp"]
	botHPKey := b.Config.Symbols["bot boss hp"]
	if b.Value("top boss hp") != 100 || b.Value("bot boss hp") != 100 {
		t.Fatalf("unexpected initial boss hp: top=%d bot=%d", b.Value("top boss hp"), b.Value("bot boss hp"))
	}

	// Simulate an earlier projection having already sent 95=100, 96=100, then
	// peer[0] returning to town (which wipes client [g_FiendWarMgr+0x34]).
	f.service.queueCurrentRaidDungeonProgress(*f.state)
	r160WaitRaidProjection(t, f, peers)
	for _, peer := range peers {
		peer.raidProjection.mu.Lock()
		if peer.fiendWarProjection.Battle == nil || peer.fiendWarProjection.Battle.Symbols[topHPKey] != 100 {
			peer.raidProjection.mu.Unlock()
			t.Fatal("expected initial projection baseline to record top boss hp = 100")
		}
		peer.raidProjection.mu.Unlock()
	}
	// Verify commitCurrentFiendWarReturnLocked mirrors CNTownModule::onEnterModule wipe.
	runs[0].townReturnTransition = currentDungeonTownTransition{TownID: byte(b.Config.WaitingTown), AreaID: byte(b.Config.WaitingArea)}
	if err := f.service.commitCurrentFiendWarReturnLocked(peers[0], runs[0]); err != nil {
		t.Fatal(err)
	}
	peers[0].raidProjection.mu.Lock()
	_, hasTopHP := peers[0].fiendWarProjection.Battle.Symbols[topHPKey]
	_, hasBotHP := peers[0].fiendWarProjection.Battle.Symbols[botHPKey]
	peers[0].raidProjection.mu.Unlock()
	if hasTopHP || hasBotHP {
		t.Fatalf("town return failed to clear client-wiped boss HP projection baseline: top=%v bot=%v", hasTopHP, hasBotHP)
	}

	// Re-place peer[0] back into top boss dungeon (area 30) after its town return
	// so it can participate in the 3+1 boss minigame while peer[1] retains its
	// stale projection baseline (old.Symbols[95/96] == 100).
	f.service.raidMu.Lock()
	b = f.state.Battle.FiendWar
	b.MemberAreas[peers[0].selectedCharacterID] = 30
	delete(b.RecoveryUntil, peers[0].selectedCharacterID)
	delete(b.ImprisonCounts, peers[0].selectedCharacterID)
	runs[0].townReturnTransition = currentDungeonTownTransition{}
	f.service.raidMu.Unlock()

	// Even WITHOUT clearing peer[1]'s projection baseline (worst-case where old.Symbols[95/96]==100),
	// driving 3+1 balls to state=9 must ALWAYS emit 95=100 and 96=100 in the 1491 packet.
	for step, tc := range []struct{ peer, value int }{{0, 5}, {0, 7}, {0, 8}, {1, 6}} {
		for _, c := range conns {
			c.reset()
		}
		if err := f.service.handleLegacyGamePacket(peers[tc.peer], r195BossFrame(1, 1, uint32(tc.value))); err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		r160WaitRaidProjection(t, f, peers)
		for i, c := range conns {
			syms := decodeFiendWar1491Symbols(t, c.bytes())
			if syms[topHPKey] != 100 || syms[botHPKey] != 100 {
				t.Fatalf("step %d peer %d missing coupled boss HP in 1491: got=%v (want %d=100, %d=100)", step, i, syms, topHPKey, botHPKey)
			}
			if step == 3 {
				if syms[b.Config.Symbols["top boss state"]] != 9 || syms[b.Config.Symbols["bot boss state"]] != 9 || syms[b.Config.Symbols["boss pattern state"]] != 0 {
					t.Fatalf("step 3 peer %d missing state 9 / pattern 0: %v", i, syms)
				}
			}
		}
	}

	// Non-boss board refresh (no boss state/pattern change) must not spam boss HP symbols.
	prev := currentFiendWarProjection{RaidKey: f.state.RaidKey, Battle: f.state.Battle.FiendWar.Clone(), Members: f.state.Members, Deadline: f.state.Battle.Deadline}
	next := currentFiendWarProjection{RaidKey: f.state.RaidKey, Battle: f.state.Battle.FiendWar.Clone(), Members: f.state.Members, Deadline: f.state.Battle.Deadline}
	packets, err := buildCurrentFiendWarBoard(next, prev, peers[0].selectedCharacterID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range packets {
		if p.opcode == currentFiendWarSymbol {
			t.Fatalf("unchanged board unexpectedly emitted 1491: %x", p.body)
		}
	}
}

func TestFiendWarBossAbandonResetsBossHPForCleanReentry(t *testing.T) {
	f, _, _, _ := r195BossLiveFixture(t)
	b := f.state.Battle.FiendWar
	if b.Value("top boss hp") != 100 || b.Value("bot boss hp") != 100 {
		t.Fatalf("initial hp mismatch: top=%d bot=%d", b.Value("top boss hp"), b.Value("bot boss hp"))
	}
	if err := b.Abandon(4978, time.Now()); err != nil {
		t.Fatal(err)
	}
	if b.Value("top boss hp") != 0 || b.Value("bot boss hp") != 0 {
		t.Fatalf("Abandon did not reset boss HP to 0: top=%d bot=%d", b.Value("top boss hp"), b.Value("bot boss hp"))
	}
	if err := b.Enter(1, 4978, time.Now()); err != nil {
		t.Fatal(err)
	}
	if b.Value("top boss hp") != 100 || b.Value("top boss state") != 2 {
		t.Fatalf("re-entry after Abandon failed to restore top boss hp=100 state=2: hp=%d state=%d", b.Value("top boss hp"), b.Value("top boss state"))
	}
}

// Regression for `[超时空之战]宇宙恶魔` (quest 8643) not decrementing on Fiend War clear.
func TestRealPVFFiendWarClearAdvancesQuest8643OncePerDayAfterWeeklyCommit(t *testing.T) {
	f, peers := actualCurrentFiendWar(t, 2)
	b := f.state.Battle
	f.state.Started = true
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	b.EnterAfter = now.Add(-time.Minute)
	b.Deadline = now.Add(time.Hour)
	b.PhaseCompleted, b.FiendWar.Complete = true, true
	b.PhaseCompletedAt = now
	b.ClearedRuns = map[string]currentRaidClearedRun{}
	// Peer 0 (char 19) satisfies MinimumClears -> option 0 (eligible).
	// Peer 1 (char 20) cleared 0 dungeons -> option 1 (observer, must NOT credit 8643).
	for i := uint32(0); i < b.AntonRewards.Phases[0].MinimumClears; i++ {
		b.ClearedRuns[strconv.Itoa(int(i))] = currentRaidClearedRun{DungeonID: 4978, Attempt: 1, Participants: []uint16{19}}
	}
	if err := f.service.freezeCurrentFiendWarRewardFlowLocked(*f.state); err != nil {
		t.Fatal(err)
	}
	catalog, err := f.service.loadQuestCatalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	def, found := catalog.Find(8643)
	if !found || def.Type != "[raid phase clear]" || len(def.IntData) != 4 || def.IntData[1] != 2 || def.IntData[2] != 10 || def.IntData[3] != -1 {
		t.Fatalf("real PVF quest 8643 definition unexpected: found=%v def=%+v", found, def)
	}
	// Seed active quest 8643 on both chars (initial remaining count = 10).
	for _, cid := range []string{"19", "20"} {
		if err := f.repos.Quest.Save(context.Background(), repo.QuestRecord{
			CharacterID: cid,
			States: map[int64]repo.QuestState{
				8643: {Status: "active", ProgressValue: 10, UpdatedAt: now.Add(-time.Hour)},
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Before weekly commit: neither char may advance.
	if err := f.service.sendCurrentAntonTerminalResult(peers[0], cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	beforeCommit, _, _ := f.repos.Quest.Load(context.Background(), "19")
	if beforeCommit.States[8643].ProgressValue != 10 {
		t.Fatalf("quest 8643 credited before weekly commit: %+v", beforeCommit.States[8643])
	}

	// Commit weekly receipt, then deliver terminal result to both peers.
	if _, errs := f.service.commitCurrentRaidWeeklyIntents(now); len(errs) != 0 {
		t.Fatal(errs)
	}
	conn0 := peers[0].conn.(*bufferConn)
	conn0.write.Reset()
	if err := f.service.sendCurrentAntonTerminalResult(peers[0], cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	stored0, _, _ := f.repos.Quest.Load(context.Background(), "19")
	if q := stored0.States[8643]; q.ProgressValue != 9 || q.Status != "active" || q.Extra["fiendwar_phase_clear_instance_v1"] != b.InstanceID {
		t.Fatalf("quest 8643 did not decrement 10->9 on Fiend War clear: %+v", q)
	}
	// Verify op33 ack (quest 8643, progress 9) + active quest snapshot preceded Fiend War result stream.
	ack, rest := splitGameServerUpperPacket(t, conn0.write.Bytes())
	if ack.Header.MsgID != 33 || len(ack.Body) != 7 || binary.LittleEndian.Uint16(ack.Body[1:3]) != 8643 || binary.LittleEndian.Uint32(ack.Body[3:7]) != 9 {
		t.Fatalf("unexpected op33 ack for quest 8643: %+v", ack)
	}
	active, rest := splitGameServerUpperPacket(t, rest)
	if active.Header.MsgID != currentActiveQuestSnapshotMsgID {
		t.Fatalf("expected active quest snapshot after op33, got msg %d", active.Header.MsgID)
	}
	firstResult, _ := splitGameServerUpperPacket(t, rest)
	if firstResult.Header.MsgID != currentFiendWarStateNotice {
		t.Fatalf("expected Fiend War state notice 1484 after quest snapshot, got %d", firstResult.Header.MsgID)
	}

	// Peer 1 (observer, option=1) must NOT decrement 8643.
	if err := f.service.sendCurrentAntonTerminalResult(peers[1], cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	stored1, _, _ := f.repos.Quest.Load(context.Background(), "20")
	if stored1.States[8643].ProgressValue != 10 {
		t.Fatalf("ineligible observer credited quest 8643: %+v", stored1.States[8643])
	}

	// Reconnect replay for peer 0 must NOT double-count.
	replacement := f.session()
	replacement.channel.Type = 42
	replacement.channel.ID = peers[0].channel.ID
	replacement.loginPacketSeen, replacement.accountFromToken = true, true
	f.service.bindGameSessionCharacter(replacement, 19)
	if err := f.service.sendCurrentAntonTerminalResult(replacement, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	afterReplay, _, _ := f.repos.Quest.Load(context.Background(), "19")
	if !reflect.DeepEqual(afterReplay, stored0) {
		t.Fatalf("reconnect double-counted quest 8643: %+v vs %+v", afterReplay, stored0)
	}

	// Non-Fiend-War channel must NOT credit quest 8643.
	wrongChannel := f.session()
	wrongChannel.channel.Type = dnfenum.RaidChannelType
	wrongChannel.channel.ID = peers[0].channel.ID
	wrongChannel.loginPacketSeen, wrongChannel.accountFromToken = true, true
	f.service.bindGameSessionCharacter(wrongChannel, 19)
	if err := f.service.applyCurrentFiendWarPhaseClearQuestResult(wrongChannel, cloneRuntimeRaidState(*f.state)); err != nil {
		t.Fatal(err)
	}
	afterWrong, _, _ := f.repos.Quest.Load(context.Background(), "19")
	if !reflect.DeepEqual(afterWrong, stored0) {
		t.Fatal("non-FiendWar channel mutated quest 8643")
	}

	_ = fiendwar.FiendWarEvent{}
}
