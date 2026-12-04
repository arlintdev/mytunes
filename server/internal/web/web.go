// Package web serves the server's own pages: the home page at /, where people
// download the apps and learn how to point them at this server, and the web
// player at /app/.
//
// Both are static files compiled into the binary with go:embed, so the image
// stays a single static binary with nothing to install beside it. They are
// plain HTML, CSS and JavaScript modules with no build step: the Docker build
// stays Go-only, and what is in the repository is exactly what is served.
//
// The web player is an ordinary client of the JSON API (docs/API.md), served
// from the same origin so it needs no CORS and can use the Bearer token on
// every request. It knows nothing the native apps don't.
package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed static
var staticFS embed.FS

// file is one embedded file, read once at start-up.
type file struct {
	body        []byte
	etag        string
	contentType string
}

// Site serves the embedded pages.
type Site struct {
	files map[string]file
}

// New reads every embedded file and computes its ETag. Embedded files carry
// no modification time, so the ETag is what lets a browser revalidate cheaply
// and pick up new JavaScript the moment the server is upgraded.
func New() *Site {
	s := &Site{files: map[string]file{}}
	err := fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := staticFS.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		ct := mime.TypeByExtension(path.Ext(p))
		if ct == "" {
			ct = http.DetectContentType(body)
		}
		s.files[strings.TrimPrefix(p, "static/")] = file{
			body:        body,
			etag:        `"` + hex.EncodeToString(sum[:8]) + `"`,
			contentType: ct,
		}
		return nil
	})
	if err != nil {
		// The files are compiled in; failing to read one is a build defect.
		panic("web: reading embedded files: " + err.Error())
	}
	return s
}

// Register adds the site's routes to mux. They are all GET (and so HEAD), and
// none of them overlaps the API, /healthz, /mcp, /oauth or /.well-known.
func (s *Site) Register(mux *http.ServeMux) {
	mux.Handle("GET /{$}", s.serve("index.html"))
	mux.Handle("GET /app", http.RedirectHandler("/app/", http.StatusMovedPermanently))
	mux.Handle("GET /app/{$}", s.serve("app.html"))
	mux.Handle("GET /favicon.ico", s.serve("assets/icon-64.png"))
	mux.Handle("GET /apple-touch-icon.png", s.serve("assets/icon-180.png"))
	mux.Handle("GET /assets/{name}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.serveFile(w, r, "assets/"+r.PathValue("name"))
	}))
}

func (s *Site) serve(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.serveFile(w, r, name)
	})
}

// csp allows only this origin's own scripts and styles. The exceptions are
// narrow: images from anywhere over HTTPS, because search results carry the
// provider's own artwork URLs; blob: and data: for the generated placeholder
// covers; and api.github.com, which the home page asks for the newest release
// so its download buttons point at real files.
const csp = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self'; " +
	"img-src 'self' https: data: blob:; " +
	"media-src 'self' blob:; " +
	"connect-src 'self' https://api.github.com; " +
	"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

func (s *Site) serveFile(w http.ResponseWriter, r *http.Request, name string) {
	f, ok := s.files[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.contentType)
	h.Set("ETag", f.etag)
	// Revalidate every time: an upgrade must reach the browser at once, and a
	// 304 against the ETag costs next to nothing.
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	if strings.HasSuffix(name, ".html") {
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Frame-Options", "DENY")
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(f.body))
}
