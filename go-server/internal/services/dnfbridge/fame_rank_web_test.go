package dnfbridge

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	dnffame "longheng.io/server/internal/modules/dnf/fame"
	repo "longheng.io/server/internal/modules/dnf/repository"
	"longheng.io/server/internal/modules/dnf/repository/memory"
)

func TestFameRankWebOpcodeAndHTTPAPI(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	g := memory.NewMemoryGroup()
	signer, err := dnffame.NewTokenSigner("fame-test-secret-key-32bytes-0001", 2*time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	s := &Service{
		options: options{
			serverIP:         "203.0.113.10",
			accountAPIListen: ":17002",
		},
		repositoryProvider: func() (repo.Group, bool) { return g, true },
		fameRules:          dnffame.Rules{ExcludedAccountIDs: []string{"dnf:99001", "dnf:99002"}}.Normalize(),
		fameRulesLoaded:    true,
		fameWebSigner:      signer,
	}

	// Seed two normal characters plus one character belonging to excluded account 123 (dnf:99001).
	for _, tc := range []struct {
		id, acc, name, job string
		lv                 int
		reinforce          byte
	}{
		{"101", "acc101", "剑神大佬", "0", 90, 12},
		{"102", "acc102", "红眼新秀", "0", 85, 5},
		{"103", "dnf:99001", "测试超管", "0", 90, 31},
		{"104", "dnf:99002", "测试排除2", "0", 90, 31},
	} {
		if err := g.Character.Save(ctx, repo.CharacterRecord{
			CharacterID: tc.id,
			AccountID:   tc.acc,
			Name:        tc.name,
			Job:         tc.job,
			Level:       tc.lv,
		}); err != nil {
			t.Fatal(err)
		}
		raw := make([]byte, currentItemListEntryWireSize)
		raw[0x0A] = tc.reinforce
		if err := g.Equipment.Save(ctx, repo.EquipmentRecord{
			CharacterID: tc.id,
			Entries: map[string]repo.EquipmentEntry{
				"12": {SlotIndex: 12, ItemID: 10012, RawEntry: raw, Extra: map[string]string{"current_exe_equipment_type": "12"}},
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Excluded account must also be skipped by real-time record and single-character refresh paths.
	now := time.Now()
	s.recordFameLeaderboardEntry(ctx, "103", dnffame.Breakdown{Total: 99999, Core: 99999}, now)
	s.refreshSingleCharacterFame(ctx, "103", now)
	s.recordFameLeaderboardEntry(ctx, "104", dnffame.Breakdown{Total: 99998, Core: 99998}, now)
	s.refreshSingleCharacterFame(ctx, "104", now)

	// 1. Verify 0x7F05 "FMRK" opcode replies with fixed16 payload "INVR" + /fame-rank?t=<token>
	conn := &bufferConn{}
	sess := &gameSession{
		ctx:                 ctx,
		conn:                conn,
		connID:              "fame-rank-test",
		accountID:           "acc101",
		accountFromToken:    true,
		selectedCharacterID: 101,
		characterGeneration: 1,
	}
	s.gameSessions = map[uint16]*gameSession{101: sess}
	if err := s.startGameSessionEvents(ctx, sess); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		stopCtx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = s.stopGameSessionEvents(stopCtx, sess)
	})

	if err := fameRankWebGameplayModule().UpperHandlers[fameWebOpcode](s, sess, gameplayRequest{Classification: 1, Body: []byte("FMRK")}); err != nil {
		t.Fatal(err)
	}
	pkt, rest := splitGameServerUpperPacket(t, conn.write.Bytes())
	if pkt.Header.MsgID != fameWebOpcode || len(rest) != 0 {
		t.Fatalf("unexpected opcode response: msg=0x%x rest=%d", pkt.Header.MsgID, len(rest))
	}
	// sendGameUpperFixed16Transport uses a 16-byte header (3 extra zero bytes after 13-byte standard upper header)
	if len(pkt.Body) < 9 || string(pkt.Body[3:7]) != "INVR" {
		t.Fatalf("expected fixed16 INVR prefix, got %q", pkt.Body)
	}
	payload := pkt.Body[3:]
	urlLen := int(binary.LittleEndian.Uint16(payload[4:6]))
	gotURL := string(payload[6:])
	if urlLen != len(gotURL) || !strings.HasPrefix(gotURL, "http://203.0.113.10:17002/fame-rank?t=") {
		t.Fatalf("unexpected fame-rank URL: %q", gotURL)
	}
	token := strings.TrimPrefix(gotURL, "http://203.0.113.10:17002/fame-rank?t=")

	// 2. Verify HTTP routes (/fame-rank, /fame-rank/badge/6.png, /api/fame/leaderboard)
	api := &accountAPIServer{service: s}
	mux := http.NewServeMux()
	api.registerFameRankRoutes(mux)

	// HTML page
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/fame-rank", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "冒险家名望") {
		t.Fatalf("unexpected /fame-rank response: status=%d len=%d", rec.Code, rec.Body.Len())
	}

	// Badge PNG
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/fame-rank/badge/6.png", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Body.Len() < 100 {
		t.Fatalf("unexpected badge 6 response: status=%d ct=%s len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}

	// Leaderboard JSON API (must contain only 101 and 102; 103 from dnf:99001 is excluded)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/fame/leaderboard?t="+token+"&page=1&size=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected api status: %d body=%s", rec.Code, rec.Body.String())
	}
	var resp fameRankAPIResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK || resp.Data == nil || resp.Data.TotalPlayers != 2 || len(resp.Data.Items) != 2 {
		t.Fatalf("unexpected leaderboard data (excluded account dnf:99001 must not appear): %+v", resp)
	}
	if resp.Data.Items[0].CharacterID != "101" || resp.Data.Items[0].Rank != 1 {
		t.Fatalf("expected 101 to rank #1, got %+v", resp.Data.Items[0])
	}
	if resp.Data.Self == nil || resp.Data.Self.CharacterID != "101" || resp.Data.Self.Rank != 1 {
		t.Fatalf("expected self=101 #1, got %+v", resp.Data.Self)
	}
	if resp.Data.RankNames[6] != "武炼" || resp.Data.RankNames[5] != "英杰" || resp.Data.RankNames[0] != "探索" {
		t.Fatalf("unexpected classic rank names: %v", resp.Data.RankNames)
	}
	if len(resp.Data.Professions) == 0 {
		t.Fatalf("expected professions list populated, got empty")
	}

	// Even when the excluded account opens the leaderboard with its own signed token, it must not be upserted.
	excludedTok, err := signer.Sign("dnf:99001", "103", "测试超管", now)
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/fame/leaderboard?t="+excludedTok+"&page=1&size=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("excluded self query failed: %d", rec.Code)
	}
	var respExcl fameRankAPIResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &respExcl); err != nil {
		t.Fatal(err)
	}
	if !respExcl.OK || respExcl.Data == nil || respExcl.Data.TotalPlayers != 2 || respExcl.Data.Self != nil {
		t.Fatalf("excluded account 103 should remain absent even when querying with self token: %+v", respExcl.Data)
	}
	excludedTok2, err := signer.Sign("dnf:99002", "104", "测试排除2", now)
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/fame/leaderboard?t="+excludedTok2+"&page=1&size=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("excluded self query (dnf:99002) failed: %d", rec.Code)
	}
	var respExcl2 fameRankAPIResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &respExcl2); err != nil {
		t.Fatal(err)
	}
	if !respExcl2.OK || respExcl2.Data == nil || respExcl2.Data.TotalPlayers != 2 || respExcl2.Data.Self != nil {
		t.Fatalf("excluded account 104 (dnf:99002) should remain absent even when querying with self token: %+v", respExcl2.Data)
	}

	// Verify Chinese character name search (?q=红眼) + profession dropdown filter (?prof=...)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/fame/leaderboard?q=%E7%BA%A2%E7%9C%BC&page=1&size=10", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("search api failed: %d", rec.Code)
	}
	var respSearch fameRankAPIResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &respSearch); err != nil {
		t.Fatal(err)
	}
	if !respSearch.OK || respSearch.Data == nil || respSearch.Data.FilteredPlayers != 1 || respSearch.Data.Items[0].CharacterID != "102" {
		t.Fatalf("expected character name search '红眼' to match 102, got %+v", respSearch.Data)
	}
}
func TestFameRankWebPublicListenerIsolationAndBaseURL(t *testing.T) {
	s := &Service{
		options: options{
			serverIP:            "203.0.113.10",
			accountAPIListen:    "198.51.100.10:17002",
			webviewPublicListen: "198.51.100.10:10509",
		},
	}
	if got := s.fameWebBaseURL(); got != "http://203.0.113.10:10509" {
		t.Fatalf("expected webviewPublicListen base URL, got %q", got)
	}
	s.options.fameWebBaseURL = "http://203.0.113.10:10509/"
	if got := s.fameWebBaseURL(); got != "http://203.0.113.10:10509" {
		t.Fatalf("expected explicit fameWebBaseURL trimmed, got %q", got)
	}
	s.options.fameWebBaseURL = ""
	s.options.webviewPublicListen = ""
	if got := s.fameWebBaseURL(); got != "http://203.0.113.10:17002" {
		t.Fatalf("expected fallback accountAPIListen base URL, got %q", got)
	}

	api := &accountAPIServer{service: s}
	h := api.webviewPublicHandler()

	// Allowed WebView routes must be served with nosniff header.
	for _, path := range []string{"/fame-rank", "/fame-rank/badge/0.png", "/api/fame/leaderboard"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code == http.StatusNotFound {
			t.Fatalf("expected allowed webview path %s to be routed, got 404", path)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("expected nosniff header on %s", path)
		}
	}

	// Sensitive account/admin/patch/status routes MUST strictly 404 on the public WebView listener.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/status"},
		{http.MethodGet, "/api/unrelated-event"},
		{http.MethodPost, "/fame-rank/unknown"},
		{http.MethodPost, "/api/account/login"},
		{http.MethodPost, "/api/account/register"},
		{http.MethodPost, "/api/account/password"},
		{http.MethodPost, "/api/account/binding-code"},
		{http.MethodPost, "/api/player/admin"},
		{http.MethodPost, "/api/game/admin"},
		{http.MethodGet, "/api/patch/manifest.json"},
		{http.MethodGet, "/patch/manifest.json"},
		{http.MethodPost, "/api/diagnostics/context"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected sensitive route %s %s to return 404 on webview listener, got %d", tc.method, tc.path, rec.Code)
		}
	}
}

func TestFameWebProtocolBoundsAndUnknownRequests(t *testing.T) {
	for _, n := range []int{0, 1, 480, 481} {
		body, err := encodeFameWebReply(strings.Repeat("x", n))
		if n == 0 || n > 480 {
			if err == nil {
				t.Fatal("invalid URL length accepted")
			}
			continue
		}
		if err != nil || string(body[:4]) != "INVR" || int(binary.LittleEndian.Uint16(body[4:6])) != n || len(body) != n+6 {
			t.Fatal("invalid INVR encoding")
		}
	}
	module := fameRankWebGameplayModule()
	for _, req := range []gameplayRequest{{Classification: 0, Body: []byte("FMRK")}, {Classification: 1, Body: []byte("FMR")}, {Classification: 1, Body: []byte("FMRKx")}, {Classification: 1, Body: []byte("NONE")}} {
		if err := module.UpperHandlers[fameWebOpcode](nil, nil, req); err != nil {
			t.Fatal(err)
		}
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		for _, path := range []string{"/fame-rank", "/fame-rank/badge/0.png", "/api/fame/leaderboard"} {
			rec := httptest.NewRecorder()
			(&accountAPIServer{}).webviewPublicHandler().ServeHTTP(rec, httptest.NewRequest(method, path, nil))
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s %s: %d", method, path, rec.Code)
			}
		}
	}
}
