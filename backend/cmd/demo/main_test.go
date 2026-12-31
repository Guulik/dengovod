//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) (string, string, *http.Client) {
	t.Helper()
	for _, name := range []string{"DATABASE_PATH", "ASSISTANT_ADDR", "HTTP_ADDR", "ASSISTANT_CREDENTIALS_PATH"} {
		t.Setenv(name, "")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	dir, dist := filepath.Join(root, "private"), filepath.Join(root, "dist")
	must(t, os.Mkdir(dir, 0700))
	must(t, os.MkdirAll(filepath.Join(dist, "assets"), 0700))
	t.Setenv("DEMO_DIR", dir)
	t.Setenv("DEMO_DIST", dist)
	t.Setenv("DEMO_HTTPS_ADDR", "127.0.0.1:0")
	for _, name := range []string{"index.html", "manifest.webmanifest", "sw.js", "pwa-runtime.js", "theme-init.js", "workbox-a1.js", "assets/index-01234567.js", "assets/index-01234567.css"} {
		must(t, os.WriteFile(filepath.Join(dist, name), []byte(name), 0600))
	}
	must(t, os.WriteFile(filepath.Join(dir, ".dengovod-demo"), []byte("dengovod-demo-v1\n"), 0600))
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	must(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	must(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	must(t, os.WriteFile(filepath.Join(dir, "localhost.pem"), certPEM, 0600))
	must(t, os.WriteFile(filepath.Join(dir, "localhost-key.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0600))
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certPEM)
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
	t.Cleanup(transport.CloseIdleConnections)
	return dir, dist, &http.Client{Transport: transport, Timeout: 5 * time.Second}
}

type output chan string

func (o output) Write(data []byte) (int, error) {
	o <- string(data)
	return len(data), nil
}

func launch(t *testing.T) (string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	ready, done := make(output, 2), make(chan error, 1)
	go func() { done <- run(ctx, ready) }()
	select {
	case err := <-done:
		cancel()
		t.Fatalf("early exit: %v", err)
	case line := <-ready:
		stopped := false
		stop := func() {
			if stopped {
				return
			}
			stopped = true
			cancel()
			must(t, <-done)
			if len(ready) != 0 {
				t.Fatal("unexpected output after startup")
			}
		}
		t.Cleanup(stop)
		if !regexp.MustCompile(`^https://127\.0\.0\.1:[1-9][0-9]*\n$`).MatchString(line) {
			t.Fatal("unexpected startup output")
		}
		return strings.TrimSpace(line), stop
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("startup timed out")
	}
	return "", nil
}

func TestLoopbackDemo(t *testing.T) {
	dir, _, client := fixture(t)
	must(t, run(t.Context(), io.Discard, "init-db"))
	base, stop := launch(t)
	var token string
	request := func(path, body string, status int) ([]byte, http.Header) {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
		must(t, err)
		req.Header.Set("Origin", base)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		must(t, err)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		must(t, err)
		if resp.StatusCode != status || resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("%s status %d or permissive CORS", path, resp.StatusCode)
		}
		if strings.HasPrefix(path, "/api/") && resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable API response")
		}
		return data, resp.Header
	}
	data, _ := request("/healthz", "", 200)
	if len(data) != 0 {
		t.Fatal("health response disclosed data")
	}
	for _, path := range []string{"/", "/login", "/login/", "/index.html"} {
		data, h := request(path, "", 200)
		if string(data) != "index.html" || h.Get("Cache-Control") != "no-cache" {
			t.Fatalf("invalid SPA fallback: %s", path)
		}
	}
	for path, mime := range map[string]string{"/sw.js": "javascript", "/pwa-runtime.js": "javascript", "/theme-init.js": "javascript", "/manifest.webmanifest": "application/manifest+json", "/assets/index-01234567.css": "text/css"} {
		_, h := request(path, "", 200)
		if !strings.Contains(h.Get("Content-Type"), mime) || strings.Contains(h.Get("Cache-Control"), "immutable") != strings.HasPrefix(path, "/assets/") {
			t.Fatalf("bad resource headers: %s", path)
		}
	}
	for _, path := range []string{"/missing.js", "/demo.db", "/localhost-key.pem", "/healthz?x=1", "/api/integration/v1/snapshot", "/api/v10/settings", "/api/v1/%2e%2e/integration/v1/snapshot", "/api/v1/%73ettings", "/api/v1//settings"} {
		request(path, "", 404)
	}
	request("/api/v1/settings", "", 401)
	data, _ = request("/api/v1/auth/login", `{"login":"synthetic"}`, 200)
	var login struct{ Token string }
	must(t, json.Unmarshal(data, &login))
	if login.Token == "" {
		t.Fatal("login failed")
	}
	token = login.Token
	request("/api/v1/balance/anchor", `{"amount":{"amount":4200,"currency":"RUB"}}`, 201)
	request("/api/v1/calendar?from=2026-07-01&to=2026-07-02", "", 200)
	stop()
	if stat, err := os.Stat(filepath.Join(dir, "demo.db")); err != nil || stat.Mode().Perm() != 0600 {
		t.Fatal("database missing or exposed")
	}
	base, _ = launch(t)
	data, _ = request("/api/v1/balance", "", 200)
	if !bytes.Contains(data, []byte(`"amount":4200`)) {
		t.Fatal("lost balance after restart")
	}
}

func TestRequestBoundary(t *testing.T) {
	addr := "127.0.0.1:8443"
	unexpected := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("unexpected proxy dispatch") })
	_, guarded := localProxy(addr, unexpected)
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "closed.db"))
	must(t, err)
	must(t, store.Close())
	h := frontend(addr, store, unexpected, nil)
	for _, tc := range []struct {
		path, host, origin string
		want               int
	}{
		{"/api/v1/auth/login", "other.invalid", "", 403},
		{"/api/v1/events", addr, "null", 403},
		{"/api/v1/settings", addr, "https://127.0.0.1:8444", 403},
		{"/api/v1/../integration", addr, "", 404},
		{"/api/v1/a%2fb", addr, "", 404},
		{"/api/v1/hello/", addr, "", 404},
		{"/healthz", addr, "", 503},
	} {
		req := httptest.NewRequest("GET", tc.path, nil)
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want || strings.Contains(rec.Body.String(), "sql") {
			t.Fatalf("%s: status %d", tc.path, rec.Code)
		}
	}
	req := httptest.NewRequest("GET", "/api/v1/settings", nil)
	req.Host = addr
	req.Header.Set("X-Demo-Internal", "forged")
	rec := httptest.NewRecorder()
	guarded.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatal("direct request reached the UI")
	}
}

func expectRejected(t *testing.T, dir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	var buf bytes.Buffer
	path := filepath.Join(dir, "demo.db")
	before, err := os.ReadFile(path)
	must(t, err)
	err = run(ctx, &buf)
	if err == nil || buf.Len() != 0 || strings.Contains(err.Error(), "secret-test-value") {
		t.Fatal("unexpected startup or output")
	}
	after, err := os.ReadFile(path)
	must(t, err)
	if !bytes.Equal(before, after) {
		t.Fatal("changed SQLite before refusing startup")
	}
}
