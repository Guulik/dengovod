// Package assistantaccess manages local, read-only integration credentials.
package assistantaccess

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db   *sql.DB
	path string
	file os.FileInfo
}

var errUnsafe = errors.New("unsafe integration database path or permissions")

const schema = `CREATE TABLE tokens (
 id TEXT PRIMARY KEY NOT NULL,
 digest BLOB NOT NULL UNIQUE CHECK(length(digest)=32),
 dataset_id TEXT NOT NULL,
 owner_id TEXT NOT NULL,
 scope TEXT NOT NULL,
 issued_ns INTEGER NOT NULL,
 expires_ns INTEGER NOT NULL CHECK(expires_ns>issued_ns),
 revoked_ns INTEGER
) STRICT`

func localPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" || path == ":memory:" || strings.HasPrefix(path, "file:") || strings.ContainsAny(path, "?#\x00") {
		return "", errUnsafe
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(absolute))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(absolute)), nil
}

// Resolve the existing financial file before creating credentials. SQLite
// reserves journal names alongside each database, even if absent right now.
func separatePaths(financePath, credentialsPath string) (string, error) {
	if financePath == "" {
		financePath = "data/dengovod.db"
	}
	finance, err := localPath(financePath)
	if err != nil {
		return "", err
	}
	finance, err = filepath.EvalSymlinks(finance)
	if err != nil {
		return "", err
	}
	f, err := os.Stat(finance)
	if err != nil {
		return "", err
	}
	if !f.Mode().IsRegular() {
		return "", errUnsafe
	}
	path, err := localPath(credentialsPath)
	if err != nil {
		return "", err
	}
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		if strings.EqualFold(finance+suffix, path) || strings.EqualFold(finance, path+suffix) {
			return "", errUnsafe
		}
	}
	if err := checkDirectoryAndSidecars(path, f); err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if info != nil && (!privateFile(info) || os.SameFile(f, info)) {
		return "", errUnsafe
	}
	return path, nil
}

// SQLite can create and unlink journals between requests. Check permissions
// from one Lstat per file, without opening a second handle to a live journal.
func checkDirectoryAndSidecars(path string, finance os.FileInfo) error {
	parent, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return err
	}
	if !parent.IsDir() || parent.Mode().Perm()&0022 != 0 {
		return errUnsafe
	}
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		info, err := os.Lstat(path + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !privateFile(info) || (finance != nil && os.SameFile(finance, info)) {
			return errUnsafe
		}
	}
	return nil
}

// Open requires a previously initialized credential database.
func Open(financePath, credentialsPath string) (*Store, error) {
	return open(financePath, credentialsPath, false)
}

// OpenOrCreate is reserved for explicit token issuance.
func OpenOrCreate(financePath, credentialsPath string) (*Store, error) {
	return open(financePath, credentialsPath, true)
}

func open(financePath, credentialsPath string, create bool) (*Store, error) {
	path, err := separatePaths(financePath, credentialsPath)
	if err != nil {
		return nil, err
	}
	fresh := false
	if create {
		file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			fresh = true
			if err = file.Close(); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !privateFile(info) {
		return nil, errUnsafe
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, path: path, file: info}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if fresh {
		_, err = db.ExecContext(ctx, schema)
	}
	if err == nil {
		var definition string
		err = db.QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE type='table' AND name='tokens'").Scan(&definition)
		if err == nil && definition != schema {
			err = errors.New("unexpected credentials schema")
		}
	}
	if err == nil {
		err = s.checkFile()
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open credential store: %w", err)
	}
	return s, nil
}

func (s *Store) checkFile() error {
	if err := checkDirectoryAndSidecars(s.path, nil); err != nil {
		return err
	}
	info, err := os.Lstat(s.path)
	if err != nil {
		return err
	}
	if !os.SameFile(s.file, info) || !privateFile(info) {
		return errUnsafe
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }
