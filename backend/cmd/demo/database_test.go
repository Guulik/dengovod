//go:build unix

package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDatabaseCommands(t *testing.T) {
	dir, _, _ := fixture(t)
	for _, name := range []string{".dengovod-demo", "localhost.pem", "localhost-key.pem"} {
		must(t, os.Remove(filepath.Join(dir, name)))
	}
	t.Setenv("DEMO_DIST", "")
	t.Setenv("DEMO_HTTPS_ADDR", "ignored")
	var buf bytes.Buffer
	for _, command := range []string{"init-db", "check-db"} {
		for _, key := range []string{"DATABASE_PATH", "HTTP_ADDR", "ASSISTANT_ADDR", "ASSISTANT_CREDENTIALS_PATH"} {
			t.Setenv(key, "secret-test-value")
			if run(t.Context(), &buf, command) == nil {
				t.Fatal("accepted server environment")
			}
			t.Setenv(key, "")
		}
		must(t, run(t.Context(), &buf, command))
	}
	if run(t.Context(), &buf, "init-db") == nil || run(t.Context(), &buf, "check-db", "extra") == nil || buf.Len() != 0 {
		t.Fatal("duplicate initialization, bad arguments or unexpected output")
	}
	for _, name := range []string{"demo.db", ".demo-dataset"} {
		info, err := os.Stat(filepath.Join(dir, name))
		must(t, err)
		if info.Mode().Perm() != 0600 {
			t.Fatal("database or binding not private")
		}
	}
}

func TestInitDBRefusesExistingFiles(t *testing.T) {
	for _, name := range []string{"demo.db", "demo.db-journal", "demo.db-shm", "demo.db-wal", ".demo-dataset"} {
		t.Run(name, func(t *testing.T) {
			dir, _, _ := fixture(t)
			path := filepath.Join(dir, name)
			must(t, os.WriteFile(path, []byte("unchanged"), 0600))
			var output bytes.Buffer
			if run(t.Context(), &output, "init-db") == nil || output.Len() != 0 {
				t.Fatal("initialized over an existing file")
			}
			data, err := os.ReadFile(path)
			must(t, err)
			if string(data) != "unchanged" {
				t.Fatal("overwrote existing file")
			}
			must(t, os.Remove(path))
			must(t, os.Symlink(filepath.Join(dir, "absent"), path))
			if run(t.Context(), &output, "init-db") == nil {
				t.Fatal("accepted dangling link")
			}
			must(t, os.Remove(path))
			must(t, run(t.Context(), &output, "init-db"))
		})
	}
}

func TestServeAndCheckRejectUnrelatedDatabase(t *testing.T) {
	for _, name := range []string{"substitution", "missing database", "missing binding", "extra newline", "public database", "public binding", "old schema", "invalid identity"} {
		t.Run(name, func(t *testing.T) {
			dir, _, _ := fixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			var buf bytes.Buffer
			must(t, run(ctx, &buf, "init-db"))
			path, binding := filepath.Join(dir, "demo.db"), filepath.Join(dir, ".demo-dataset")
			switch name {
			case "substitution":
				other := filepath.Join(filepath.Dir(dir), "other")
				must(t, os.Mkdir(other, 0700))
				t.Setenv("DEMO_DIR", other)
				must(t, run(ctx, &buf, "init-db"))
				t.Setenv("DEMO_DIR", dir)
				must(t, os.Rename(filepath.Join(other, "demo.db"), path))
			case "missing database":
				must(t, os.Remove(path))
			case "missing binding":
				must(t, os.Remove(binding))
			case "extra newline":
				value, err := os.ReadFile(binding)
				must(t, err)
				must(t, os.WriteFile(binding, append(value, '\n'), 0600))
			case "public database":
				must(t, os.Chmod(path, 0644))
			case "public binding":
				must(t, os.Chmod(binding, 0644))
			default:
				db, err := sql.Open("sqlite", path)
				must(t, err)
				query := "DELETE FROM schema_migrations WHERE version=4; DROP TABLE dataset_identity"
				if name == "invalid identity" {
					query = "UPDATE dataset_identity SET dataset_id='00000000-0000-0000-0000-000000000000'"
				}
				_, err = db.Exec(query)
				must(t, err)
				must(t, db.Close())
			}
			before, err := os.ReadFile(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"check-db"}, {"restore-db"}, nil} {
				if run(ctx, &buf, args...) == nil || buf.Len() != 0 {
					t.Fatal("accepted unbound dataset or emitted output")
				}
				after, err := os.ReadFile(path)
				if !bytes.Equal(before, after) || (name == "missing database") != errors.Is(err, os.ErrNotExist) {
					t.Fatal("changed or recreated SQLite")
				}
				if name == "missing binding" {
					if _, err := os.Stat(binding); !errors.Is(err, os.ErrNotExist) {
						t.Fatal("recreated binding")
					}
				}
			}
		})
	}
}

func TestCheckDBStandaloneWALSnapshot(t *testing.T) {
	dir, _, _ := fixture(t)
	var buf bytes.Buffer
	must(t, run(t.Context(), &buf, "init-db"))
	path := filepath.Join(dir, "demo.db")
	db, err := sql.Open("sqlite", path)
	must(t, err)
	var mode string
	must(t, db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode))
	must(t, db.Close())
	if mode != "wal" {
		t.Fatal("expected WAL mode")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("not a standalone snapshot")
		}
	}
	before, err := os.ReadFile(path)
	must(t, err)
	must(t, run(t.Context(), &buf, "check-db"))
	after, err := os.ReadFile(path)
	must(t, err)
	if buf.Len() != 0 || !bytes.Equal(before, after) {
		t.Fatal("check-db emitted output or modified snapshot")
	}
}

func TestHTTPSDefaultPortOrigin(t *testing.T) {
	for _, tc := range []struct {
		addr, host, origin string
		status             int
	}{
		{"127.0.0.1:443", "127.0.0.1", "https://127.0.0.1", 200},
		{"127.0.0.1:443", "127.0.0.1:443", "https://127.0.0.1", 200},
		{"127.0.0.1:443", "127.0.0.1:443", "https://127.0.0.1:443", 200},
		{"127.0.0.1:443", "127.0.0.1:8443", "https://127.0.0.1", 403},
		{"127.0.0.1:443", "127.0.0.1", "https://127.0.0.1:8443", 403},
		{"127.0.0.1:8443", "127.0.0.1", "https://127.0.0.1:8443", 403},
		{"127.0.0.1:8443", "127.0.0.1:8443", "https://127.0.0.1", 403},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = tc.host
		req.Header.Set("Origin", tc.origin)
		res := httptest.NewRecorder()
		frontend(tc.addr, nil, nil, map[string][]byte{"/index.html": []byte("demo")}).ServeHTTP(res, req)
		if res.Code != tc.status {
			t.Fatalf("%+v: status %d", tc, res.Code)
		}
	}
}
