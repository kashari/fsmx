package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fsmx/app"
)

//go:embed web/index.html
var page []byte

// The interface fonts (SIL Open Font License, see web/fonts): the page looks the same on
// every system, and graph boxes are sized for these exact glyph widths.
//
//go:embed web/fonts
var fonts embed.FS

type server struct {
	paths []string // files or folders given on the command line
	store *app.Store

	mu    sync.Mutex
	files map[string]stat // what was last read from disk, to notice changes
}
type stat struct {
	mod  time.Time
	size int64
}

func newServer(paths []string) *server {
	return &server{paths: paths, store: app.New(), files: map[string]stat{}}
}

// scan rereads files that changed. A broken save keeps the last good version and reports the error.
func (s *server) scan() {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := map[string]bool{}
	visit := func(p string, explicit bool) {
		st, err := os.Stat(p)
		if err != nil {
			return
		}
		seen[p] = true
		old, had := s.files[p]
		if had && old.mod.Equal(st.ModTime()) && old.size == st.Size() {
			return
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return
		}
		s.store.Load(p, b, explicit)
		s.files[p] = stat{st.ModTime(), st.Size()}
	}
	for _, p := range s.paths {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if !st.IsDir() {
			visit(p, true)
			continue
		}
		filepath.WalkDir(p, func(f string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				switch d.Name() {
				case ".git", "node_modules", "target", "build":
					return filepath.SkipDir
				}
				return nil
			}
			if strings.EqualFold(filepath.Ext(f), ".json") {
				visit(f, false)
			}
			return nil
		})
	}
	for p := range s.files {
		if !seen[p] {
			delete(s.files, p)
			s.store.Forget(p)
		}
	}
}

func fail(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// lan is the private subnet fsmx may also listen and answer on.
var lan = netip.MustParsePrefix("192.168.0.0/16")

// local reports whether host is loopback or an IP literal in 192.168.0.0/16.
// Hostnames other than localhost are refused, which keeps DNS rebinding out.
func local(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsLoopback() || lan.Contains(ip)
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("GET /fonts/{name}", func(w http.ResponseWriter, r *http.Request) {
		b, err := fonts.ReadFile("web/fonts/" + r.PathValue("name"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.PathValue("name"), ".woff2") {
			w.Header().Set("Content-Type", "font/woff2")
			w.Header().Set("Cache-Control", "max-age=86400")
		} else {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		}
		w.Write(b)
	})
	// Every /api route is answered by app.Store, the same code the WebAssembly build runs.
	mux.HandleFunc("/api/{route}", func(w http.ResponseWriter, r *http.Request) {
		route := r.PathValue("route")
		if route == "machines" {
			s.scan()
		}
		var body []byte
		if r.Method == http.MethodPost {
			b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<20))
			if err != nil {
				fail(w, 413, err)
				return
			}
			body = b
		}
		code, out := s.store.Handle(r.Method, route, r.URL.Query(), body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		w.Write(out)
	})
	// Only pages served by fsmx itself (loopback or 192.168.x.x) may talk to it: this blocks
	// DNS rebinding and requests sent by other websites.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !local(r.Host) {
			fail(w, 403, fmt.Errorf("fsmx only answers on localhost or a 192.168.x.x address"))
			return
		}
		if o := r.Header.Get("Origin"); o != "" {
			if u, err := url.Parse(o); err != nil || u.Host != r.Host {
				fail(w, 403, fmt.Errorf("cross-site request refused"))
				return
			}
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}
