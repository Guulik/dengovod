package assistantaccess

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestLiveStoreRejectsUnsafePermissions(t *testing.T) {
	for _, component := range []string{"-wal", "-shm", "-journal", "directory"} {
		t.Run(component, func(t *testing.T) {
			finance, path := files(t)
			store, err := OpenOrCreate(finance, path)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			ctx := t.Context()
			if component == "-wal" || component == "-shm" {
				if _, err := store.db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
					t.Fatal(err)
				}
			}
			owner, dataset, now := uuid.New(), uuid.New(), time.Now()
			secret, err := store.Issue(ctx, owner, dataset, now, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			_, id, err := store.Authenticate(ctx, secret, dataset, now)
			if err != nil {
				t.Fatal("initial authentication failed")
			}
			target, mode := path+component, os.FileMode(0644)
			switch component {
			case "directory":
				target, mode = filepath.Dir(path), 0770
			case "-journal":
				if err := os.WriteFile(target, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			info, err := os.Lstat(target)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(target, mode); err != nil {
				t.Fatal(err)
			}
			got, key, err := store.Authenticate(ctx, secret, dataset, now)
			if got != uuid.Nil || key != uuid.Nil || !errors.Is(err, errUnsafe) {
				t.Fatal("unsafe live store did not fail authentication as a storage error")
			}
			if _, err := store.List(ctx, dataset); !errors.Is(err, errUnsafe) {
				t.Fatal("unsafe list")
			}
			if value, err := store.Issue(ctx, owner, dataset, now, time.Hour); !errors.Is(err, errUnsafe) || value != "" {
				t.Fatal("unsafe issue")
			}
			if err := store.Revoke(ctx, dataset, id, now); !errors.Is(err, errUnsafe) {
				t.Fatal("unsafe revoke")
			}
			if component == "-journal" {
				err = os.Remove(target)
			} else {
				err = os.Chmod(target, info.Mode().Perm())
			}
			if err != nil {
				t.Fatal(err)
			}
			got, key, err = store.Authenticate(ctx, secret, dataset, now)
			if err != nil || got != owner || key != id {
				t.Fatal("access did not recover after securing files")
			}
		})
	}
}
