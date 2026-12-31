package sqlite

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/google/uuid"
)

func TestOpenExistingRequiresMigratedFile(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "existing.db")
	for _, invalid := range []string{"", ":memory:", dir, path, "file:" + path, path + "?mode=rwc"} {
		if s, err := OpenExisting(ctx, invalid); err == nil {
			s.Close()
			t.Fatal("accepted invalid path")
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created missing file")
	}
	old := savingsVersionFour(t, path)
	meta := snapshot(t, old.db, "SELECT * FROM schema_migrations ORDER BY version")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err := OpenExisting(ctx, path); err == nil {
		s.Close()
		t.Fatal("accepted an old schema")
	}
	raw := migrationDB(t, path)
	if !reflect.DeepEqual(meta, snapshot(t, raw, "SELECT * FROM schema_migrations ORDER BY version")) {
		t.Fatal("migrated old schema")
	}
	raw.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.DatasetID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	writer, err := OpenExisting(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if current, err := writer.DatasetID(ctx); err != nil || current != id {
		t.Fatal("wrong dataset")
	}
	var fk int
	if err := writer.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Fatal("missing foreign keys")
	}
	user, err := writer.ProvisionUser(ctx, "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := reader.UserByID(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.db.ExecContext(ctx, "UPDATE dataset_identity SET dataset_id=?", uuid.New()); err == nil {
		t.Fatal("read-only file was writable")
	}
	execSQL(t, writer.db, "UPDATE schema_migrations SET checksum='broken' WHERE version=1")
	if db, err := OpenExisting(ctx, path); err == nil {
		db.Close()
		t.Fatal("accepted changed migration")
	}
}
