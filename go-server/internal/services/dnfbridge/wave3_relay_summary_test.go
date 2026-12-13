package dnfbridge

import "testing"

func TestWave3RelaySummaryOnlyWhenDiagnosticCountersChange(t *testing.T) {
	recorder := &relayLogRecorder{}
	leg := &currentPartyUDPRelayLeg{key: currentPartyUDPRelayLegKey{partyID: 7, ownerID: 1, peerID: 2}}
	relay := &currentPartyUDPRelay{legs: map[currentPartyUDPRelayLegKey]*currentPartyUDPRelayLeg{leg.key: leg}, logWarn: recorder.log}
	relay.reportTrafficSnapshot()
	if len(recorder.messages) != 0 {
		t.Fatal("zero counters logged")
	}
	leg.traffic.failed.Add(1)
	relay.reportTrafficSnapshot()
	relay.reportTrafficSnapshot()
	if len(recorder.messages) != 1 {
		t.Fatalf("unchanged total repeated: %d summaries", len(recorder.messages))
	}
	leg.traffic.forwarded.Add(100)
	relay.reportTrafficSnapshot()
	if len(recorder.messages) != 1 {
		t.Fatal("healthy forwarded traffic repeated old failures")
	}
	leg.traffic.missing.Add(1)
	relay.reportTrafficSnapshot()
	if len(recorder.messages) != 2 || !recorder.contains("missing_opposite 1") {
		t.Fatal("new missing-leg failure not reported")
	}
	leg.traffic.failed.Add(1)
	relay.reportTrafficSnapshot()
	if len(recorder.messages) != 3 || !recorder.contains("write_failed 2") {
		t.Fatal("new failure lost cumulative total")
	}
	// A new generation with the same directed key must report its first failure.
	replacement := &currentPartyUDPRelayLeg{key: leg.key}
	replacement.traffic.failed.Add(1)
	relay.legs[leg.key] = replacement
	relay.reportTrafficSnapshot()
	if len(recorder.messages) != 4 {
		t.Fatal("new leg inherited old suppression")
	}
}

func BenchmarkWave3RelayUnchangedSummary(b *testing.B) {
	leg := &currentPartyUDPRelayLeg{key: currentPartyUDPRelayLegKey{partyID: 7}}
	leg.traffic.failed.Add(1)
	calls := 0
	relay := &currentPartyUDPRelay{legs: map[currentPartyUDPRelayLegKey]*currentPartyUDPRelayLeg{leg.key: leg}, logWarn: func(string, ...any) { calls++ }}
	relay.reportTrafficSnapshot()
	calls = 0
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		relay.reportTrafficSnapshot()
	}
	b.ReportMetric(float64(calls)/float64(b.N), "logs/op")
}
