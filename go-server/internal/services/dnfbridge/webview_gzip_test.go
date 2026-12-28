package dnfbridge

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWithWebviewPathsGzipCompressesOnlyWebviewRoutes(t *testing.T) {
	payload := strings.Repeat(`{"ok":true,"name":"fame-entry"}`, 32)
	mux := http.NewServeMux()
	mux.HandleFunc("/fame-rank", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html>"+payload+"</html>")
	})
	mux.HandleFunc("/api/fame/leaderboard", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = io.WriteString(w, payload)
	})
	mux.HandleFunc("/api/account/login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = io.WriteString(w, `{"ok":true,"token":"raw"}`)
	})

	handler := withWebviewPathsGzip(mux)

	for _, path := range []string{"/fame-rank", "/api/fame/leaderboard"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("%s: Content-Encoding = %q, want gzip", path, rr.Header().Get("Content-Encoding"))
		}
		gr, err := gzip.NewReader(rr.Body)
		if err != nil {
			t.Fatalf("%s: gzip.NewReader: %v", path, err)
		}
		raw, err := io.ReadAll(gr)
		_ = gr.Close()
		if err != nil || !strings.Contains(string(raw), "fame-entry") {
			t.Fatalf("%s: gunzip mismatch err=%v len=%d", path, err, len(raw))
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/account/login", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if enc := rr.Header().Get("Content-Encoding"); enc != "" {
		t.Fatalf("/api/account/login must never be gzipped, got Content-Encoding=%q", enc)
	}
	if !strings.Contains(rr.Body.String(), `"token":"raw"`) {
		t.Fatalf("/api/account/login body = %q", rr.Body.String())
	}
}
