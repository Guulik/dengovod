package assistantaccess

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func files(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	finance := filepath.Join(dir, "finance.db")
	if err := os.WriteFile(finance, nil, 0600); err != nil {
		t.Fatal(err)
	}
	return finance, filepath.Join(dir, "access.db")
}

func TestOpenRequiresInitializedPrivateFile(t *testing.T) {
	finance, path := files(t)
	if s, err := Open(finance, path); err == nil {
		s.Close()
		t.Fatal("server created missing credentials")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected file after failed open")
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(finance, path); err == nil {
		s.Close()
		t.Fatal("accepted empty existing file")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	store, err := OpenOrCreate(finance, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("created mode %v", info.Mode())
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	for _, open := range []func(string, string) (*Store, error){Open, OpenOrCreate} {
		if s, err := open(finance, path); err == nil {
			s.Close()
			t.Fatal("accepted insecure permissions")
		}
	}
}

func TestRejectFileAliases(t *testing.T) {
	finance, path := files(t)
	for _, alias := range []string{"", finance, filepath.Dir(path), finance + "-wal", finance + "-shm", finance + "-journal", "file:" + finance + "?mode=rwc", ":memory:"} {
		if s, err := OpenOrCreate(finance, alias); err == nil {
			s.Close()
			t.Fatal("accepted unsafe path")
		}
	}
	if err := os.Symlink(finance, path); err != nil {
		t.Fatal(err)
	}
	if s, err := OpenOrCreate(finance, path); err == nil {
		s.Close()
		t.Fatal("accepted symlink to finance")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(finance, path); err != nil {
		t.Fatal(err)
	}
	if s, err := OpenOrCreate(finance, path); err == nil {
		s.Close()
		t.Fatal("accepted hard link to finance")
	}
	if info, err := os.Stat(finance); err != nil || info.Size() != 0 {
		t.Fatal("modified finance file")
	}
}

func TestPrivateFilesAfterOpen(t *testing.T) {
	finance, path := files(t)
	s, err := OpenOrCreate(finance, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		side := path + suffix
		if err := os.WriteFile(side, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(side, 0644); err != nil {
			t.Fatal(err)
		}
		if other, err := Open(finance, path); err == nil {
			other.Close()
			t.Fatal("accepted exposed sidecar")
		}
		if err := os.Remove(side); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := s.checkFile(); err == nil {
		t.Fatal("accepted missing store")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("recreated missing database")
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.checkFile(); err == nil {
		t.Fatal("accepted substituted file")
	}
}

func TestDefaultFinancePathCannotBeCredentials(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("data/dengovod.db", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if s, err := OpenOrCreate("", "./data/dengovod.db"); err == nil {
		s.Close()
		t.Fatal("default path alias accepted")
	}
}
