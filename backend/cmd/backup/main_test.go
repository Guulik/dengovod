//go:build darwin || linux

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	store "github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
)

func TestCommands(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "synthetic.db")
	s, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	call := func(success bool, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		status := run(t.Context(), args, &out, &stderr)
		if (status == 0) != success || (stderr.Len() == 0) != success {
			t.Fatalf("exit %d, stdout %q, stderr %q", status, out.String(), stderr.String())
		}
		if strings.Contains(stderr.String(), dir) || strings.Contains(out.String(), dir) {
			t.Fatal("logged directory path")
		}
		return strings.TrimSpace(out.String())
	}
	call(true, "--help")
	name := call(true, "create", "-db", db, "-dir", dir, "-keep", "1")
	if !strings.HasSuffix(name, ".dvb") {
		t.Fatal("missing archive name")
	}
	snapshot := filepath.Join(dir, name)
	call(true, "verify", "-file", snapshot)
	target := filepath.Join(dir, "new.db")
	call(true, "restore", "-file", snapshot, "-out", target)
	call(false, "restore", "-file", snapshot, "-out", target)
	call(false, "watch", "-db", db, "-dir", dir, "-interval", "0s")
	call(false, "watch", "-db", db, "-dir", dir, "-keep", "0")
	call(false, "create", "-db", db, "-dir", dir, "-keep", "-1")
	call(false, "create", "-db", db)
	call(false, "create", "-db", "file:"+db+"?mode=rw", "-dir", dir)
	call(false, "verify", "-file", snapshot, "extra")
	call(false, "restore", "-file", snapshot, "-out", db)
	call(false, "create", "-dir", dir)
	call(false, "unknown")
	call(false)
}
