package backup

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	store "github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/google/uuid"
	"modernc.org/sqlite"
)

func uri(path, mode string) string {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=" + mode + "&_pragma=busy_timeout(3000)&_pragma=trusted_schema(OFF)"}
	return u.String()
}

func online(ctx context.Context, source, dest string) error {
	db, err := sql.Open("sqlite", uri(source, "ro"))
	if err != nil {
		return err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(raw any) (result error) {
		driver, ok := raw.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		if !ok {
			return ErrInvalid
		}
		copyDB, err := driver.NewBackup(uri(dest, "rw"))
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, copyDB.Finish()) }()
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			more, err := copyDB.Step(128)
			if err != nil || !more {
				return err
			}
		}
	})
}

type definition struct{ kind, name, table, sql string }

func schema(ctx context.Context, path string) ([]definition, error) {
	db, err := sql.Open("sqlite", uri(path, "ro"))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT type,name,tbl_name,sql FROM sqlite_schema
 WHERE name NOT GLOB 'sqlite_*' ORDER BY type,name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var defs []definition
	for rows.Next() {
		var d definition
		if err := rows.Scan(&d.kind, &d.name, &d.table, &d.sql); err != nil {
			return nil, err
		}
		defs = append(defs, d)
	}
	return defs, rows.Err()
}

// Generate the expected schema using this binary's migrations. Never migrate an input file.
func reference(ctx context.Context, work string) ([]definition, error) {
	path, err := localPath(filepath.Join(work, "reference.db"))
	if err != nil {
		return nil, err
	}
	s, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	if err = s.Close(); err != nil {
		return nil, err
	}
	return schema(ctx, path)
}

func inspect(ctx context.Context, path string, expected []definition) (uuid.UUID, error) {
	actual, err := schema(ctx, path)
	if err != nil {
		return uuid.Nil, err
	}
	if !slices.Equal(actual, expected) {
		return uuid.Nil, ErrInvalid
	}
	s, err := store.OpenReadOnly(ctx, path)
	if err != nil {
		return uuid.Nil, err
	}
	defer s.Close()
	id, err := s.DatasetID(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	db, err := sql.Open("sqlite", uri(path, "ro"))
	if err != nil {
		return uuid.Nil, err
	}
	defer db.Close()
	// Review access revocation before supporting a new migration. In
	// particular, a future session table must never be restored as-is.
	const supportedMigration = 11
	var version, pages, pageSize int64
	if err := db.QueryRowContext(ctx, `SELECT max(version),
  (SELECT page_count FROM pragma_page_count),
  (SELECT page_size FROM pragma_page_size) FROM schema_migrations`).Scan(&version, &pages, &pageSize); err != nil {
		return uuid.Nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return uuid.Nil, err
	}
	if version != supportedMigration || pageSize <= 0 || info.Size()%pageSize != 0 || info.Size()/pageSize != pages {
		return uuid.Nil, ErrInvalid
	}
	var check string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&check); err != nil {
		return uuid.Nil, err
	}
	if check != "ok" {
		return uuid.Nil, ErrInvalid
	}
	var broken bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&broken); err != nil {
		return uuid.Nil, err
	}
	if broken {
		return uuid.Nil, ErrInvalid
	}
	return id, nil
}

// Only the isolated snapshot may be changed. Never switch the live DB's journal mode.
func standalone(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", uri(path, "rw"))
	if err != nil {
		return err
	}
	var mode string
	err = db.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode)
	if err = errors.Join(err, db.Close()); err != nil {
		return err
	}
	if mode != "delete" {
		return ErrInvalid
	}
	return noJournals(path)
}

func newDataset(ctx context.Context, path string, old uuid.UUID) (uuid.UUID, error) {
	next, err := uuid.NewRandom()
	if err != nil {
		return uuid.Nil, err
	}
	db, err := sql.Open("sqlite", uri(path, "rw"))
	if err != nil {
		return uuid.Nil, err
	}
	result, err := db.ExecContext(ctx, "UPDATE dataset_identity SET dataset_id=? WHERE singleton=1 AND dataset_id=?", next.String(), old.String())
	if err = errors.Join(err, db.Close()); err != nil {
		return uuid.Nil, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return uuid.Nil, err
	}
	if n != 1 || old == next {
		return uuid.Nil, ErrInvalid
	}
	return next, nil
}
