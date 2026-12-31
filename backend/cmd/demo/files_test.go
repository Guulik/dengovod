//go:build unix

package main

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStartupRefusesUnsafeEnvironment(t *testing.T) {
	dir, _, _ := fixture(t)
	must(t, run(t.Context(), io.Discard, "init-db"))
	for _, name := range []string{"DATABASE_PATH", "HTTP_ADDR", "ASSISTANT_ADDR", "ASSISTANT_CREDENTIALS_PATH"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "secret-test-value")
			expectRejected(t, dir)
		})
	}
	for _, addr := range []string{":0", "[::1]:0", "localhost:0", "0.0.0.0:0", "127.0.0.2:0", "127.0.0.1:65536", "127.0.0.1:http", "127.0.0.1:"} {
		t.Run(addr, func(t *testing.T) {
			t.Setenv("DEMO_HTTPS_ADDR", addr)
			expectRejected(t, dir)
		})
	}
	for _, name := range []string{"DEMO_DIR", "DEMO_DIST"} {
		for _, value := range []string{"", "relative", filepath.Dir(dir)} {
			t.Run(name+"/"+filepath.Base(value), func(t *testing.T) {
				t.Setenv(name, value)
				expectRejected(t, dir)
			})
		}
	}
	t.Run("busy", func(t *testing.T) {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		must(t, err)
		defer listener.Close()
		t.Setenv("DEMO_HTTPS_ADDR", listener.Addr().String())
		must(t, os.Remove(filepath.Join(dir, "demo.db")))
		if err := run(t.Context(), io.Discard); err == nil || err.Error() != "cannot bind DEMO_HTTPS_ADDR" {
			t.Fatal("did not check occupied port before database")
		}
	})
}

func TestStartupRefusesUnsafeFiles(t *testing.T) {
	for _, name := range []string{"missing marker", "wrong marker", "public dir", "public key file", "bad certificate", "data link", "dist link", "dist in data", "data in dist", "secret in build", "database in build", "linked asset", "renamed key", "renamed database"} {
		t.Run(name, func(t *testing.T) {
			dir, dist, _ := fixture(t)
			must(t, run(t.Context(), io.Discard, "init-db"))
			marker := filepath.Join(dir, ".dengovod-demo")
			alias := filepath.Join(filepath.Dir(dir), "alias")
			switch name {
			case "missing marker":
				must(t, os.Remove(marker))
			case "wrong marker":
				must(t, os.WriteFile(marker, []byte("dengovod-demo-v1"), 0600))
			case "public dir":
				must(t, os.Chmod(dir, 0755))
			case "public key file":
				must(t, os.Chmod(filepath.Join(dir, "localhost-key.pem"), 0644))
			case "bad certificate":
				must(t, os.WriteFile(filepath.Join(dir, "localhost.pem"), nil, 0600))
			case "data link":
				must(t, os.Symlink(dir, alias))
				t.Setenv("DEMO_DIR", alias)
			case "dist link":
				must(t, os.Symlink(dist, alias))
				t.Setenv("DEMO_DIST", alias)
			case "dist in data":
				child := filepath.Join(dir, ".dist")
				must(t, os.Rename(dist, child))
				t.Setenv("DEMO_DIST", child)
			case "data in dist":
				child := filepath.Join(dist, "private")
				must(t, os.Rename(dir, child))
				dir = child
				t.Setenv("DEMO_DIR", child)
			case "secret in build":
				must(t, os.WriteFile(filepath.Join(dist, "key.pem"), nil, 0600))
			case "database in build":
				must(t, os.WriteFile(filepath.Join(dist, "demo.db"), nil, 0600))
			case "linked asset":
				must(t, os.Symlink(marker, filepath.Join(dist, "assets", "file.js")))
			case "renamed key":
				must(t, os.WriteFile(filepath.Join(dist, "assets", "file.js"), []byte("-----BEGIN PRIVATE KEY-----"), 0600))
			case "renamed database":
				must(t, os.WriteFile(filepath.Join(dist, "assets", "file.js"), []byte("SQLite format 3\x00"), 0600))
			}
			expectRejected(t, dir)
		})
	}
}

func TestRejectFileAliasesWithoutTouchingTarget(t *testing.T) {
	for _, name := range []string{".dengovod-demo", "localhost.pem", "localhost-key.pem", ".demo-dataset", "demo.db", "demo.db-wal", "demo.db-shm", "demo.db-journal"} {
		for kind, link := range map[string]func(string, string) error{"hard": os.Link, "symbolic": os.Symlink} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				dir, _, _ := fixture(t)
				must(t, run(t.Context(), io.Discard, "init-db"))
				src, dst := filepath.Join(dir, name), filepath.Join(filepath.Dir(dir), "external")
				if _, err := os.Stat(src); os.IsNotExist(err) {
					must(t, os.WriteFile(dst, nil, 0600))
				} else {
					must(t, os.Rename(src, dst))
				}
				must(t, link(dst, src))
				before, err := os.ReadFile(dst)
				must(t, err)
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				if err := run(ctx, io.Discard); err == nil {
					t.Fatal("accepted file alias")
				}
				after, err := os.ReadFile(dst)
				must(t, err)
				if string(before) != string(after) {
					t.Fatal("modified external file")
				}
			})
		}
	}
}

func TestThemeBootstrapRequiredAndExact(t *testing.T) {
	_, dist, _ := fixture(t)
	path := filepath.Join(dist, "theme-init.js")
	must(t, os.Remove(path))
	if _, err := loadDist(dist); err == nil {
		t.Fatal("accepted build missing the theme bootstrap")
	}
	must(t, os.WriteFile(path, []byte("init"), 0600))
	if _, err := loadDist(dist); err != nil {
		t.Fatal(err)
	}
	must(t, os.WriteFile(filepath.Join(dist, "theme-initXjs"), []byte("init"), 0600))
	if _, err := loadDist(dist); err == nil {
		t.Fatal("accepted another top-level script")
	}
}
