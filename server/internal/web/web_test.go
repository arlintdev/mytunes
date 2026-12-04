package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	New().Register(mux)
	mux.Handle("/", http.NotFoundHandler())
	return mux
}

func get(t *testing.T, mux http.Handler, path string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestPagesAreServedWithAStrictPolicy(t *testing.T) {
	mux := newMux()
	for _, tc := range []struct{ path, want string }{
		{"/", "Get the apps"},
		{"/app/", "Sign in to myTunes"},
	} {
		rec := get(t, mux, tc.path)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status %d", tc.path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("GET %s: Content-Type %q", tc.path, ct)
		}
		if !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("GET %s: body lacks %q", tc.path, tc.want)
		}
		csp := rec.Header().Get("Content-Security-Policy")
		for _, must := range []string{"script-src 'self'", "frame-ancestors 'none'", "object-src 'none'"} {
			if !strings.Contains(csp, must) {
				t.Errorf("GET %s: CSP %q lacks %q", tc.path, csp, must)
			}
		}
		if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
			t.Errorf("GET %s: CSP allows inline or eval: %q", tc.path, csp)
		}
		if rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("GET %s: missing X-Frame-Options", tc.path)
		}
	}
}

func TestAppWithoutSlashRedirects(t *testing.T) {
	rec := get(t, newMux(), "/app")
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/app/" {
		t.Fatalf("GET /app: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestAssetsHaveTypesAndRevalidate(t *testing.T) {
	mux := newMux()
	for path, ct := range map[string]string{
		"/assets/app.js":        "text/javascript",
		"/assets/home.js":       "text/javascript",
		"/assets/app.css":       "text/css",
		"/assets/base.css":      "text/css",
		"/assets/icon-64.png":   "image/png",
		"/favicon.ico":          "image/png",
		"/apple-touch-icon.png": "image/png",
	} {
		rec := get(t, mux, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status %d", path, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, ct) {
			t.Errorf("GET %s: Content-Type %q, want %q", path, got, ct)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET %s: missing nosniff", path)
		}
		etag := rec.Header().Get("ETag")
		if etag == "" {
			t.Fatalf("GET %s: no ETag", path)
		}
		again := get(t, mux, path, "If-None-Match", etag)
		if again.Code != http.StatusNotModified {
			t.Errorf("GET %s with its ETag: status %d, want 304", path, again.Code)
		}
	}
}

func TestOnlyKnownFilesAreServed(t *testing.T) {
	mux := newMux()
	for _, path := range []string{
		"/assets/nope.js",
		"/assets/../web.go",
		"/assets/",
		"/index.html",
		"/app.html",
		"/app/anything",
		"/static/app.html",
	} {
		if rec := get(t, mux, path); rec.Code == http.StatusOK {
			t.Errorf("GET %s: served something", path)
		}
	}
}
