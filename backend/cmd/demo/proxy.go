package main

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
)

func localProxy(addr string, ui http.Handler) (*httputil.ReverseProxy, http.Handler) {
	const header = "X-Demo-Internal"
	secret := rand.Text()
	target := &url.URL{Scheme: "http", Host: addr}
	guarded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr || subtle.ConstantTimeCompare([]byte(r.Header.Get(header)), []byte(secret)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		r.Header.Del(header)
		ui.ServeHTTP(w, r)
	})
	proxy := &httputil.ReverseProxy{
		Transport: &http.Transport{ResponseHeaderTimeout: 15 * time.Second, IdleConnTimeout: 30 * time.Second},
		ErrorLog:  log.New(io.Discard, "", 0),
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			p.Out.Header = make(http.Header)
			for _, key := range []string{"Authorization", "Content-Type"} {
				if v := p.In.Header.Get(key); v != "" {
					p.Out.Header.Set(key, v)
				}
			}
			p.Out.Trailer = nil
			p.Out.Header.Set(header, secret)
		},
		ModifyResponse: func(resp *http.Response) error {
			for key := range resp.Header {
				if strings.HasPrefix(key, "Access-Control-") {
					resp.Header.Del(key)
				}
			}
			return nil
		},
	}
	return proxy, guarded
}

// Match Vite's raw UI path before URL decoding or path cleaning.
var uiPath = regexp.MustCompile(`^/api/v1/[a-zA-Z0-9-]+(/[a-zA-Z0-9-]+)*$`)

func frontend(host string, store *sqlite.Store, proxy http.Handler, files map[string][]byte) http.Handler {
	canonical := strings.TrimSuffix(host, ":443")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		origins := r.Header.Values("Origin")
		if (r.Host != canonical && r.Host != host) || len(origins) > 1 ||
			(len(origins) == 1 && origins[0] != "https://"+canonical && origins[0] != "https://"+host) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		path, _, _ := strings.Cut(r.RequestURI, "?")
		if path != r.URL.Path || r.URL.IsAbs() {
			http.NotFound(w, r)
			return
		}
		if uiPath.MatchString(path) {
			proxy.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet && r.RequestURI == "/healthz" {
			if _, err := store.DatasetID(r.Context()); err != nil {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		if path == "/" || path == "/login" || path == "/login/" {
			path = "/index.html"
		}
		data, ok := files[path]
		if !ok || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		if strings.HasPrefix(path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		if path == "/manifest.webmanifest" {
			w.Header().Set("Content-Type", "application/manifest+json")
		}
		http.ServeContent(w, r, path, time.Time{}, bytes.NewReader(data))
	})
}
