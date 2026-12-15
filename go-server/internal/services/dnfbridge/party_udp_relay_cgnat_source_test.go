package dnfbridge

import (
	"bytes"
	"net"
	"testing"
	"time"
)

// TestCurrentPartyUDPRelayLearnsAlternateCGNATSourceAndRebindsPort verifies that
// a member whose UDP egress IPv4 differs from its observed game TCP IPv4 (such
// as multi-egress ISP CGNAT) establishes bidirectional relay forwarding after
// repeated datagrams from the same alternate IPv4, supports same-IP Symmetric
// NAT port rebinds, and rejects packets from a third IPv4.
func TestCurrentPartyUDPRelayLearnsAlternateCGNATSourceAndRebindsPort(t *testing.T) {
	recorder := &relayLogRecorder{}
	relay, portAB, portBA := relayDiagnosticsFixture(t, recorder)

	// Member 101's TCP binding is 127.0.0.1, but its UDP egress comes from 127.0.0.2.
	clientA := testCurrentPartyUDPClient(t, "127.0.0.2")
	defer clientA.Close()
	clientARebound := testCurrentPartyUDPClient(t, "127.0.0.2")
	defer clientARebound.Close()
	clientB := testCurrentPartyUDPClient(t, "127.0.0.1")
	defer clientB.Close()
	thirdParty := testCurrentPartyUDPClient(t, "127.0.0.3")
	defer thirdParty.Close()

	endpointAB := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(portAB)}
	endpointBA := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(portBA)}

	// Peer B sends an initial handshake before A is learned so flushInitial is exercised.
	if _, err := clientB.WriteToUDP([]byte("b-initial-probe"), endpointBA); err != nil {
		t.Fatalf("send B initial probe: %v", err)
	}
	waitRelayCondition(t, time.Second, "B initial probe buffered", func() bool {
		return relayLegStatsFor(t, relay, 202, 101).UnlearnedPeerEndpoint > 0
	})

	// First datagram from alternate IPv4 is treated as unconfirmed candidate and rejected.
	if _, err := clientA.WriteToUDP(probePayload(101), endpointAB); err != nil {
		t.Fatalf("send first alternate handshake: %v", err)
	}
	waitRelayCondition(t, time.Second, "first alternate datagram counted as rejected", func() bool {
		return relayLegStatsFor(t, relay, 101, 202).RejectedSource == 1
	})
	if stats := relayLegStatsFor(t, relay, 101, 202); stats.Received != 0 || stats.EndpointKnown {
		t.Fatalf("single alternate datagram must not lock leg: %+v", stats)
	}

	// Second datagram from the same alternate IPv4 confirms and locks 127.0.0.2.
	if _, err := clientA.WriteToUDP([]byte("a-confirm-cgnat"), endpointAB); err != nil {
		t.Fatalf("send second alternate handshake: %v", err)
	}

	// B's buffered initial probe must flush to A's learned 127.0.0.2 endpoint.
	gotAtA := readClientDatagram(t, clientA, time.Second)
	if !bytes.Equal(gotAtA, []byte("b-initial-probe")) {
		t.Fatalf("client A initial flushed payload = %q, want b-initial-probe", gotAtA)
	}
	gotAtB := readClientDatagram(t, clientB, time.Second)
	if !bytes.Equal(gotAtB, []byte("a-confirm-cgnat")) {
		t.Fatalf("client B payload = %q, want a-confirm-cgnat", gotAtB)
	}

	wantAddrA := clientA.LocalAddr().(*net.UDPAddr).String()
	statsA := relayLegStatsFor(t, relay, 101, 202)
	if !statsA.EndpointKnown || statsA.LearnedEndpoint != wantAddrA {
		t.Fatalf("learned endpoint = %q (known=%v), want %q", statsA.LearnedEndpoint, statsA.EndpointKnown, wantAddrA)
	}

	// Symmetric NAT port rebind on the same learned alternate IPv4 (127.0.0.2) must succeed.
	if _, err := clientARebound.WriteToUDP([]byte("a-rebound-port"), endpointAB); err != nil {
		t.Fatalf("send rebound alternate datagram: %v", err)
	}
	gotAtB = readClientDatagram(t, clientB, time.Second)
	if !bytes.Equal(gotAtB, []byte("a-rebound-port")) {
		t.Fatalf("client B rebound payload = %q, want a-rebound-port", gotAtB)
	}
	if _, err := clientB.WriteToUDP([]byte("b-reply-rebound"), endpointBA); err != nil {
		t.Fatalf("send B reply to rebound port: %v", err)
	}
	gotAtARebound := readClientDatagram(t, clientARebound, time.Second)
	if !bytes.Equal(gotAtARebound, []byte("b-reply-rebound")) {
		t.Fatalf("rebound client A payload = %q, want b-reply-rebound", gotAtARebound)
	}

	// A third unrelated IPv4 must be rejected even with repeated datagrams.
	rejectedBefore := relayLegStatsFor(t, relay, 101, 202).RejectedSource
	for i := 0; i < 3; i++ {
		if _, err := thirdParty.WriteToUDP([]byte("third-party-hijack"), endpointAB); err != nil {
			t.Fatalf("send third-party datagram %d: %v", i, err)
		}
	}
	waitRelayCondition(t, time.Second, "third-party datagrams rejected", func() bool {
		return relayLegStatsFor(t, relay, 101, 202).RejectedSource >= rejectedBefore+3
	})
	if leaked := readClientDatagram(t, clientB, 80*time.Millisecond); len(leaked) != 0 {
		t.Fatalf("third-party datagram leaked to client B: %q", leaked)
	}

	// Off-packet diagnostics and closure summary must record the alternate source.
	relay.reportTrafficTick(make(map[*currentPartyUDPRelayLeg]relayTrafficCounts))
	if !recorder.contains("party UDP relay alternate source learned") {
		t.Fatalf("expected alternate source log:\n%s", recorder.joined())
	}
	if !recorder.contains("learned_ip 127.0.0.2") {
		t.Fatalf("alternate source log missing learned_ip 127.0.0.2:\n%s", recorder.joined())
	}

	relay.CloseParty(77)
	if !recorder.contains("alternate_source_legs 1") {
		t.Fatalf("close summary missing alternate_source_legs 1:\n%s", recorder.joined())
	}
}

// TestCurrentPartyUDPRelayTCPAuthoritativePreemptsAndLocksAgainstAlternate verifies
// that an authoritative TCP-IPv4 datagram always preempts any prior alternate-IPv4
// learning and permanently locks the leg against subsequent alternate IPv4 traffic.
func TestCurrentPartyUDPRelayTCPAuthoritativePreemptsAndLocksAgainstAlternate(t *testing.T) {
	recorder := &relayLogRecorder{}
	relay, portAB, portBA := relayDiagnosticsFixture(t, recorder)

	alternate := testCurrentPartyUDPClient(t, "127.0.0.2")
	defer alternate.Close()
	authA := testCurrentPartyUDPClient(t, "127.0.0.1")
	defer authA.Close()
	clientB := testCurrentPartyUDPClient(t, "127.0.0.1")
	defer clientB.Close()

	endpointAB := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(portAB)}
	endpointBA := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(portBA)}

	// Even if an alternate IPv4 sends two packets first, authoritative TCP IPv4 preempts it.
	for i := 0; i < 2; i++ {
		if _, err := alternate.WriteToUDP([]byte("alt-early"), endpointAB); err != nil {
			t.Fatalf("send alternate early packet %d: %v", i, err)
		}
	}
	waitRelayCondition(t, time.Second, "alternate tentatively learned", func() bool {
		return relayLegStatsFor(t, relay, 101, 202).EndpointKnown
	})

	if _, err := clientB.WriteToUDP([]byte("b-ready"), endpointBA); err != nil {
		t.Fatalf("send B ready: %v", err)
	}
	if got := readClientDatagram(t, alternate, time.Second); !bytes.Equal(got, []byte("b-ready")) {
		t.Fatalf("alternate before preemption received %q, want b-ready", got)
	}

	if _, err := authA.WriteToUDP([]byte("auth-a-takeover"), endpointAB); err != nil {
		t.Fatalf("send authoritative A packet: %v", err)
	}

	wantAuthAddr := authA.LocalAddr().(*net.UDPAddr).String()
	waitRelayCondition(t, time.Second, "authoritative TCP IPv4 preempted leg", func() bool {
		return relayLegStatsFor(t, relay, 101, 202).LearnedEndpoint == wantAuthAddr
	})

	// Subsequent traffic from B must go to authA (127.0.0.1), never back to alternate (127.0.0.2).
	if _, err := clientB.WriteToUDP([]byte("b-to-auth-a"), endpointBA); err != nil {
		t.Fatalf("send B to auth A: %v", err)
	}
	gotAtAuthA := readClientDatagram(t, authA, time.Second)
	if !bytes.Equal(gotAtAuthA, []byte("b-to-auth-a")) {
		t.Fatalf("auth A received %q, want b-to-auth-a", gotAtAuthA)
	}
	if leaked := readClientDatagram(t, alternate, 80*time.Millisecond); len(leaked) != 0 {
		t.Fatalf("post-preemption payload leaked to alternate: %q", leaked)
	}

	// Once TCP IPv4 has locked the leg, repeated alternate IPv4 packets are always rejected.
	rejectedBefore := relayLegStatsFor(t, relay, 101, 202).RejectedSource
	for i := 0; i < 4; i++ {
		if _, err := alternate.WriteToUDP([]byte("alt-after-tcp-lock"), endpointAB); err != nil {
			t.Fatalf("send post-lock alternate packet %d: %v", i, err)
		}
	}
	waitRelayCondition(t, time.Second, "post-lock alternate packets rejected", func() bool {
		return relayLegStatsFor(t, relay, 101, 202).RejectedSource >= rejectedBefore+4
	})
	if stats := relayLegStatsFor(t, relay, 101, 202); stats.LearnedEndpoint != wantAuthAddr {
		t.Fatalf("learned endpoint changed to %q after TCP lock, want %q", stats.LearnedEndpoint, wantAuthAddr)
	}
}

// TestCurrentPartyUDPRelayInterleavedAlternateSinglePacketsStayRejected ensures
// interleaved single packets from distinct non-TCP IPv4 sources cannot accumulate
// to confirm an alternate endpoint.
func TestCurrentPartyUDPRelayInterleavedAlternateSinglePacketsStayRejected(t *testing.T) {
	recorder := &relayLogRecorder{}
	relay, portAB, _ := relayDiagnosticsFixture(t, recorder)

	alt1 := testCurrentPartyUDPClient(t, "127.0.0.2")
	defer alt1.Close()
	alt2 := testCurrentPartyUDPClient(t, "127.0.0.3")
	defer alt2.Close()

	endpointAB := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(portAB)}
	sendAndWait := func(conn *net.UDPConn, wantRejected uint64) {
		t.Helper()
		if _, err := conn.WriteToUDP([]byte("stray-scan"), endpointAB); err != nil {
			t.Fatalf("send stray scan: %v", err)
		}
		waitRelayCondition(t, time.Second, "stray scan rejected", func() bool {
			return relayLegStatsFor(t, relay, 101, 202).RejectedSource >= wantRejected
		})
	}
	sendAndWait(alt1, 1)
	sendAndWait(alt2, 2)
	sendAndWait(alt1, 3)

	stats := relayLegStatsFor(t, relay, 101, 202)
	if stats.Received != 0 || stats.EndpointKnown {
		t.Fatalf("interleaved single packets must not confirm endpoint: %+v", stats)
	}
}
