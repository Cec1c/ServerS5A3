package dnfbridge

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dnfrepo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/worldmap"
)

func TestLauncherContextLifecycle(t *testing.T) {
	s := &Service{gameSessions: make(map[uint16]*gameSession)}
	grant := s.launcherDiagnostics.issue("game-token-fixture", strings.Repeat("a", 32), time.Now())
	if grant == nil {
		t.Fatal("no grant")
	}
	first := &gameSession{connID: "game-1", characterGeneration: 1}
	s.bindLauncherDiagnostics(first, "game-token-fixture")
	s.captureLauncherContext(first, false)
	entry := first.launcherDiagnostic.entry
	if entry.snapshot.Fields["character_name"].Value != nil {
		t.Fatal("unselected identity must be empty")
	}
	first.selectedCharacterID = 11
	first.launcherCharacterID = 11
	first.launcherCharacterName = "Fixture A"
	s.gameSessions[11] = first
	s.captureLauncherContext(first, false)
	first.selectedCharacterID = 0
	delete(s.gameSessions, 11)
	s.captureLauncherContext(first, false)
	if entry.snapshot.Fields["character_name"].Value != nil {
		t.Fatal("return to selection retained A")
	}
	first.selectedCharacterID = 22
	first.characterGeneration = 2
	first.launcherCharacterID = 22
	first.launcherCharacterName = "Fixture B"
	s.gameSessions[22] = first
	s.captureLauncherContext(first, false)
	second := &gameSession{connID: "game-2", selectedCharacterID: 22, characterGeneration: 3, launcherCharacterID: 22, launcherCharacterName: "Fixture B"}
	s.bindLauncherDiagnostics(second, "game-token-fixture")
	s.gameSessions[22] = second
	s.captureLauncherContext(second, false)
	s.captureLauncherContext(first, true)
	if entry.snapshot.Fields["connection_id"].Value == nil || *entry.snapshot.Fields["connection_id"].Value != "game-2" || entry.snapshot.Status != "current" {
		t.Fatal("retired connection overwrote reconnect")
	}
	second.dungeon.runtime = &runtimeDungeonState{Dungeon: worldmap.Dungeon{ID: 310}, Character: dnfrepo.CharacterRecord{CharacterID: "22"}, settlementPhase: currentDungeonSettlementPhaseCardsRevealed, startedAt: time.Now()}
	s.captureLauncherContext(second, false)
	s.captureLauncherContext(second, true)
	if *entry.snapshot.Fields["character_name"].Value != "Fixture B" || *entry.snapshot.Fields["settlement_phase"].Value != "cards_revealed" || entry.snapshot.Fields["character_name"].Status != "last_known" || entry.events[len(entry.events)-1].Kind != "business_disconnect" {
		t.Fatal("disconnect lost B or settlement phase")
	}
	api := &accountAPIServer{service: s}
	body := `{"read_token":"` + grant.ReadToken + `","correlation_id":"` + grant.CorrelationID + `","after":0}`
	w := httptest.NewRecorder()
	api.handleLauncherDiagnostics(w, httptest.NewRequest("POST", "/api/diagnostics/context", strings.NewReader(body)))
	if w.Code != 200 || strings.Contains(w.Body.String(), grant.ReadToken) || strings.Contains(w.Body.String(), "game-token-fixture") {
		t.Fatal("readback failed or leaked credentials")
	}
	var reply launcherContextReply
	if json.Unmarshal(w.Body.Bytes(), &reply) != nil || len(reply.Events) < 5 || reply.Snapshot.CorrelationID != grant.CorrelationID {
		t.Fatal("timeline incomplete")
	}
	if path := os.Getenv("DNF_LAUNCHER_CONTEXT_FIXTURE"); path != "" {
		if err := os.WriteFile(path, w.Body.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w = httptest.NewRecorder()
	api.handleLauncherDiagnostics(w, httptest.NewRequest("POST", "/api/diagnostics/context", strings.NewReader(body)))
	if w.Code != 429 {
		t.Fatal("poll not bounded")
	}
	body = strings.Replace(body, grant.CorrelationID, strings.Repeat("b", 32), 1)
	w = httptest.NewRecorder()
	api.handleLauncherDiagnostics(w, httptest.NewRequest("POST", "/api/diagnostics/context", strings.NewReader(body)))
	if w.Code != 404 {
		t.Fatal("cross-correlation read accepted")
	}
}

func TestLauncherContextConcurrentReadAndLimits(t *testing.T) {
	s := &Service{gameSessions: make(map[uint16]*gameSession)}
	grant := s.launcherDiagnostics.issue("game-token", strings.Repeat("a", 32), time.Now())
	game := &gameSession{connID: "game-owner", selectedCharacterID: 7, launcherCharacterID: 7, launcherCharacterName: "Fixture"}
	s.gameSessions[7] = game
	s.bindLauncherDiagnostics(game, "game-token")
	api := &accountAPIServer{service: s}
	body := `{"read_token":"` + grant.ReadToken + `","correlation_id":"` + grant.CorrelationID + `","after":0}`
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			game.characterGeneration = uint64(i + 1)
			s.captureLauncherContext(game, false)
		}
	}()
	for i := 0; i < 100; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/diagnostics/context", strings.NewReader(body))
		if i%2 == 0 {
			req.Header.Set("X-PM-Diagnostics-Capabilities", "context-v2")
		}
		api.handleLauncherDiagnostics(w, req)
		if w.Code != 200 && w.Code != 429 {
			t.Fatalf("read status %d", w.Code)
		}
	}
	wg.Wait()
	w := httptest.NewRecorder()
	api.handleLauncherDiagnostics(w, httptest.NewRequest("POST", "/api/diagnostics/context", strings.NewReader(strings.Replace(body, `"after":0`, `"after":18446744073709551615`, 1))))
	if w.Code != 400 {
		t.Fatal("future cursor accepted")
	}
	s.launcherDiagnostics.mu.Lock()
	game.launcherDiagnostic.entry.expires = time.Now().Add(-time.Second)
	s.launcherDiagnostics.mu.Unlock()
	w = httptest.NewRecorder()
	api.handleLauncherDiagnostics(w, httptest.NewRequest("POST", "/api/diagnostics/context", strings.NewReader(body)))
	if w.Code != 404 {
		t.Fatal("expired capability accepted")
	}
	for i := 0; i < 256; i++ {
		if s.launcherDiagnostics.issue("new-token-"+strconv.Itoa(i), strings.Repeat("a", 32), time.Now()) == nil {
			t.Fatalf("early subscriber limit %d", i)
		}
	}
	if s.launcherDiagnostics.issue("overflow", strings.Repeat("b", 32), time.Now()) != nil {
		t.Fatal("subscriber limit exceeded")
	}
}

func TestLauncherContextProjectionContract(t *testing.T) {
	s := &Service{}
	grant := s.launcherDiagnostics.issue("projection-game", strings.Repeat("c", 32), time.Now())
	game := &gameSession{connID: "projection-connection"}
	s.bindLauncherDiagnostics(game, "projection-game")
	s.captureLauncherContext(game, false)
	e := game.launcherDiagnostic.entry
	first := projectLauncherContext(e.snapshot, true)
	second := projectLauncherContext(first, true)
	second.Fields["party_udp_mode"] = launcherField("remote")
	third := projectLauncherContext(second, true)
	third.Fields["reason_code"] = launcherField("fixture_changed")
	e.snapshot = third
	e.events = []launcherContextEvent{{1, "connection_changed", first}, {2, "party_udp_changed", second}, {3, "future_event", third}}
	e.sequence = 3
	sharedState := func() []byte {
		data, err := json.Marshal(struct {
			Snapshot launcherContextSnapshot
			Events   []launcherContextEvent
			Baseline launcherContextSnapshot
		}{e.snapshot, e.events, e.eventBaseline})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before := sharedState()
	api := &accountAPIServer{service: s}
	for _, test := range []struct {
		header        string
		count, events int
		after         uint64
	}{{"", 15, 2, 0}, {"unknown", 15, 2, 0}, {"context-v2", 26, 3, 0}, {"extra, context-v2", 26, 2, 1}, {"", 15, 1, 1}} {
		t.Run(test.header+strconv.FormatUint(test.after, 10), func(t *testing.T) {
			e.lastPoll = time.Time{}
			body := `{"read_token":"` + grant.ReadToken + `","correlation_id":"` + grant.CorrelationID + `","after":` + strconv.FormatUint(test.after, 10) + `}`
			r := httptest.NewRequest("POST", "/api/diagnostics/context", strings.NewReader(body))
			if test.header != "" {
				r.Header.Set("X-PM-Diagnostics-Capabilities", test.header)
			}
			w := httptest.NewRecorder()
			api.handleLauncherDiagnostics(w, r)
			var reply launcherContextReply
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
				t.Fatalf("response %d %s", w.Code, w.Body.String())
			}
			if len(reply.Snapshot.Fields) != test.count || len(reply.Events) != test.events || reply.LastSequence != 3 {
				t.Fatalf("wrong projection: %+v", reply)
			}
			last := test.after
			for _, event := range reply.Events {
				if len(event.Snapshot.Fields) != test.count || event.Sequence <= last || event.Sequence > reply.LastSequence {
					t.Fatal("historical projection/cursor")
				}
				if test.count == 15 && !legacyLauncherEvent(event.Kind) {
					t.Fatal("extended event leaked")
				}
				last = event.Sequence
			}
			if test.count == 15 && reply.Events[len(reply.Events)-1].Kind != "context_changed" {
				t.Fatal("legacy change lost")
			}
		})
	}
	after := sharedState()
	if string(before) != string(after) {
		t.Fatal("projection mutated shared state")
	}
	for _, v2 := range []bool{false, true} {
		copy := projectLauncherContext(e.snapshot, v2)
		*copy.Fields["reason_code"].Value = "mutated"
		delete(copy.Fields, "character_id")
		if *e.snapshot.Fields["reason_code"].Value != "fixture_changed" || len(e.snapshot.Fields) != 26 {
			t.Fatal("map or pointer alias")
		}
	}
}

func TestLauncherContextCapabilities(t *testing.T) {
	for _, raw := range []string{"Context-v2", "context-v2,", "context-v2, bad!", strings.Repeat("x", 33), strings.Repeat("a,", 8) + "context-v2"} {
		r := httptest.NewRequest("POST", "/api/diagnostics/context", strings.NewReader("{}"))
		r.Header.Set("X-PM-Diagnostics-Capabilities", raw)
		w := httptest.NewRecorder()
		(&accountAPIServer{service: &Service{}}).handleLauncherDiagnostics(w, r)
		if w.Code != 400 {
			t.Fatalf("accepted invalid capabilities %q", raw)
		}
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Add("X-PM-Diagnostics-Capabilities", strings.Repeat("a,", 7)+"a")
	r.Header.Add("X-PM-Diagnostics-Capabilities", "context-v2")
	if _, ok := launcherContextV2(r.Header); ok {
		t.Fatal("multiple headers bypassed limit")
	}
}

func TestLauncherContextRingProjection(t *testing.T) {
	s := &Service{}
	grant := s.launcherDiagnostics.issue("ring", strings.Repeat("a", 32), time.Now())
	game := &gameSession{connID: "ring"}
	s.bindLauncherDiagnostics(game, "ring")
	for i := 0; i < 70; i++ {
		game.launcherLastReasonCode = strconv.Itoa(i)
		s.captureLauncherContext(game, false)
	}
	e := game.launcherDiagnostic.entry
	if len(e.events) != 64 || e.eventBaseline.Fields["reason_code"].Value == nil || *e.eventBaseline.Fields["reason_code"].Value != "5" {
		t.Fatal("ring baseline lost")
	}
	// Oldest retained event changes only an extended field, compared to the
	// evicted predecessor. It must be suppressed even when the cursor is lost.
	e.events[0].Kind = "party_udp_changed"
	e.events[0].Snapshot = projectLauncherContext(e.eventBaseline, true)
	e.events[0].Snapshot.Fields["party_udp_received_pkts"] = launcherField("1")
	w := httptest.NewRecorder()
	(&accountAPIServer{service: s}).handleLauncherDiagnostics(w, httptest.NewRequest("POST", "/api/diagnostics/context", strings.NewReader(`{"read_token":"`+grant.ReadToken+`","correlation_id":"`+grant.CorrelationID+`"}`)))
	var reply launcherContextReply
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	if w.Code != 200 || !reply.EventsLost || len(reply.Events) != 63 || reply.Events[0].Sequence != 8 || reply.LastSequence != 70 {
		t.Fatalf("lost cursor projection: %+v", reply)
	}
}

func TestLauncherContextPartyUDPReadOnly(t *testing.T) {
	key := currentPartyUDPRelayLegKey{partyID: 2, ownerID: 7, peerID: 8}
	leg := &currentPartyUDPRelayLeg{key: key, port: 30000, binding: currentPartyUDPRelayBinding{generation: 3}, received: 9, forwarded: 4, rejectedSource: 2, unlearnedPeerEndpoint: 1}
	leg.learnedPort.Store(45000)
	relay := &currentPartyUDPRelay{enabled: true, legs: map[currentPartyUDPRelayLegKey]*currentPartyUDPRelayLeg{key: leg}}
	s := &Service{partyUDPRelay: relay}
	f := map[string]launcherContextField{}
	s.captureLauncherPartyUDP(f, 2, 7, 3)
	for key, want := range map[string]string{"party_udp_mode": "embedded", "party_udp_relay_ready": "true", "party_udp_received_pkts": "9", "party_udp_forwarded_pkts": "4", "party_udp_rejected_source": "2", "party_udp_unlearned_peer": "1", "party_udp_advertised_port": "30000", "party_udp_learned": "true"} {
		if f[key].Value == nil || *f[key].Value != want {
			t.Fatalf("%s = %+v", key, f[key])
		}
	}
	s.captureLauncherPartyUDP(f, 2, 7, 4)
	if f["party_udp_received_pkts"].Value != nil {
		t.Fatal("retired character generation counters")
	}
	s.partyUDPRelayRemote = &currentPartyUDPRelayRemote{connected: true, roomBase: 100, matrices: map[uint32]*partyUDPRelayRemoteMatrix{102: {ports: map[partyUDPRelayRemoteLegKey]uint16{{owner: 7, peer: 8}: 32001}}}}
	s.captureLauncherPartyUDP(f, 2, 7, 3)
	if *f["party_udp_mode"].Value != "remote" || *f["party_udp_relay_ready"].Value != "true" || !reflect.DeepEqual(f["party_udp_received_pkts"], launcherUnavailable("remote_stats_unavailable")) {
		t.Fatal("remote cache semantics")
	}
	s.partyUDPRelayRemote.matrices[102].ports[partyUDPRelayRemoteLegKey{owner: 7, peer: 9}] = 32002
	s.captureLauncherPartyUDP(f, 2, 7, 3)
	if f["party_udp_advertised_port"].Value != nil || f["party_udp_advertised_port"].Reason != "multiple_directed_ports" {
		t.Fatal("ambiguous port")
	}
}

func TestLauncherContextIdleExpiry(t *testing.T) {
	s := &Service{}
	now := time.Now()
	grant := s.launcherDiagnostics.issue("idle-token", strings.Repeat("c", 32), now)
	game := &gameSession{connID: "idle-game"}
	s.bindLauncherDiagnostics(game, "idle-token")
	s.captureLauncherContext(game, false)
	e := game.launcherDiagnostic.entry
	sequence := e.sequence
	e.idleUntil = now.Add(-time.Second)
	s.captureLauncherContext(game, true)
	if e.sequence != sequence || e.snapshot.Status != "current" {
		t.Fatal("idle subscription continued collecting")
	}
	other := &gameSession{connID: "late-game"}
	s.bindLauncherDiagnostics(other, "idle-token")
	if other.launcherDiagnostic != nil {
		t.Fatal("idle subscription accepted a new game connection")
	}
	w := httptest.NewRecorder()
	api := &accountAPIServer{service: s}
	body := `{"read_token":"` + grant.ReadToken + `","correlation_id":"` + grant.CorrelationID + `","after":0}`
	api.handleLauncherDiagnostics(w, httptest.NewRequest("POST", "/api/diagnostics/context", strings.NewReader(body)))
	if w.Code != 404 {
		t.Fatal("idle credential accepted")
	}
	if s.launcherDiagnostics.issue("fresh-token", strings.Repeat("d", 32), now) == nil || len(s.launcherDiagnostics.launches) != 1 || len(s.launcherDiagnostics.readers) != 1 {
		t.Fatal("idle subscription was not removed during issuance")
	}
}

func TestLauncherContextOptInIsolationAndBounds(t *testing.T) {
	s := &Service{gameSessions: make(map[uint16]*gameSession)}
	if s.launcherDiagnostics.issue("token", "", time.Now()) != nil {
		t.Fatal("collection without opt in")
	}
	ga := s.launcherDiagnostics.issue("a", strings.Repeat("a", 32), time.Now())
	gb := s.launcherDiagnostics.issue("b", strings.Repeat("b", 32), time.Now())
	a := &gameSession{connID: "game-a", selectedCharacterID: 1, launcherCharacterID: 1, launcherCharacterName: "Fixture A"}
	b := &gameSession{connID: "game-b", selectedCharacterID: 2, launcherCharacterID: 2, launcherCharacterName: "Fixture B"}
	s.gameSessions[1] = a
	s.gameSessions[2] = b
	s.bindLauncherDiagnostics(a, "a")
	s.bindLauncherDiagnostics(b, "b")
	for i := 0; i < 100; i++ {
		a.characterGeneration = uint64(i + 1)
		s.captureLauncherContext(a, false)
	}
	s.captureLauncherContext(b, false)
	if len(a.launcherDiagnostic.entry.events) != 64 || *b.launcherDiagnostic.entry.snapshot.Fields["character_name"].Value != "Fixture B" || ga.CorrelationID == gb.CorrelationID {
		t.Fatal("bounded per-client timeline invalid")
	}
	api := &accountAPIServer{service: s}
	for _, body := range []string{`{"read_token":"` + ga.ReadToken + `","correlation_id":"` + gb.CorrelationID + `"}`, `{"read_token":"` + strings.Repeat("f", 64) + `","correlation_id":"` + ga.CorrelationID + `"}`} {
		w := httptest.NewRecorder()
		api.handleLauncherDiagnostics(w, httptest.NewRequest("POST", "/api/diagnostics/context", strings.NewReader(body)))
		if w.Code != 404 {
			t.Fatal("cross-client capability accepted")
		}
	}
	w := httptest.NewRecorder()
	api.handleLauncherDiagnostics(w, httptest.NewRequest("POST", "/api/diagnostics/context", strings.NewReader(`{"read_token":"`+ga.ReadToken+`","correlation_id":"`+ga.CorrelationID+`","after":0}`)))
	var reply launcherContextReply
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	if !reply.EventsLost || len(reply.Events) != 64 {
		t.Fatal("truncation not reported")
	}
}
