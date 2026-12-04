package dnfbridge

// PMU1 is an opt-in reachability probe. Credentials and observed addresses are
// memory-only and are never added to context snapshots, logs, or diagnostics.
import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const launcherUDPEchoPortEnv = "DNFBRIDGE_DIAG_UDP_ECHO_PORT"
const launcherUDPGrantLimit = 512
const launcherUDPGrantTTL = 30 * time.Second
const launcherUDPSourceLimit = 1024

type launcherUDPIdentity struct {
	entry      *launcherDiagnosticEntry
	session    *gameSession
	connection string
	generation uint64
	ip         netip.Addr
}

// Locks are never nested with the diagnostic store, session owner or relay.
func (s *Service) launcherUDPIdentity(readToken, correlation string, now time.Time) *launcherUDPIdentity {
	if readToken == "" || correlation == "" {
		return nil
	}
	d := &s.launcherDiagnostics
	d.mu.Lock()
	e := d.readers[sha256.Sum256([]byte(readToken))]
	if e == nil || e.correlation != correlation || !now.Before(e.expires) || !now.Before(e.idleUntil) || e.snapshot.Status != "current" || e.snapshot.ConnectionGeneration == 0 {
		d.mu.Unlock()
		return nil
	}
	identity := &launcherUDPIdentity{entry: e, connection: e.current, generation: e.snapshot.ConnectionGeneration}
	d.mu.Unlock()
	s.mu.Lock()
	identity.session = s.liveGameSessions[identity.connection]
	s.mu.Unlock()
	if identity.session == nil || identity.session.conn == nil {
		return nil
	}
	addr, ok := identity.session.conn.RemoteAddr().(*net.TCPAddr)
	if !ok {
		return nil
	}
	ip, ok := netip.AddrFromSlice(addr.IP)
	if !ok || !ip.Unmap().Is4() {
		return nil
	}
	identity.ip = ip.Unmap()
	if !s.launcherUDPIdentityActive(identity, now) {
		return nil
	}
	return identity
}

func (s *Service) launcherUDPIdentityActive(identity *launcherUDPIdentity, now time.Time) bool {
	if identity == nil {
		return true
	}
	session := identity.session
	if session == nil || session.loginRevoked.Load() || session.gameTransportContext().Err() != nil {
		return false
	}
	s.mu.Lock()
	live := s.liveGameSessions[identity.connection] == session
	s.mu.Unlock()
	if !live {
		return false
	}
	d := &s.launcherDiagnostics
	d.mu.Lock()
	defer d.mu.Unlock()
	e := identity.entry
	return e != nil && now.Before(e.expires) && now.Before(e.idleUntil) && e.current == identity.connection && e.snapshot.Status == "current" && e.snapshot.ConnectionGeneration == identity.generation
}

type launcherUDPGrant struct {
	key         [16]byte
	expires     time.Time
	used        byte
	httpIP      netip.Addr
	game        *launcherUDPIdentity
	remoteRelay bool
}

type launcherUDPGrantReply struct {
	Version              int    `json:"version"`
	Enabled              bool   `json:"enabled"`
	GrantID              string `json:"grant_id"`
	MACKey               string `json:"mac_key"`
	ProbePort            int    `json:"probe_port"`
	ExpiresUTC           string `json:"expires_utc"`
	ComparisonScope      string `json:"comparison_scope"`
	ConnectionGeneration uint64 `json:"connection_generation"`
}

type launcherUDPBucket struct {
	tokens float64
	at     time.Time
}

func (b *launcherUDPBucket) take(now time.Time, burst, rate float64) bool {
	if b.at.IsZero() {
		b.tokens = burst
		b.at = now
	}
	if delta := now.Sub(b.at).Seconds(); delta > 0 {
		b.tokens = min(burst, b.tokens+delta*rate)
		b.at = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// Limiter state is bounded even when clients rotate addresses. Full tables
// reject new sources until an idle entry expires; active buckets are not evicted.
type launcherUDPLimiter struct {
	sources map[netip.Addr]*launcherUDPBucket
	global  []time.Time // rolling one-second window, bounded by the configured cap
}

func (l *launcherUDPLimiter) allow(ip netip.Addr, now time.Time, burst, rate float64, global int) bool {
	if !ip.IsValid() {
		return false
	}
	expired := 0
	for expired < len(l.global) && now.Sub(l.global[expired]) >= time.Second {
		expired++
	}
	if expired > 0 {
		l.global = append(l.global[:0], l.global[expired:]...)
	}
	if len(l.global) >= global {
		return false
	}
	l.global = append(l.global, now)
	if l.sources == nil {
		l.sources = make(map[netip.Addr]*launcherUDPBucket)
	}
	b := l.sources[ip]
	if b == nil {
		if len(l.sources) >= launcherUDPSourceLimit {
			for key, candidate := range l.sources {
				if now.Sub(candidate.at) >= launcherUDPGrantTTL {
					delete(l.sources, key)
				}
			}
			if len(l.sources) >= launcherUDPSourceLimit {
				return false
			}
		}
		b = &launcherUDPBucket{}
		l.sources[ip] = b
	}
	return b.take(now, burst, rate)
}

type launcherUDPEcho struct {
	mu                  sync.Mutex
	service             *Service
	port                int
	grants              map[[8]byte]*launcherUDPGrant
	udpLimit, httpLimit launcherUDPLimiter
	conn                *net.UDPConn // immutable after start, published before HTTP serving
	done                chan struct{}
	closed              bool
}

func newLauncherUDPEcho(s *Service, port int) *launcherUDPEcho {
	return &launcherUDPEcho{service: s, port: port, grants: make(map[[8]byte]*launcherUDPGrant)}
}

func (u *launcherUDPEcho) issue(ip netip.Addr, game *launcherUDPIdentity, remote bool, now time.Time) (launcherUDPGrantReply, string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return launcherUDPGrantReply{}, "busy"
	}
	if !u.httpLimit.allow(ip, now, 8, 2, 32) {
		return launcherUDPGrantReply{}, "rate_limited"
	}
	for id, g := range u.grants {
		if !now.Before(g.expires) {
			delete(u.grants, id)
		}
	}
	if len(u.grants) >= launcherUDPGrantLimit {
		return launcherUDPGrantReply{}, "busy"
	}
	var id [8]byte
	g := &launcherUDPGrant{expires: now.Add(launcherUDPGrantTTL), httpIP: ip, game: game, remoteRelay: remote}
	if _, err := rand.Read(id[:]); err != nil {
		return launcherUDPGrantReply{}, "busy"
	}
	if _, exists := u.grants[id]; exists {
		return launcherUDPGrantReply{}, "busy"
	}
	if _, err := rand.Read(g.key[:]); err != nil {
		return launcherUDPGrantReply{}, "busy"
	}
	u.grants[id] = g
	out := launcherUDPGrantReply{1, true, hex.EncodeToString(id[:]), hex.EncodeToString(g.key[:]), u.port, g.expires.UTC().Format(time.RFC3339Nano), "http_egress_only", 0}
	if game != nil {
		out.ComparisonScope = "game_tcp_session"
		out.ConnectionGeneration = game.generation
	}
	return out, ""
}

func launcherUDPMAC(key [16]byte, label string, parts ...[]byte) []byte {
	h := hmac.New(sha256.New, key[:])
	_, _ = h.Write([]byte(label))
	for _, part := range parts {
		_, _ = h.Write(part)
	}
	return h.Sum(nil)
}

func (u *launcherUDPEcho) reply(packet []byte, source netip.Addr, now time.Time) []byte {
	if len(packet) != 32 || string(packet[:4]) != "PMU1" || packet[4] != 1 || packet[5] > 2 || packet[6] != 0 || packet[7] != 0 {
		return nil
	}
	source = source.Unmap()
	var id [8]byte
	copy(id[:], packet[8:16])
	u.mu.Lock()
	defer u.mu.Unlock()
	g := u.grants[id]
	if u.closed || g == nil || !now.Before(g.expires) || g.used&(1<<packet[5]) != 0 || !u.udpLimit.allow(source, now, 12, 6, 200) {
		return nil
	}
	if !hmac.Equal(packet[24:32], launcherUDPMAC(g.key, "PMU1-REQ", packet[:24])[:8]) {
		return nil
	}
	if g.game != nil && !u.service.launcherUDPIdentityActive(g.game, now) {
		delete(u.grants, id)
		return nil
	}
	g.used |= 1 << packet[5]
	response := make([]byte, 32)
	copy(response, "PMU1")
	response[4] = 1
	response[5] = packet[5]
	if g.httpIP.IsValid() {
		response[6] |= 1
		if source == g.httpIP {
			response[6] |= 2
		}
	}
	if g.game != nil {
		response[6] |= 4
		if source == g.game.ip {
			response[6] |= 8
		}
	}
	if g.remoteRelay {
		response[6] |= 16
	}
	copy(response[8:16], packet[16:24])
	copy(response[16:32], launcherUDPMAC(g.key, "PMU1-RSP", id[:], response[:16])[:16])
	return response
}

func (u *launcherUDPEcho) start(ctx context.Context, host string) error {
	ip := net.ParseIP(host)
	if host != "" && (ip == nil || ip.To4() == nil) {
		return errors.New("diagnostic UDP bind host must be IPv4")
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip, Port: u.port})
	if err != nil {
		return fmt.Errorf("listen diagnostic UDP: %w", err)
	}
	u.conn = conn
	u.port = conn.LocalAddr().(*net.UDPAddr).Port
	u.done = make(chan struct{})
	go func() {
		defer close(u.done)
		defer func() {
			u.mu.Lock()
			u.closed = true
			clear(u.grants)
			u.mu.Unlock()
			_ = conn.Close()
		}()
		var buffer [33]byte // a truncated oversized datagram can never pass len==32
		for {
			n, source, err := conn.ReadFromUDPAddrPort(buffer[:])
			if err != nil {
				return
			}
			if response := u.reply(buffer[:n], source.Addr(), time.Now()); response != nil {
				_ = conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
				_, _ = conn.WriteToUDPAddrPort(response, source)
			}
		}
	}()
	go func() {
		select {
		case <-ctx.Done():
			u.close()
		case <-u.done:
		}
	}()
	return nil
}

func (u *launcherUDPEcho) close() {
	if u == nil {
		return
	}
	u.mu.Lock()
	u.closed = true
	clear(u.grants)
	u.mu.Unlock()
	if u.conn != nil {
		_ = u.conn.Close()
		<-u.done
	}
}

func launcherUDPStatus(w http.ResponseWriter, code int, reason string) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(struct {
		Version int    `json:"version"`
		Enabled bool   `json:"enabled"`
		Reason  string `json:"disabled_reason"`
	}{1, false, reason})
}

func (a *accountAPIServer) handleLauncherNetcheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	clientIP := a.clientIP(r)
	if r.Method != http.MethodPost || r.URL.RawQuery != "" || a.service.options.playerStrict && clientIP == "" {
		http.NotFound(w, r)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "invalid content type", http.StatusBadRequest)
		return
	}
	var request *struct {
		ReadToken     json.RawMessage `json:"read_token"`
		CorrelationID json.RawMessage `json:"correlation_id"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || request == nil || decoder.Decode(new(any)) != io.EOF || (request.ReadToken == nil) != (request.CorrelationID == nil) {
		http.Error(w, "invalid request", 400)
		return
	}
	var token, correlation string
	if request.ReadToken != nil {
		if len(request.ReadToken) < 2 || request.ReadToken[0] != '"' || len(request.CorrelationID) < 2 || request.CorrelationID[0] != '"' || json.Unmarshal(request.ReadToken, &token) != nil || json.Unmarshal(request.CorrelationID, &correlation) != nil || (token == "") != (correlation == "") {
			http.Error(w, "invalid credentials", 400)
			return
		}
	}
	if a.udpEcho == nil {
		launcherUDPStatus(w, 200, "server_disabled")
		return
	}
	ip, err := netip.ParseAddr(clientIP)
	if err != nil {
		http.Error(w, "invalid source", 400)
		return
	}
	now := time.Now()
	identity := a.service.launcherUDPIdentity(token, correlation, now)
	grant, reason := a.udpEcho.issue(ip.Unmap(), identity, a.service.partyUDPRelayEffectiveMode() == partyUDPRelayModeRemote, now)
	if reason != "" {
		status := http.StatusTooManyRequests
		if reason == "busy" {
			status = http.StatusServiceUnavailable
		}
		launcherUDPStatus(w, status, reason)
		return
	}
	_ = json.NewEncoder(w).Encode(grant)
}

// Invalid explicit values fail startup; they never silently enable a fallback.
func launcherUDPEchoPortFromEnv() int {
	raw := strings.TrimSpace(os.Getenv(launcherUDPEchoPortEnv))
	if raw == "" {
		return 0
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return -1
	}
	return value
}

func (s *Service) validateLauncherUDPEchoPort() error {
	p := s.options.diagUDPEchoPort
	if p == 0 {
		return nil
	}
	if p < 1024 || p > 65535 {
		return errors.New("diagnostic UDP port must be 0 or 1024..65535")
	}
	reserved := []int{7001, 17002, 18111, 3306, s.options.initialUDPPort1, s.options.initialUDPPort2}
	reserved = append(reserved, s.options.partyUDPRelayProbePorts...)
	reserved = append(reserved, s.gameListenPorts(s.currentCatalog())...)
	for _, address := range append([]string{s.options.channelListen, s.options.accountAPIListen}, s.options.diagUDPReservedAddresses...) {
		_, port, err := net.SplitHostPort(address)
		if err == nil {
			n, _ := strconv.Atoi(port)
			reserved = append(reserved, n)
		}
	}
	for _, port := range reserved {
		if p == port {
			return errors.New("diagnostic UDP port overlaps a reserved listener")
		}
	}
	start, count := s.options.partyUDPRelayPortStart, s.options.partyUDPRelayPortCount
	if start == 0 {
		start = 30000
	}
	if count == 0 {
		count = 64
	}
	if p >= start && p < start+count {
		return errors.New("diagnostic UDP port overlaps relay range")
	}
	if strings.TrimSpace(s.options.accountAPIListen) == "" {
		return errors.New("diagnostic UDP requires the account API")
	}
	return nil
}
