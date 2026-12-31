package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/alshatilov/dengovod/backend/internal/backup"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/google/uuid"
)

var invalidDB = errors.New("missing, incompatible or unrelated demo database")

func initDB(ctx context.Context, dir string) error {
	for _, name := range []string{"demo.db", "demo.db-wal", "demo.db-shm", "demo.db-journal", ".demo-dataset"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			return errors.New("demo database initialization requires a fresh directory")
		}
	}
	path := filepath.Join(dir, "demo.db")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil || file.Close() != nil {
		return invalidDB
	}
	store, err := sqlite.Open(path)
	if err != nil {
		return invalidDB
	}
	id, err := store.DatasetID(ctx)
	if store.Close() != nil || err != nil {
		return invalidDB
	}
	binding, err := os.OpenFile(filepath.Join(dir, ".demo-dataset"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return invalidDB
	}
	_, err = binding.WriteString(id.String() + "\n")
	if binding.Close() != nil || err != nil {
		return invalidDB
	}
	return nil
}

// checkDir has already checked owner, links and permissions. Never initialize
// or migrate a missing, older or substituted database on serve or check-db.
func checkDB(ctx context.Context, dir string) (string, error) {
	expected, err := os.ReadFile(filepath.Join(dir, ".demo-dataset"))
	if err != nil || len(expected) != 37 {
		return "", invalidDB
	}
	store, err := sqlite.OpenReadOnly(ctx, filepath.Join(dir, "demo.db"))
	if err != nil {
		return "", invalidDB
	}
	id, err := store.DatasetID(ctx)
	if store.Close() != nil || err != nil || id.String()+"\n" != string(expected) {
		return "", invalidDB
	}
	return id.String(), nil
}

// restoreDB runs only in the launcher's staging directory. The supplied
// snapshot and its original binding are never overwritten.
func restoreDB(ctx context.Context, dir string) error {
	raw, err := os.ReadFile(filepath.Join(dir, ".demo-dataset"))
	if err != nil || len(raw) != 37 {
		return invalidDB
	}
	old, err := uuid.ParseBytes(raw[:36])
	if err != nil || old.String()+"\n" != string(raw) {
		return invalidDB
	}
	if err := backup.RestoreSnapshot(ctx, filepath.Join(dir, "demo.db"), filepath.Join(dir, "restored.db"), old); err != nil {
		return invalidDB
	}
	return nil
}
