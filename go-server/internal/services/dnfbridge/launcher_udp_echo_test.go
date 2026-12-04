package dnfbridge

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"longheng.io/server/internal/modules/dnf/channelcatalog"
	"longheng.io/server/internal/modules/dnf/channelinfo"
	"longheng.io/server/internal/platform/config"
)

type launcherUDPFixtureConn struct{ net.Conn }

func (launcherUDPFixtureConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("192.0.2.9"), Port: 55000}
}

func launcherUDPFixture(t *testing.T) (*Service, *launcherDiagnosticGrant, *gameSession) {
	t.Helper()
	s := &Service{}
	g := s.launcherDiagnostics.issue("udp-test-game", strings.Repeat("a", 32), time.Now())
	session := &gameSession{connID: "udp-test", conn: launcherUDPFixtureConn{}}
	s.bindLauncherDiagnostics(session, "udp-test-game")
	s.registerLiveGameSession(session)
	s.captureLauncherContext(session, false)
	return s, g, session
}

func launcherUDPRequest(id string, key string, seq byte) []byte {
	packet := make([]byte, 32)
	copy(packet, "PMU1")
	packet[4] = 1
	packet[5] = seq
	raw, _ := hex.DecodeString(id)
	copy(packet[8:16], raw)
	copy(packet[16:24], []byte{1, 2, 3, 4, 5, 6, 7, 8})
	secret, _ := hex.DecodeString(key)
	var k [16]byte
	copy(k[:], secret)
	copy(packet[24:], launcherUDPMAC(k, "PMU1-REQ", packet[:24])[:8])
	return packet
}

func TestLauncherUDPContractVectors(t *testing.T) {
	// Public synthetic contract vectors, shared byte-for-byte with the C# client.
	for _, v := range []struct {
		id, key, request, response string
		game                       bool
	}{
		{"0123456789abcdef", "00112233445566778899aabbccddeeff", "504d5531010000000123456789abcdefa1b2c3d4e5f607181a41559ec5f191cd", "504d553101000300a1b2c3d4e5f60718b532cde35ce70a248037bf4018041283", false},
		{"fedcba9876543210", "ffeeddccbbaa99887766554433221100", "504d553101010000fedcba987654321011223344556677886b1b1d79188ec852", "504d5531010115001122334455667788c519b96ea67fe12495910170164c27bd", true},
	} {
		t.Run(v.id, func(t *testing.T) {
			s, read, session := launcherUDPFixture(t)
			now := time.Now()
			u := newLauncherUDPEcho(s, 30064)
			var id [8]byte
			raw, _ := hex.DecodeString(v.id)
			copy(id[:], raw)
			var key [16]byte
			raw, _ = hex.DecodeString(v.key)
			copy(key[:], raw)
			g := &launcherUDPGrant{key: key, expires: now.Add(30 * time.Second), httpIP: netip.MustParseAddr("198.51.100.7")}
			if v.game {
				session.launcherDiagnostic.entry.snapshot.ConnectionGeneration = 7
				g.game = s.launcherUDPIdentity(read.ReadToken, read.CorrelationID, now)
				if g.game == nil || g.game.generation != 7 {
					t.Fatal("game fixture identity")
				}
				g.remoteRelay = true
				g.httpIP = netip.MustParseAddr("192.0.2.8")
			}
			u.grants[id] = g
			request, _ := hex.DecodeString(v.request)
			if !bytes.Equal(request[24:], launcherUDPMAC(key, "PMU1-REQ", request[:24])[:8]) {
				t.Fatal("request vector differs")
			}
			response := u.reply(request, netip.MustParseAddr("198.51.100.7"), now)
			if hex.EncodeToString(response) != v.response {
				t.Fatalf("response vector differs: %x", response)
			}
			if len(response) != len(request) {
				t.Fatal("amplification")
			}
		})
	}
	// Vector 3 is the exact disabled HTTP JSON, with no grant or address fields.
	w := httptest.NewRecorder()
	launcherUDPStatus(w, 200, "server_disabled")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"version":1,"enabled":false,"disabled_reason":"server_disabled"}` {
		t.Fatal("disabled vector differs")
	}
}

func TestLauncherUDPHTTPContract(t *testing.T) {
	s, read, session := launcherUDPFixture(t)
	u := newLauncherUDPEcho(s, 30064)
	api := &accountAPIServer{service: s, udpEcho: u}
	request := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/diagnostics/netcheck", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = "198.51.100.5:40000"
		w := httptest.NewRecorder()
		api.handleLauncherNetcheck(w, r)
		return w
	}
	for _, body := range []string{`{"read_token":""}`, `{"correlation_id":""}`, `{"read_token":"x","correlation_id":""}`, `{"read_token":null,"correlation_id":null}`, `{"read_token":1,"correlation_id":2}`, `{"unknown":1}`, `null`, `[]`, `{} {}`, `{"read_token":"` + strings.Repeat("x", 4096) + `","correlation_id":"y"}`} {
		if w := request(body); w.Code != 400 {
			t.Fatalf("accepted malformed body %d", w.Code)
		}
	}
	for _, body := range []string{`{}`, `{"read_token":"","correlation_id":""}`, `{"read_token":"missing","correlation_id":"missing"}`} {
		w := request(body)
		var reply launcherUDPGrantReply
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.ComparisonScope != "http_egress_only" || reply.ConnectionGeneration != 0 || !reply.Enabled {
			t.Fatalf("prelogin fallback: %d %s", w.Code, w.Body.String())
		}
		if len(reply.GrantID) != 16 || len(reply.MACKey) != 32 || strings.ToLower(reply.GrantID) != reply.GrantID || reply.ProbePort != 30064 {
			t.Fatal("grant wire format")
		}
		if _, err := time.Parse(time.RFC3339Nano, reply.ExpiresUTC); err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &fields)
		if len(fields) != 8 || fields["host"] != nil || fields["ip"] != nil || fields["target"] != nil {
			t.Fatal("unsafe response shape")
		}
		if w.Header().Get("Content-Type") != "application/json; charset=utf-8" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("response headers")
		}
	}
	body := `{"read_token":"` + read.ReadToken + `","correlation_id":"` + read.CorrelationID + `"}`
	w := request(body)
	var reply launcherUDPGrantReply
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	if w.Code != 200 || reply.ComparisonScope != "game_tcp_session" || reply.ConnectionGeneration != 1 {
		t.Fatal("active scope not bound")
	}
	session.stopGameTransport()
	w = request(body)
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	if w.Code != 200 || reply.ComparisonScope != "http_egress_only" || reply.ConnectionGeneration != 0 {
		t.Fatal("closed game reused")
	}
	session.launcherDiagnostic.entry.expires = time.Now().Add(-time.Second)
	w = request(body)
	_ = json.Unmarshal(w.Body.Bytes(), &reply)
	if w.Code != 200 || reply.ComparisonScope != "http_egress_only" {
		t.Fatal("expired token rejected fallback")
	}
	api.udpEcho = nil
	w = request(`{}`)
	if strings.TrimSpace(w.Body.String()) != `{"version":1,"enabled":false,"disabled_reason":"server_disabled"}` {
		t.Fatal("disabled schema")
	}
	r := httptest.NewRequest("POST", "/api/diagnostics/netcheck", strings.NewReader(`{}`))
	w = httptest.NewRecorder()
	api.handleLauncherNetcheck(w, r)
	if w.Code != 400 {
		t.Fatal("content type required")
	}
	for _, method := range []string{"GET", "PUT"} {
		r := httptest.NewRequest(method, "/api/diagnostics/netcheck", nil)
		w := httptest.NewRecorder()
		api.handleLauncherNetcheck(w, r)
		if w.Code != 404 {
			t.Fatal("method accepted")
		}
	}
}

func TestLauncherUDPProxyTrust(t *testing.T) {
	s := &Service{options: options{playerStrict: true, playerProxySecret: strings.Repeat("s", 32)}}
	u := newLauncherUDPEcho(s, 30064)
	a := &accountAPIServer{service: s, udpEcho: u}
	r := httptest.NewRequest("POST", "/api/diagnostics/netcheck", strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Player-IP", "192.0.2.2")
	w := httptest.NewRecorder()
	a.handleLauncherNetcheck(w, r)
	if w.Code != 404 || len(u.grants) != 0 {
		t.Fatal("untrusted proxy accepted")
	}
	r = httptest.NewRequest("POST", "/api/diagnostics/netcheck", strings.NewReader(`{}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Player-IP", "192.0.2.2")
	r.Header.Set("X-Player-Proxy-Key", s.options.playerProxySecret)
	w = httptest.NewRecorder()
	a.handleLauncherNetcheck(w, r)
	if w.Code != 200 {
		t.Fatal("trusted proxy rejected")
	}
	for _, g := range u.grants {
		if g.httpIP != netip.MustParseAddr("192.0.2.2") {
			t.Fatal("wrong trusted IP")
		}
	}
}

func TestLauncherUDPDropAndIdentityFences(t *testing.T) {
	s, read, session := launcherUDPFixture(t)
	now := time.Now()
	ip := netip.MustParseAddr("198.51.100.2")
	u := newLauncherUDPEcho(s, 30064)
	grant, why := u.issue(ip, s.launcherUDPIdentity(read.ReadToken, read.CorrelationID, now), false, now)
	if why != "" {
		t.Fatal(why)
	}
	valid := launcherUDPRequest(grant.GrantID, grant.MACKey, 0)
	for _, offset := range []int{0, 4, 5, 6, 7, 8, 24} {
		bad := bytes.Clone(valid)
		bad[offset] ^= 0xff
		if u.reply(bad, ip, now) != nil {
			t.Fatalf("accepted invalid byte %d", offset)
		}
	}
	for _, bad := range [][]byte{valid[:31], append(bytes.Clone(valid), 0)} {
		if u.reply(bad, ip, now) != nil {
			t.Fatal("invalid length")
		}
	}
	if response := u.reply(valid, ip, now); len(response) != 32 || response[6] != 7 {
		t.Fatalf("valid reply flags %x", response)
	}
	if u.reply(valid, ip, now) != nil {
		t.Fatal("replay accepted")
	}
	session.launcherDiagnostic.entry.snapshot.ConnectionGeneration++
	if u.reply(launcherUDPRequest(grant.GrantID, grant.MACKey, 1), ip, now) != nil {
		t.Fatal("stale generation accepted")
	}
	grant, _ = u.issue(ip, nil, false, now)
	if u.reply(launcherUDPRequest(grant.GrantID, grant.MACKey, 0), ip, now.Add(30*time.Second)) != nil {
		t.Fatal("expiry boundary")
	}
	for _, kind := range []string{"revoked", "unregistered", "disconnected", "replaced"} {
		s, read, session := launcherUDPFixture(t)
		switch kind {
		case "revoked":
			session.loginRevoked.Store(true)
		case "unregistered":
			s.unregisterLiveGameSession(session)
		case "disconnected":
			session.launcherDiagnostic.entry.snapshot.Status = "last_known"
		case "replaced":
			session.launcherDiagnostic.entry.current = "different-connection"
		}
		if s.launcherUDPIdentity(read.ReadToken, read.CorrelationID, time.Now()) != nil {
			t.Fatal("stale active identity", kind)
		}
	}
}

func TestLauncherUDPLimiterAndCapacity(t *testing.T) {
	now := time.Now()
	ip := netip.MustParseAddr("198.51.100.3")
	var l launcherUDPLimiter
	for seq := 0; seq < 3; seq++ {
		for client := 0; client < 4; client++ {
			if !l.allow(ip, now.Add(time.Duration(seq)*500*time.Millisecond), 12, 6, 200) {
				t.Fatal("four same-NAT clients throttled")
			}
		}
	}
	l = launcherUDPLimiter{}
	for i := 0; i < 12; i++ {
		if !l.allow(ip, now, 12, 6, 200) {
			t.Fatal("burst")
		}
	}
	if l.allow(ip, now, 12, 6, 200) || !l.allow(ip, now.Add(time.Second/6+1), 12, 6, 200) {
		t.Fatal("refill")
	}
	l = launcherUDPLimiter{}
	for i := 0; i < 200; i++ {
		addr := netip.AddrFrom4([4]byte{192, 0, 2, byte(i)})
		if !l.allow(addr, now, 12, 6, 200) {
			t.Fatal("global early limit")
		}
	}
	if l.allow(ip, now, 12, 6, 200) {
		t.Fatal("global exceeded")
	}
	if l.allow(ip, now.Add(999*time.Millisecond), 12, 6, 200) || !l.allow(ip, now.Add(time.Second), 12, 6, 200) {
		t.Fatal("rolling global cap exceeded or not released")
	}
	l = launcherUDPLimiter{}
	for i := 0; i < launcherUDPSourceLimit; i++ {
		addr := netip.AddrFrom4([4]byte{198, 18, byte(i >> 8), byte(i)})
		if !l.allow(addr, now, 12, 6, 100000) {
			t.Fatal("source table early limit")
		}
	}
	if l.allow(ip, now, 12, 6, 100000) || len(l.sources) != launcherUDPSourceLimit {
		t.Fatal("unbounded source state")
	}
	if !l.allow(ip, now.Add(30*time.Second), 12, 6, 100000) || len(l.sources) != 1 {
		t.Fatal("idle source reclaim")
	}
	u := newLauncherUDPEcho(&Service{}, 30064)
	for i := 0; i < 512; i++ {
		var id [8]byte
		id[0] = byte(i)
		id[1] = byte(i >> 8)
		u.grants[id] = &launcherUDPGrant{expires: now.Add(30 * time.Second)}
	}
	if _, why := u.issue(ip, nil, false, now); why != "busy" || len(u.grants) != 512 {
		t.Fatal("grant limit")
	}
	if _, why := u.issue(ip, nil, false, now.Add(30*time.Second)); why != "" || len(u.grants) != 1 {
		t.Fatal("grant reclaim")
	}
	for i := 0; i < 8; i++ {
		_, _ = u.issue(ip, nil, false, now.Add(30*time.Second))
	}
	if _, why := u.issue(ip, nil, false, now.Add(30*time.Second)); why != "rate_limited" {
		t.Fatal("HTTP rate limit")
	}
}

func TestLauncherUDPConcurrentGrantsAndReplay(t *testing.T) {
	u := newLauncherUDPEcho(&Service{}, 30064)
	now := time.Now()
	ip := netip.MustParseAddr("192.0.2.3")
	g, _ := u.issue(ip, nil, false, now)
	packet := launcherUDPRequest(g.GrantID, g.MACKey, 0)
	var count atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if u.reply(packet, ip, now) != nil {
				count.Add(1)
			}
			_, _ = u.issue(netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 20)}), nil, false, now)
		}(i)
	}
	wg.Wait()
	if count.Load() != 1 || len(u.grants) > 32 {
		t.Fatalf("concurrent replay/bounds: %d/%d", count.Load(), len(u.grants))
	}
}

func TestLauncherUDPHTTPBusyAndRateLimit(t *testing.T) {
	for _, full := range []bool{false, true} {
		s := &Service{}
		u := newLauncherUDPEcho(s, 30064)
		api := &accountAPIServer{service: s, udpEcho: u}
		if full {
			for i := 0; i < 512; i++ {
				var id [8]byte
				id[0] = byte(i)
				id[1] = byte(i >> 8)
				u.grants[id] = &launcherUDPGrant{expires: time.Now().Add(30 * time.Second)}
			}
		}
		attempts, status, reason := 9, 429, "rate_limited"
		if full {
			attempts, status, reason = 1, 503, "busy"
		}
		var w *httptest.ResponseRecorder
		for i := 0; i < attempts; i++ {
			r := httptest.NewRequest("POST", "/api/diagnostics/netcheck", strings.NewReader(`{}`))
			r.Header.Set("Content-Type", "application/json")
			w = httptest.NewRecorder()
			api.handleLauncherNetcheck(w, r)
		}
		want := `{"version":1,"enabled":false,"disabled_reason":"` + reason + `"}`
		if w.Code != status || strings.TrimSpace(w.Body.String()) != want {
			t.Fatal("busy response contract", w.Code)
		}
	}
}

func TestLauncherUDPConcurrentGameIdentity(t *testing.T) {
	s, read, session := launcherUDPFixture(t)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			s.captureLauncherContext(session, false)
			session.loginRevoked.Store(true)
			s.unregisterLiveGameSession(session)
			s.registerLiveGameSession(session)
			session.loginRevoked.Store(false)
		}
	}()
	for i := 0; i < 100; i++ {
		if identity := s.launcherUDPIdentity(read.ReadToken, read.CorrelationID, time.Now()); identity != nil {
			if identity.generation != 1 || identity.ip != netip.MustParseAddr("192.0.2.9") {
				t.Fatal("mixed game identity")
			}
		}
	}
	wg.Wait()
}

func TestLauncherUDPListenerIOAndShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u := newLauncherUDPEcho(&Service{}, 0)
	if err := u.start(ctx, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	defer u.close()
	client, err := net.DialUDP("udp4", nil, u.conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	g, _ := u.issue(netip.MustParseAddr("127.0.0.1"), nil, false, time.Now())
	packet := launcherUDPRequest(g.GrantID, g.MACKey, 0)
	for _, bad := range [][]byte{append(bytes.Clone(packet), 0), append(bytes.Clone(packet), make([]byte, 4096)...)} {
		_, _ = client.Write(bad)
		_ = client.SetReadDeadline(time.Now().Add(40 * time.Millisecond))
		var b [64]byte
		if n, err := client.Read(b[:]); err == nil || n != 0 {
			t.Fatal("oversized UDP received a response")
		}
	}
	_, _ = client.Write(packet)
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	var response [64]byte
	n, err := client.Read(response[:])
	if err != nil || n != 32 || response[6] != 3 {
		t.Fatalf("UDP round trip %d %v", n, err)
	}
	raw, _ := hex.DecodeString(g.MACKey)
	var key [16]byte
	copy(key[:], raw)
	id, _ := hex.DecodeString(g.GrantID)
	if !bytes.Equal(response[16:32], launcherUDPMAC(key, "PMU1-RSP", id, response[:16])[:16]) {
		t.Fatal("UDP response MAC")
	}
	_, _ = client.Write(packet)
	_ = client.SetReadDeadline(time.Now().Add(40 * time.Millisecond))
	if _, err := client.Read(response[:]); err == nil {
		t.Fatal("UDP replay response")
	}
	cancel()
	select {
	case <-u.done:
	case <-time.After(time.Second):
		t.Fatal("listener shutdown timeout")
	}
	u.close()
	if len(u.grants) != 0 {
		t.Fatal("shutdown retained credentials")
	}
	other, err := net.ListenUDP("udp4", u.conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal("port not released", err)
	}
	_ = other.Close()
}

func TestLauncherUDPPortConfiguration(t *testing.T) {
	for _, v := range []struct {
		raw  string
		want int
	}{{"", 0}, {"0", 0}, {"30064", 30064}, {"wrong", -1}, {"65536", 65536}} {
		t.Setenv(launcherUDPEchoPortEnv, v.raw)
		if got := launcherUDPEchoPortFromEnv(); got != v.want {
			t.Fatal(got, v.want)
		}
	}
	t.Setenv(launcherUDPEchoPortEnv, "30064")
	cfg := config.ServiceConfig{}
	cfg.Service.PublicAddr = "127.0.0.1:11111"
	cfg.Admin.Listen = "127.0.0.1:18112"
	opts := optionsFromConfig(cfg)
	if opts.diagUDPEchoPort != 30064 || len(opts.diagUDPReservedAddresses) != 3 {
		t.Fatal("options not loaded")
	}
	s := &Service{options: options{accountAPIListen: "127.0.0.1:17002", channelListen: "127.0.0.1:11001", diagUDPReservedAddresses: []string{"127.0.0.1:11002"}, partyUDPRelayProbePorts: []int{32000}, initialUDPPort1: 7200, initialUDPPort2: 7201}}
	for _, p := range []int{-1, 1, 1023, 65536, 7001, 17002, 18111, 3306, 30000, 30063, 11001, 11002, 32000, 7200, 7201} {
		s.options.diagUDPEchoPort = p
		if s.validateLauncherUDPEchoPort() == nil {
			t.Fatalf("accepted reserved port %d", p)
		}
	}
	for _, p := range []int{0, 1024, 30064, 65535} {
		s.options.diagUDPEchoPort = p
		if err := s.validateLauncherUDPEchoPort(); err != nil {
			t.Fatal(p, err)
		}
	}
	index, err := channelinfo.Parse([]byte("[server]\n1 6 `fixture` 2 `[trade]` 0 0\n[/server]\n"))
	if err != nil {
		t.Fatal(err)
	}
	s.catalog, err = channelcatalog.New(index, channelcatalog.Options{ServerID: 1})
	if err != nil {
		t.Fatal(err)
	}
	s.options.diagUDPEchoPort = 10006
	if s.validateLauncherUDPEchoPort() == nil {
		t.Fatal("catalog port conflict")
	}
	s.options.diagUDPEchoPort = 30064
	s.options.accountAPIListen = ""
	if s.validateLauncherUDPEchoPort() == nil {
		t.Fatal("enabled without HTTP")
	}
}
