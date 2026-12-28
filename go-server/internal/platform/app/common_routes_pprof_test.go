package app

import (
	"io"
	"longheng.io/server/internal/platform/config"
	"longheng.io/server/internal/platform/httpx"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func pprofTestRoutes(enabled bool) *http.ServeMux {
	cfg := config.ServiceConfig{}
	cfg.Admin.Token = "test-token"
	cfg.Debug.PprofEnabled = enabled
	mux := http.NewServeMux()
	registerCommonRoutes(commonRouteContext{Mux: mux, ConfigProvider: func() config.ServiceConfig { return cfg }})
	return mux
}
func TestCommonRoutesPprofOptInAndAuthentication(t *testing.T) {
	for _, tc := range []struct {
		env          string
		cfg, enabled bool
	}{{"", false, false}, {"false", false, false}, {"1", false, true}, {" true ", false, true}, {"", true, true}} {
		t.Setenv("DNFBRIDGE_DEBUG_PPROF", tc.env)
		mux := pprofTestRoutes(tc.cfg)
		for _, path := range []string{"/debug/pprof/", "/debug/pprof/heap", "/debug/pprof/profile", "/debug/pprof/trace"} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			want := 404
			if tc.enabled {
				want = 401
			}
			if w.Code != want {
				t.Fatalf("%s %d want %d", path, w.Code, want)
			}
		}
		if tc.enabled {
			req := httptest.NewRequest("GET", "/debug/pprof/", nil)
			req.Header.Set(httpx.AdminTokenHeader, "test-token")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != 200 {
				t.Fatal(w.Code)
			}
		}
	}
}

type pprofDeadlineWriter struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *pprofDeadlineWriter) SetWriteDeadline(d time.Time) error { w.deadline = d; return nil }
func TestPprofSamplingDeadlineAfterAdminOnly(t *testing.T) {
	cfg := config.ServiceConfig{}
	cfg.Admin.Token = "test-token"
	guard := newAdminSecurity(func() config.ServiceConfig { return cfg }, nil, nil, nil)
	called := false
	h := guard.wrap("platform-pprof", pprofSamplingDeadline(func(w http.ResponseWriter, r *http.Request) { called = true; w.WriteHeader(204) }))
	w := &pprofDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	req := httptest.NewRequest("GET", "/debug/pprof/profile", nil)
	h(w, req)
	if w.Code != 401 || called || !w.deadline.IsZero() {
		t.Fatal("deadline changed before authentication")
	}
	req.Header.Set(httpx.AdminTokenHeader, "test-token")
	w = &pprofDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	h(w, req)
	if w.Code != 204 || !called || time.Until(w.deadline) < 89*time.Second {
		t.Fatal("authenticated wrapper cannot reach writer deadline")
	}
	w = &pprofDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	guard.wrap("platform", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })(w, req)
	if !w.deadline.IsZero() {
		t.Fatal("ordinary route timeout changed")
	}
}
func TestPprofSamplingRealHTTPWriteTimeout(t *testing.T) {
	t.Setenv("DNFBRIDGE_DEBUG_PPROF", "")
	server := httptest.NewUnstartedServer(pprofTestRoutes(true))
	server.Config.WriteTimeout = 25 * time.Millisecond
	server.Start()
	defer server.Close()
	for _, path := range []string{"/debug/pprof/profile?seconds=1", "/debug/pprof/trace?seconds=0.1"} {
		req, _ := http.NewRequest("GET", server.URL+path, nil)
		req.Header.Set(httpx.AdminTokenHeader, "test-token")
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || len(body) == 0 {
			t.Fatal(path, resp.StatusCode, len(body), err)
		}
	}
}

func TestPprofHeapAllocGuardAllowsOnlyOneConcurrentProfile(t *testing.T) {
	guard := &pprofConcurrencyGuard{}
	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce sync.Once
	h := guard.wrap(func(w http.ResponseWriter, _ *http.Request) {
		startedOnce.Do(func() { close(started) })
		<-release
		w.WriteHeader(http.StatusOK)
	})
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(http.MethodGet, "/debug/pprof/heap", nil))
		firstDone <- w
	}()
	<-started
	second := httptest.NewRecorder()
	h(second, httptest.NewRequest(http.MethodGet, "/debug/pprof/allocs", nil))
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second profile status=%d, want %d", second.Code, http.StatusTooManyRequests)
	}
	close(release)
	if first := <-firstDone; first.Code != http.StatusOK {
		t.Fatalf("first profile status=%d", first.Code)
	}
	third := httptest.NewRecorder()
	h(third, httptest.NewRequest(http.MethodGet, "/debug/pprof/heap", nil))
	if third.Code != http.StatusOK {
		t.Fatalf("profile after release status=%d", third.Code)
	}
}
