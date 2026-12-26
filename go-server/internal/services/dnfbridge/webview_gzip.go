package dnfbridge

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

var webviewGzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
	compressing bool
}

func shouldGzipContentType(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = strings.TrimSpace(ct[:semi])
	}
	switch ct {
	case "text/html", "application/json", "text/css", "application/javascript", "text/javascript", "text/plain", "image/svg+xml":
		return true
	default:
		return false
	}
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	h := g.Header()
	if code != http.StatusNoContent && code != http.StatusNotModified &&
		h.Get("Content-Encoding") == "" && shouldGzipContentType(h.Get("Content-Type")) {
		h.Del("Content-Length")
		h.Set("Content-Encoding", "gzip")
		h.Add("Vary", "Accept-Encoding")
		gz := webviewGzipWriterPool.Get().(*gzip.Writer)
		gz.Reset(g.ResponseWriter)
		g.gz = gz
		g.compressing = true
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		if g.Header().Get("Content-Type") == "" {
			g.Header().Set("Content-Type", http.DetectContentType(p))
		}
		g.WriteHeader(http.StatusOK)
	}
	if g.compressing && g.gz != nil {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipResponseWriter) Flush() {
	if g.compressing && g.gz != nil {
		_ = g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) close() {
	if g.gz != nil {
		_ = g.gz.Close()
		g.gz.Reset(io.Discard)
		webviewGzipWriterPool.Put(g.gz)
		g.gz = nil
	}
}

// withWebviewGzip wraps in-game WebView routes with fast gzip compression for
// HTML/JSON/text responses when the client advertises Accept-Encoding: gzip.
// Already-compressed binary assets (JPEG/PNG/OGG/WAV) pass through untouched.
func withWebviewGzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead || !strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer gw.close()
		next.ServeHTTP(gw, r)
	})
}

// isWebviewGzipPath reports whether path belongs to an in-game WebView page or
// its JSON API. Account/admin endpoints (/api/account/*, /api/game/admin,
// /api/player/admin, etc.) must stay uncompressed so upstream HTTP clients
// parsing raw JSON response bodies are unaffected.
func isWebviewGzipPath(path string) bool {
	for _, prefix := range []string{
		"/fame-rank",
		"/api/fame/",
	} {
		if path == prefix || strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// withWebviewPathsGzip applies gzip compression only to in-game WebView paths
// on the shared account API server, leaving /api/account/* and admin endpoints
// uncompressed.
func withWebviewPathsGzip(next http.Handler) http.Handler {
	gzipped := withWebviewGzip(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isWebviewGzipPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		gzipped.ServeHTTP(w, r)
	})
}
