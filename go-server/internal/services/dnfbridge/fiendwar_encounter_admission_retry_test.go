package dnfbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func fiendWarMultiPlayerAfterClearFixture(t *testing.T, preloadSkills bool) (*raidStartGuardFixture, []*gameSession, int) {
	t.Helper()
	f, peers := r134N1Fixture(t)
	t.Setenv("DNFBRIDGE_PARTY_NATIVE_ADMISSION", "")
	s, b := f.service, f.state.Battle
	b.MemberClears = map[uint16]uint32{peers[1].selectedCharacterID: 1}
	if preloadSkills {
		if err := s.preloadSkillCatalog(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	area := 0
	for id, a := range b.FiendWar.Config.Areas {
		if a.Dungeon > 0 && b.FiendWar.AreaOpen(id) && a.MemberMax >= 2 && (area == 0 || id < area) {
			area = id
		}
	}
	if area == 0 {
		t.Fatal("missing real PVF encounter area")
	}
	for _, p := range peers {
		r134N1Presence(t, f, p, area)
		if err := s.startGameSessionEvents(context.Background(), p); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.stopGameSessionEvents(context.Background(), p) })
	}
	return f, peers, area
}

func waitForNextNativeAdmissionRoundForTest(t *testing.T, s *Service, p *partyNativeConnectionProof, previousNonce uint64) uint64 {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s.partyNativeAdmission.mu.Lock()
		round := p.activeRound
		var nonce uint64
		if round != nil {
			nonce = round.nonce
		}
		s.partyNativeAdmission.mu.Unlock()
		if nonce != 0 && nonce != previousNonce {
			return nonce
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("native admission did not rotate past nonce=%d", previousNonce)
	return 0
}

func TestFiendWarEncounterNativeRetryPreservesPartyWithoutResendingHandshake(t *testing.T) {
	f, peers, area := fiendWarMultiPlayerAfterClearFixture(t, true)
	s := f.service
	trace := &partyDungeonSyncTrace{}
	peers[0].conn.(*partyDungeonSyncConn).trace = trace

	if err := s.callGameSession(context.Background(), peers[0], "start-fiendwar-encounter", func() error {
		return s.tryCurrentFiendWarEncounter(peers[0])
	}); err != nil {
		t.Fatal(err)
	}

	s.partyNativeAdmission.mu.Lock()
	proof := s.partyNativeAdmission.bySession[peers[0]]
	s.partyNativeAdmission.mu.Unlock()
	if proof == nil {
		t.Fatal("expected pending native admission proof")
	}
	initialParty, found := s.runtimePartyManagerForService().SnapshotByUser(peers[0].selectedCharacterID, peers[0].characterGeneration)
	if !found {
		t.Fatal("missing temporary FiendWar combat party")
	}

	// Wait until round 1 fixed16 PCQ1 has been written, then record trace chunk offset.
	leaderChunksAfterRound1 := 0
	{
		deadline := time.Now().Add(2 * time.Second)
		sawRound1Query := false
		for time.Now().Before(deadline) {
			chunks := trace.snapshot()
			for _, chunk := range chunks {
				if len(chunk.Data) == 48 && binary.LittleEndian.Uint16(chunk.Data[1:3]) == partyNativeConnectionOpcode && string(chunk.Data[16:20]) == "PCQ1" {
					sawRound1Query = true
					leaderChunksAfterRound1 = len(chunks)
					break
				}
			}
			if sawRound1Query {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if !sawRound1Query {
			t.Fatal("round 1 PCQ1 was not delivered")
		}
	}

	// Round 1: peer 1 reports not ready (status=1), peer 0 reports ready (status=0).
	round1Reply0, round1Nonce, ok := nativeAdmissionActiveRoundReplyForTest(s, proof, peers[0], 0)
	if !ok {
		t.Fatal("missing round 1 query for leader")
	}
	round1Reply1, _, ok := nativeAdmissionActiveRoundReplyForTest(s, proof, peers[1], 1)
	if !ok {
		t.Fatal("missing round 1 query for follower")
	}
	if err := s.handlePartyNativeConnectionReply(peers[0], round1Reply0); err != nil {
		t.Fatal(err)
	}
	if err := s.handlePartyNativeConnectionReply(peers[1], round1Reply1); err != nil {
		t.Fatal(err)
	}

	// Must rotate to round 2 with a distinct nonce while keeping the EXACT same temporary party & claim.
	round2Nonce := waitForNextNativeAdmissionRoundForTest(t, s, proof, round1Nonce)
	if round2Nonce == round1Nonce {
		t.Fatalf("round 2 reused round 1 nonce %d", round1Nonce)
	}

	s.partyNativeAdmission.mu.Lock()
	if s.partyNativeAdmission.byNonce[round1Nonce] != nil {
		s.partyNativeAdmission.mu.Unlock()
		t.Fatal("round 1 nonce leaked in byNonce after rotation")
	}
	if len(s.partyNativeAdmission.byNonce) != 1 || s.partyNativeAdmission.byNonce[round2Nonce] != proof {
		n := len(s.partyNativeAdmission.byNonce)
		s.partyNativeAdmission.mu.Unlock()
		t.Fatalf("unexpected byNonce state during round 2: count=%d", n)
	}
	s.partyNativeAdmission.mu.Unlock()

	midParty, found := s.runtimePartyManagerForService().SnapshotByUser(peers[0].selectedCharacterID, peers[0].characterGeneration)
	if !found || midParty.ID != initialParty.ID || midParty.MembershipRevision != initialParty.MembershipRevision {
		t.Fatalf("temporary party was replaced across retry rounds: before=(id=%d rev=%d) after=(found=%v id=%d rev=%d)",
			initialParty.ID, initialParty.MembershipRevision, found, midParty.ID, midParty.MembershipRevision)
	}

	// Inspect frames written between round 1 and round 2: must contain a new PCQ1, and ZERO op11 party handshakes.
	var round2QuerySeen bool
	var extraOp11Seen bool
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !round2QuerySeen {
		chunks := trace.snapshot()
		for _, chunk := range chunks[leaderChunksAfterRound1:] {
			if len(chunk.Data) < 3 {
				continue
			}
			msgID := binary.LittleEndian.Uint16(chunk.Data[1:3])
			if msgID == 11 {
				extraOp11Seen = true
			}
			if msgID == partyNativeConnectionOpcode && len(chunk.Data) == 48 && string(chunk.Data[16:20]) == "PCQ1" {
				if binary.LittleEndian.Uint64(chunk.Data[20:28]) == round2Nonce {
					round2QuerySeen = true
				}
			}
		}
		if !round2QuerySeen {
			time.Sleep(5 * time.Millisecond)
		}
	}
	if !round2QuerySeen {
		t.Fatal("round 2 PCQ1 with fresh nonce was not sent")
	}
	if extraOp11Seen {
		t.Fatal("re-polling re-sent op11 party handshake")
	}

	// Round 2: all peers report ready (status=0).
	for _, p := range peers {
		reply, _, ok := nativeAdmissionActiveRoundReplyForTest(s, proof, p, 0)
		if !ok {
			t.Fatalf("missing round 2 query for char %d", p.selectedCharacterID)
		}
		if err := s.handlePartyNativeConnectionReply(p, reply); err != nil {
			t.Fatal(err)
		}
	}
	waitNativePartyAdmissionForTest(t, s, proof)

	// Entry must commit with the original temporary PartyID and NO target-area backoff recorded.
	for _, p := range peers {
		p.dungeon.mu.Lock()
		r := p.dungeon.runtime
		p.dungeon.mu.Unlock()
		if r == nil || r.raidEntry == nil {
			t.Fatalf("peer %d did not commit dungeon entry after round 2 ready", p.selectedCharacterID)
		}
		if r.raidEntry.fiendWarParty == nil || r.raidEntry.fiendWarParty.ID != initialParty.ID {
			t.Fatalf("peer %d committed with different party: got=%v want=%d", p.selectedCharacterID, r.raidEntry.fiendWarParty, initialParty.ID)
		}
	}
	s.raidMu.Lock()
	backoffUntil := f.state.Battle.FiendWarAdmissionBackoff[area]
	s.raidMu.Unlock()
	if !backoffUntil.IsZero() {
		t.Fatalf("successful multi-round entry unexpectedly recorded backoff: %v", backoffUntil)
	}
}

func TestFiendWarEncounterNativeRetryIsolatesRoundsAndDuplicates(t *testing.T) {
	f, peers, _ := fiendWarMultiPlayerAfterClearFixture(t, true)
	s := f.service

	if err := s.callGameSession(context.Background(), peers[0], "start-isolation-test", func() error {
		return s.tryCurrentFiendWarEncounter(peers[0])
	}); err != nil {
		t.Fatal(err)
	}
	s.partyNativeAdmission.mu.Lock()
	proof := s.partyNativeAdmission.bySession[peers[0]]
	s.partyNativeAdmission.mu.Unlock()
	if proof == nil {
		t.Fatal("expected pending proof")
	}

	// Save round 1 ready reply for peer 0, then trigger round 1 failure via peer 1 status=2.
	staleRound1Ready0, round1Nonce, ok := nativeAdmissionActiveRoundReplyForTest(s, proof, peers[0], 0)
	if !ok {
		t.Fatal("missing round 1 query for peer 0")
	}
	round1Fail1, _, ok := nativeAdmissionActiveRoundReplyForTest(s, proof, peers[1], 2)
	if !ok {
		t.Fatal("missing round 1 query for peer 1")
	}
	if err := s.handlePartyNativeConnectionReply(peers[1], round1Fail1); err != nil {
		t.Fatal(err)
	}

	round2Nonce := waitForNextNativeAdmissionRoundForTest(t, s, proof, round1Nonce)
	round2Ready1, _, ok := nativeAdmissionActiveRoundReplyForTest(s, proof, peers[1], 0)
	if !ok {
		t.Fatal("missing round 2 query for peer 1")
	}

	// Send stale round 1 ready reply from peer 0 AND duplicate round 2 ready replies from peer 1.
	// Neither stale round splicing nor duplicate peer replies may complete round 2.
	if err := s.handlePartyNativeConnectionReply(peers[0], staleRound1Ready0); err != nil {
		t.Fatal(err)
	}
	if err := s.handlePartyNativeConnectionReply(peers[1], round2Ready1); err != nil {
		t.Fatal(err)
	}
	if err := s.handlePartyNativeConnectionReply(peers[1], round2Ready1); err != nil {
		t.Fatal(err)
	}

	time.Sleep(80 * time.Millisecond)
	peers[0].dungeon.mu.Lock()
	earlyCommitted := peers[0].dungeon.runtime != nil
	peers[0].dungeon.mu.Unlock()
	if earlyCommitted {
		t.Fatal("stale round 1 reply or duplicate round 2 reply falsely completed admission")
	}

	// Now send legitimate round 2 ready reply from peer 0 -> must succeed!
	round2Ready0, gotNonce, ok := nativeAdmissionActiveRoundReplyForTest(s, proof, peers[0], 0)
	if !ok || gotNonce != round2Nonce {
		t.Fatalf("round 2 unexpectedly rotated or disappeared: ok=%v got=%d want=%d", ok, gotNonce, round2Nonce)
	}
	if err := s.handlePartyNativeConnectionReply(peers[0], round2Ready0); err != nil {
		t.Fatal(err)
	}
	waitNativePartyAdmissionForTest(t, s, proof)

	for _, p := range peers {
		p.dungeon.mu.Lock()
		committed := p.dungeon.runtime != nil
		p.dungeon.mu.Unlock()
		if !committed {
			t.Fatalf("peer %d failed to commit after valid same-round replies", p.selectedCharacterID)
		}
	}
}

func TestFiendWarEncounterNativeRetryAbortsOnMemberLeaveAndSessionRebind(t *testing.T) {
	for _, mode := range []string{"leave", "rebind"} {
		t.Run(mode, func(t *testing.T) {
			f, peers, area := fiendWarMultiPlayerAfterClearFixture(t, false)
			s := f.service

			if err := s.callGameSession(context.Background(), peers[0], "start-mutation-test", func() error {
				return s.tryCurrentFiendWarEncounter(peers[0])
			}); err != nil {
				t.Fatal(err)
			}
			s.partyNativeAdmission.mu.Lock()
			proof := s.partyNativeAdmission.bySession[peers[0]]
			s.partyNativeAdmission.mu.Unlock()
			if proof == nil {
				t.Fatal("expected pending proof")
			}

			// Mutate party/session before sending round 1 replies.
			if mode == "leave" {
				if err := s.callGameSession(context.Background(), peers[1], "member-leave", func() error {
					return s.handleOnlineLeaveParty(peers[1], 13)
				}); err != nil {
					t.Fatal(err)
				}
			} else {
				m := s.runtimePartyManagerForService()
				snap, ok := m.SnapshotByUser(peers[1].selectedCharacterID, peers[1].characterGeneration)
				if !ok {
					t.Fatal("missing snapshot for rebind")
				}
				for _, member := range snap.Members {
					if member.UserID == peers[1].selectedCharacterID {
						member.SessionGeneration++
						if r := m.RebindSession(member.UserID, peers[1].characterGeneration, member); !r.OK {
							t.Fatal(r.Reason)
						}
					}
				}
			}

			// Even if peers reply status=0, partyNativeProofCurrent is false -> aborts immediately without entering.
			for _, p := range peers {
				if reply, _, ok := nativeAdmissionActiveRoundReplyForTest(s, proof, p, 0); ok {
					_ = s.handlePartyNativeConnectionReply(p, reply)
				}
			}
			waitNativePartyAdmissionForTest(t, s, proof)

			for _, p := range peers {
				p.dungeon.mu.Lock()
				committed := p.dungeon.runtime != nil
				p.dungeon.mu.Unlock()
				if committed {
					t.Fatalf("%s: mutated roster still entered dungeon", mode)
				}
			}
			s.partyNativeAdmission.mu.Lock()
			leakedNonces, leakedSessions := len(s.partyNativeAdmission.byNonce), len(s.partyNativeAdmission.bySession)
			s.partyNativeAdmission.mu.Unlock()
			if leakedNonces != 0 || leakedSessions != 0 {
				t.Fatalf("%s: leaked admission maps byNonce=%d bySession=%d", mode, leakedNonces, leakedSessions)
			}
			s.raidMu.Lock()
			backoffUntil := f.state.Battle.FiendWarAdmissionBackoff[area]
			claimActive := f.state.Battle.FiendWarAdmissionClaim.active()
			s.raidMu.Unlock()
			if claimActive {
				t.Fatalf("%s: claim leaked", mode)
			}
			if backoffUntil.IsZero() || !time.Now().Before(backoffUntil) {
				t.Fatalf("%s: expected target-area backoff after uncommitted abort", mode)
			}
		})
	}
}

func TestFiendWarEncounterNativeRetryTimeoutCleansAllStateAndSetsBackoff(t *testing.T) {
	f, peers, area := fiendWarMultiPlayerAfterClearFixture(t, false)
	s := f.service

	if err := s.callGameSession(context.Background(), peers[0], "start-timeout-test", func() error {
		return s.tryCurrentFiendWarEncounter(peers[0])
	}); err != nil {
		t.Fatal(err)
	}
	s.partyNativeAdmission.mu.Lock()
	proof := s.partyNativeAdmission.bySession[peers[0]]
	s.partyNativeAdmission.mu.Unlock()
	if proof == nil {
		t.Fatal("expected pending proof")
	}

	// Trigger one round rotation via status=1 so multiple nonces are exercised before timeout.
	r1Fail, r1Nonce, ok := nativeAdmissionActiveRoundReplyForTest(s, proof, peers[1], 1)
	if !ok {
		t.Fatal("missing round 1 query")
	}
	if err := s.handlePartyNativeConnectionReply(peers[1], r1Fail); err != nil {
		t.Fatal(err)
	}
	_ = waitForNextNativeAdmissionRoundForTest(t, s, proof, r1Nonce)

	// Let the remaining 3s deadline expire without replying.
	waitNativePartyAdmissionForTest(t, s, proof)

	s.partyNativeAdmission.mu.Lock()
	leakedNonces, leakedSessions := len(s.partyNativeAdmission.byNonce), len(s.partyNativeAdmission.bySession)
	s.partyNativeAdmission.mu.Unlock()
	if leakedNonces != 0 || leakedSessions != 0 {
		t.Fatalf("timeout leaked admission state: byNonce=%d bySession=%d", leakedNonces, leakedSessions)
	}
	for _, p := range peers {
		p.dungeon.mu.Lock()
		committed := p.dungeon.runtime != nil
		p.dungeon.mu.Unlock()
		if committed {
			t.Fatalf("peer %d unexpectedly entered after timeout", p.selectedCharacterID)
		}
	}
	if _, stillHasParty := s.runtimePartyManagerForService().SnapshotByUser(peers[0].selectedCharacterID, peers[0].characterGeneration); stillHasParty {
		t.Fatal("temporary FiendWar party was not retired after timeout")
	}
	s.raidMu.Lock()
	claimActive := f.state.Battle.FiendWarAdmissionClaim.active()
	backoffUntil := f.state.Battle.FiendWarAdmissionBackoff[area]
	s.raidMu.Unlock()
	if claimActive {
		t.Fatal("claim leaked after timeout")
	}
	if backoffUntil.IsZero() || !time.Now().Before(backoffUntil) {
		t.Fatalf("expected active 5s target-area backoff after timeout, got %v", backoffUntil)
	}
}

func TestFiendWarEncounterBackoffTargetAreaScopedAndExpires(t *testing.T) {
	f, peers, areaA := fiendWarMultiPlayerAfterClearFixture(t, false)
	s, b := f.service, f.state.Battle

	// Find a second distinct open encounter area.
	areaB := 0
	for id, a := range b.FiendWar.Config.Areas {
		if id != areaA && a.Dungeon > 0 && b.FiendWar.AreaOpen(id) && a.MemberMax >= 2 {
			areaB = id
			break
		}
	}
	if areaB == 0 {
		t.Fatal("missing second open FiendWar area for scoping test")
	}

	// Set active backoff ONLY on areaA.
	s.raidMu.Lock()
	b.FiendWarAdmissionBackoff = map[int]time.Time{areaA: time.Now().Add(currentFiendWarAdmissionFailureBackoff)}
	s.raidMu.Unlock()

	diag := newCurrentFiendWarAdmissionDiagnostic(peers[0], uint32(b.FiendWar.Config.Areas[areaA].Dungeon))
	if err := s.callGameSession(context.Background(), peers[0], "try-areaA-backed-off", func() error {
		return s.tryCurrentFiendWarEncounterWithDiagnostic(peers[0], &diag)
	}); err != nil {
		t.Fatal(err)
	}
	if diag.reason != "admission_backoff" {
		t.Fatalf("expected admission_backoff on areaA, got %q", diag.reason)
	}
	s.partyNativeAdmission.mu.Lock()
	if s.partyNativeAdmission.bySession[peers[0]] != nil {
		s.partyNativeAdmission.mu.Unlock()
		t.Fatal("areaA backoff still created a native connection query")
	}
	s.partyNativeAdmission.mu.Unlock()

	// Area B must NOT be blocked by area A's backoff.
	membersB := make([]currentFiendWarAdmissionMember, 0, len(peers))
	for _, p := range peers {
		s.raidMu.Lock()
		b.FiendWar.MemberAreas[p.selectedCharacterID] = areaB
		s.raidMu.Unlock()
		membersB = append(membersB, currentFiendWarAdmissionMember{
			CharacterID: p.selectedCharacterID,
			Generation:  p.characterGeneration,
			Source:      areaB,
		})
	}
	claimB, err := s.claimCurrentFiendWarEncounter(*f.state, peers[0], areaB, areaB, membersB)
	if err != nil {
		t.Fatalf("areaA backoff unexpectedly blocked areaB: %v", err)
	}
	s.releaseCurrentFiendWarEncounterClaim(*f.state, claimB)

	// Expire areaA backoff -> claiming areaA must succeed again and prune the expired entry.
	for _, p := range peers {
		s.raidMu.Lock()
		b.FiendWar.MemberAreas[p.selectedCharacterID] = areaA
		s.raidMu.Unlock()
	}
	membersA := make([]currentFiendWarAdmissionMember, 0, len(peers))
	for _, p := range peers {
		membersA = append(membersA, currentFiendWarAdmissionMember{
			CharacterID: p.selectedCharacterID,
			Generation:  p.characterGeneration,
			Source:      areaA,
		})
	}
	s.raidMu.Lock()
	b.FiendWarAdmissionBackoff[areaA] = time.Now().Add(-time.Millisecond)
	s.raidMu.Unlock()

	claimA, err := s.claimCurrentFiendWarEncounter(*f.state, peers[0], areaA, areaA, membersA)
	if err != nil {
		t.Fatalf("expired areaA backoff still blocked claim: %v", err)
	}
	s.releaseCurrentFiendWarEncounterClaim(*f.state, claimA)
	s.raidMu.Lock()
	_, stalePresent := b.FiendWarAdmissionBackoff[areaA]
	s.raidMu.Unlock()
	if stalePresent {
		t.Fatal("expired backoff entry was not pruned on claim")
	}
}

func TestFiendWarEncounterBackoffIdentityBoundAndCloneIsolated(t *testing.T) {
	f, peers, area := fiendWarMultiPlayerAfterClearFixture(t, false)
	s, b := f.service, f.state.Battle

	members := make([]currentFiendWarAdmissionMember, 0, len(peers))
	for _, p := range peers {
		members = append(members, currentFiendWarAdmissionMember{
			CharacterID: p.selectedCharacterID,
			Generation:  p.characterGeneration,
			Source:      area,
		})
	}

	// Claim 1 taken and released normally (no backoff).
	oldClaim, err := s.claimCurrentFiendWarEncounter(*f.state, peers[0], area, area, members)
	if err != nil {
		t.Fatal(err)
	}
	s.releaseCurrentFiendWarEncounterClaim(*f.state, oldClaim)

	// Claim 2 taken (distinct TakenAt / identity).
	time.Sleep(2 * time.Millisecond)
	newClaim, err := s.claimCurrentFiendWarEncounter(*f.state, peers[0], area, area, members)
	if err != nil {
		t.Fatal(err)
	}

	// Stale release with backoff using oldClaim must NOT release newClaim or set backoff!
	s.releaseCurrentFiendWarEncounterClaimWithBackoff(*f.state, oldClaim, currentFiendWarAdmissionFailureBackoff)
	s.raidMu.Lock()
	stillNew := b.FiendWarAdmissionClaim.equal(newClaim)
	backoffSet := !b.FiendWarAdmissionBackoff[area].IsZero()
	s.raidMu.Unlock()
	if !stillNew {
		t.Fatal("stale claim release cleared newer claim")
	}
	if backoffSet {
		t.Fatal("stale claim release poisoned target-area backoff")
	}

	// Matching claim release with backoff sets backoff, and cloneRuntimeRaidBattle isolates it.
	s.releaseCurrentFiendWarEncounterClaimWithBackoff(*f.state, newClaim, currentFiendWarAdmissionFailureBackoff)
	s.raidMu.Lock()
	cloned := cloneRuntimeRaidBattle(b)
	s.raidMu.Unlock()
	if cloned.FiendWarAdmissionBackoff[area].IsZero() {
		t.Fatal("cloned battle lost target-area backoff")
	}
	cloned.FiendWarAdmissionBackoff[area] = time.Now().Add(-time.Hour)
	cloned.FiendWarAdmissionBackoff[999] = time.Now().Add(time.Hour)

	s.raidMu.Lock()
	liveUntil := b.FiendWarAdmissionBackoff[area]
	_, leakedKey := b.FiendWarAdmissionBackoff[999]
	s.raidMu.Unlock()
	if !time.Now().Before(liveUntil) || leakedKey {
		t.Fatalf("mutating cloned battle backoff mutated live state: liveUntil=%v leakedKey=%v", liveUntil, leakedKey)
	}
	if _, err := s.claimCurrentFiendWarEncounter(*f.state, peers[0], area, area, members); !errors.Is(err, errCurrentFiendWarAdmissionBackoff) {
		t.Fatalf("expected errCurrentFiendWarAdmissionBackoff after matching release, got %v", err)
	}
}

func TestFiendWarEncounterNativeRetryTailDeadlineCommitGraceAndGuard(t *testing.T) {
	f, p := nativeAdmissionProofFixture(t)
	s := f.service

	// Simulate a proof that became ready right before p.deadline expired, receiving commit grace.
	p.deadline = time.Now().Add(-10 * time.Millisecond)
	p.commitDeadlineUnixNano.Store(time.Now().Add(partyNativeConnectionCommitGrace).UnixNano())
	p.ready.Store(true)

	if !s.partyNativeProofCurrent(p) {
		t.Fatal("ready proof within commit grace should remain valid for leader commit")
	}
	// Membership mutation during commit grace MUST still invalidate immediately.
	if err := s.handleOnlineLeaveParty(f.follower, 13); err != nil {
		t.Fatal(err)
	}
	if s.partyNativeProofCurrent(p) {
		t.Fatal("ready proof within commit grace survived member leave")
	}
	// Verify body/single-use check also rejects after leave.
	if _, err := s.deferPartyNativeConnectionAdmission(f.leader, p.body, p.state, nil, false, p); err == nil {
		t.Fatal("invalidated commit-grace proof was accepted")
	}
	// Verify non-ready proof never uses commit grace.
	p.ready.Store(false)
	if bytes.Equal(p.body, nil) {
		t.Fatal("unexpected empty body")
	}
	if s.partyNativeProofCurrent(p) {
		t.Fatal("unready proof used commit grace")
	}
	s.forgetPartyNativeProof(p)
}

func TestNativePartyConnectionMultiRoundRetryRaceFree(t *testing.T) {
	f := newLeaderHandoffRoundtripFixture(t)
	s := f.service
	t.Setenv("DNFBRIDGE_PARTY_NATIVE_ADMISSION", "")
	f.formPartyThroughClientAccept(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, peer := range []*gameSession{f.leader, f.follower} {
		if err := s.startGameSessionEvents(ctx, peer); err != nil {
			t.Fatal(err)
		}
		defer s.stopGameSessionEvents(context.Background(), peer)
	}

	var p *partyNativeConnectionProof
	var err error
	if err := s.callGameSession(ctx, f.leader, "race-start-retry-proof", func() error {
		state := s.runtimePartyStateForSession(f.leader)
		p, err = s.newPartyNativeConnectionProof(f.leader, state, nativeAdmissionBody())
		if err != nil {
			return err
		}
		p.retryUntilReady = true
		_, err = s.startPartyNativeConnectionQuery(p, nil, true, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Round 1: deliver leader=0 and follower=1 concurrently from their own event loops.
	r1Leader, r1Nonce, ok := nativeAdmissionActiveRoundReplyForTest(s, p, f.leader, 0)
	if !ok {
		t.Fatal("missing round 1 leader query")
	}
	r1Follower, _, ok := nativeAdmissionActiveRoundReplyForTest(s, p, f.follower, 1)
	if !ok {
		t.Fatal("missing round 1 follower query")
	}
	errCh := make(chan error, 2)
	go func() {
		errCh <- s.callGameSession(ctx, f.leader, "r1-leader", func() error {
			return s.handlePartyNativeConnectionReply(f.leader, r1Leader)
		})
	}()
	go func() {
		errCh <- s.callGameSession(ctx, f.follower, "r1-follower", func() error {
			return s.handlePartyNativeConnectionReply(f.follower, r1Follower)
		})
	}()
	for i := 0; i < 2; i++ {
		if e := <-errCh; e != nil {
			t.Fatal(e)
		}
	}

	// Wait for rotation to round 2 and hammer stale round 1 + duplicate round 2 + valid round 2 under -race.
	r2Nonce := waitForNextNativeAdmissionRoundForTest(t, s, p, r1Nonce)
	r2Leader, gotNonce, ok := nativeAdmissionActiveRoundReplyForTest(s, p, f.leader, 0)
	if !ok || gotNonce != r2Nonce {
		t.Fatalf("missing round 2 leader query: ok=%v got=%d want=%d", ok, gotNonce, r2Nonce)
	}
	r2Follower, _, ok := nativeAdmissionActiveRoundReplyForTest(s, p, f.follower, 0)
	if !ok {
		t.Fatal("missing round 2 follower query")
	}

	// Stale round 1 reply + duplicate round 2 follower reply must be ignored cleanly under -race.
	if err := s.callGameSession(ctx, f.leader, "stale-r1", func() error {
		return s.handlePartyNativeConnectionReply(f.leader, r1Leader)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.callGameSession(ctx, f.follower, "dup-r2", func() error {
		if err := s.handlePartyNativeConnectionReply(f.follower, r2Follower); err != nil {
			return err
		}
		return s.handlePartyNativeConnectionReply(f.follower, r2Follower)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.callGameSession(ctx, f.leader, "valid-r2", func() error {
		return s.handlePartyNativeConnectionReply(f.leader, r2Leader)
	}); err != nil {
		t.Fatal(err)
	}
	waitNativePartyAdmissionForTest(t, s, p)

	for _, peer := range []*gameSession{f.leader, f.follower} {
		peer.dungeon.mu.Lock()
		active := peer.dungeon.runtime != nil
		peer.dungeon.mu.Unlock()
		if !active {
			t.Fatalf("race-free multi-round retry failed to commit dungeon for char %d", peer.selectedCharacterID)
		}
	}
	s.partyNativeAdmission.mu.Lock()
	leakedN, leakedS := len(s.partyNativeAdmission.byNonce), len(s.partyNativeAdmission.bySession)
	s.partyNativeAdmission.mu.Unlock()
	if leakedN != 0 || leakedS != 0 {
		t.Fatalf("leaked admission entries after multi-round success: byNonce=%d bySession=%d", leakedN, leakedS)
	}
}

func TestNativePartyConnectionMultiRoundTimeoutRaceFree(t *testing.T) {
	f := newLeaderHandoffRoundtripFixture(t)
	s := f.service
	t.Setenv("DNFBRIDGE_PARTY_NATIVE_ADMISSION", "")
	f.formPartyThroughClientAccept(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, peer := range []*gameSession{f.leader, f.follower} {
		if err := s.startGameSessionEvents(ctx, peer); err != nil {
			t.Fatal(err)
		}
		defer s.stopGameSessionEvents(context.Background(), peer)
	}

	var p *partyNativeConnectionProof
	var refused atomic.Bool
	if err := s.callGameSession(ctx, f.leader, "race-start-timeout-proof", func() error {
		state := s.runtimePartyStateForSession(f.leader)
		var err error
		p, err = s.newPartyNativeConnectionProof(f.leader, state, nativeAdmissionBody())
		if err != nil {
			return err
		}
		p.retryUntilReady = true
		p.deadline = time.Now().Add(600 * time.Millisecond)
		p.refuse = func(error) error {
			refused.Store(true)
			return nil
		}
		_, err = s.startPartyNativeConnectionQuery(p, nil, true, nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	r1Fail, r1Nonce, ok := nativeAdmissionActiveRoundReplyForTest(s, p, f.follower, 3)
	if !ok {
		t.Fatal("missing round 1 query")
	}
	if err := s.callGameSession(ctx, f.follower, "r1-fail", func() error {
		return s.handlePartyNativeConnectionReply(f.follower, r1Fail)
	}); err != nil {
		t.Fatal(err)
	}
	_ = waitForNextNativeAdmissionRoundForTest(t, s, p, r1Nonce)
	waitNativePartyAdmissionForTest(t, s, p)

	if !refused.Load() {
		t.Fatal("expected refuse callback on multi-round timeout")
	}
	s.partyNativeAdmission.mu.Lock()
	leakedN, leakedS := len(s.partyNativeAdmission.byNonce), len(s.partyNativeAdmission.bySession)
	s.partyNativeAdmission.mu.Unlock()
	if leakedN != 0 || leakedS != 0 {
		t.Fatalf("leaked admission entries after multi-round timeout: byNonce=%d bySession=%d", leakedN, leakedS)
	}
}
