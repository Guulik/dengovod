package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

// OpenReadOnly opens an explicitly selected, fully migrated financial file.
// The token CLI must not initialize or upgrade a database.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	return openExisting(ctx, path, "ro")
}

// OpenExisting opens an existing, fully migrated file for authorized writes.
// SQLite mode=rw also prevents accidental creation on a later reconnect.
func OpenExisting(ctx context.Context, path string) (*Store, error) {
	return openExisting(ctx, path, "rw")
}

func openExisting(ctx context.Context, path, mode string) (*Store, error) {
	if strings.TrimSpace(path) == "" || path == ":memory:" || strings.HasPrefix(path, "file:") || strings.ContainsAny(path, "?#") {
		return nil, errors.New("explicit financial database path required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("financial database is not a regular file")
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=" + mode + "&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	items, err := loadMigrations(migrations)
	if err == nil {
		var applied int
		applied, err = appliedMigrations(ctx, db, items)
		if err == nil && applied != len(items) {
			err = errors.New("financial database requires migration")
		}
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, now: time.Now}, nil
}

func (s *Store) DatasetID(ctx context.Context) (uuid.UUID, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, "SELECT dataset_id FROM dataset_identity WHERE singleton=1 AND (SELECT count(*) FROM dataset_identity)=1").Scan(&raw)
	if err != nil {
		return uuid.Nil, err
	}
	id, err := uuid.Parse(raw)
	if err != nil || id.String() != raw || id.Version() != 4 || id.Variant() != uuid.RFC4122 {
		return uuid.Nil, errors.New("invalid dataset identity")
	}
	return id, nil
}
