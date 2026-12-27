package sqlite

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/google/uuid"
)

func TestDatasetIdentityUpgradeAndReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "finance.db")
	db := migrationDB(t, path)
	items, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) < 4 || items[3].name != "004_dataset_identity.sql" {
		t.Fatal("missing dataset migration")
	}
	for i := 0; i < 3; i++ {
		if _, err := applyNextMigration(ctx, db, items[:3]); err != nil {
			t.Fatal(err)
		}
	}
	owner, err := (&Store{db: db}).ProvisionUser(ctx, "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	before, err := (&Store{db: db}).FinancialSnapshot(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, db, "CREATE TRIGGER fail_004 BEFORE INSERT ON schema_migrations WHEN NEW.version=4 BEGIN SELECT RAISE(ABORT, 'synthetic failure'); END")
	if _, err := applyNextMigration(ctx, db, items); err == nil {
		t.Fatal("expected migration failure")
	}
	if len(snapshot(t, db, "SELECT name FROM sqlite_schema WHERE name='dataset_identity'")) != 0 || len(snapshot(t, db, "SELECT version FROM schema_migrations")) != 3 {
		t.Fatal("failed migration left partial changes")
	}
	execSQL(t, db, "DROP TRIGGER fail_004")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	var original uuid.UUID
	for i := 0; i < 2; i++ {
		store, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		id, err := store.DatasetID(ctx)
		if err != nil || id == uuid.Nil || id.Version() != 4 || id.Variant() != uuid.RFC4122 {
			t.Fatalf("invalid identity: %v", err)
		}
		if i == 0 {
			original = id
		} else if id != original {
			t.Fatal("changed identity after reopen")
		}
		if _, err := store.UserByID(ctx, owner.ID); err != nil {
			t.Fatal(err)
		}
		after, err := store.FinancialSnapshot(ctx, owner.ID)
		if err != nil || !reflect.DeepEqual(before, after) {
			t.Fatalf("financial snapshot changed: %v", err)
		}
		var count int
		if err := store.db.QueryRow("SELECT count(*) FROM dataset_identity").Scan(&count); err != nil || count != 1 {
			t.Fatalf("identity count %d: %v", count, err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
	other, err := Open(filepath.Join(t.TempDir(), "other.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if id, err := other.DatasetID(ctx); err != nil || id == original {
		t.Fatalf("new dataset identity: %v", err)
	}
}

func TestDatasetIdentityDoesNotRegenerateOnCorruption(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "finance.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	execSQL(t, store.db, "DELETE FROM dataset_identity")
	if id, err := store.DatasetID(t.Context()); err == nil || id != uuid.Nil {
		t.Fatal("accepted missing dataset identity")
	}
}

func TestOpenReadOnlyRejectsPendingMigrationAndWrites(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "finance file.db")
	db := migrationDB(t, path)
	items, err := loadMigrations(migrations)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := applyNextMigration(ctx, db, items[:3]); err != nil {
			t.Fatal(err)
		}
	}
	if s, err := OpenReadOnly(ctx, path); err == nil {
		s.Close()
		t.Fatal("opened version 003")
	}
	if len(snapshot(t, db, "SELECT version FROM schema_migrations")) != 3 {
		t.Fatal("read-only open applied migration")
	}
	if err := applyMigrations(ctx, db, migrations); err != nil {
		t.Fatal(err)
	}
	s, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.db.Exec("DELETE FROM dataset_identity"); err == nil {
		t.Fatal("read-only connection allowed writes")
	}
	if _, err := s.DatasetID(ctx); err != nil {
		t.Fatal(err)
	}
	execSQL(t, db, "UPDATE dataset_identity SET dataset_id='00000000-0000-0000-0000-000000000000'")
	if id, err := s.DatasetID(ctx); err == nil || id != uuid.Nil {
		t.Fatal("accepted corrupt identity")
	}
}
