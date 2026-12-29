//go:build darwin || linux

package backup

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/assistantaccess"
	store "github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/google/uuid"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func privateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	must(t, os.Chmod(dir, 0700))
	return dir
}

func fixture(t *testing.T) (Options, uuid.UUID, uuid.UUID) {
	t.Helper()
	o := Options{filepath.Join(privateDir(t), "исходный файл.db"), privateDir(t), 2}
	db, err := store.Open(o.Database)
	must(t, err)
	owner, err := db.ProvisionUser(t.Context(), "synthetic")
	must(t, err)
	id, err := db.DatasetID(t.Context())
	must(t, err)
	must(t, db.Close())
	return o, owner.ID, id
}

func create(t *testing.T, o Options, offset int) string {
	t.Helper()
	path, err := Create(t.Context(), o, time.Unix(1700000000, int64(offset)))
	must(t, err)
	_, err = regular(path, true)
	must(t, err)
	return path
}

func exec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), query, args...)
	must(t, err)
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	return b
}

func clean(t *testing.T, dir string) {
	t.Helper()
	list, err := os.ReadDir(dir)
	must(t, err)
	for _, f := range list {
		if strings.HasPrefix(f.Name(), ".dv-") {
			t.Fatalf("stale workspace %s", f.Name())
		}
	}
}

func TestOnlineWALAndIsolatedRestore(t *testing.T) {
	o, owner, id := fixture(t)
	ctx := t.Context()
	registry, err := assistantaccess.OpenOrCreate(o.Database, filepath.Join(privateDir(t), "grants.db"))
	must(t, err)
	defer registry.Close()
	now := time.Now()
	token, err := registry.Issue(ctx, owner, id, now, time.Hour)
	must(t, err)

	db, err := sql.Open("sqlite", o.Database)
	must(t, err)
	db.SetMaxOpenConns(1)
	defer db.Close()
	exec(t, db, "PRAGMA journal_mode=WAL")
	exec(t, db, "PRAGMA wal_autocheckpoint=0")
	exec(t, db, "UPDATE settings SET base_day_cost=12345")
	info, err := os.Stat(o.Database + "-wal")
	must(t, err)
	if info.Size() == 0 {
		t.Fatal("missing WAL frames")
	}
	pending, err := db.BeginTx(ctx, nil)
	must(t, err)
	defer pending.Rollback()
	_, err = pending.ExecContext(ctx, "UPDATE settings SET base_day_cost=98765")
	must(t, err)
	file := create(t, o, 1)
	must(t, pending.Commit())
	before := read(t, file)
	must(t, Verify(ctx, file))
	seen := map[uuid.UUID]bool{id: true}
	for range 2 {
		target := filepath.Join(privateDir(t), "restored.db")
		must(t, Restore(ctx, file, target))
		_, err = regular(target, true)
		must(t, err)
		must(t, noJournals(target))
		restored, err := store.OpenReadOnly(ctx, target)
		must(t, err)
		after, err := restored.DatasetID(ctx)
		must(t, err)
		if seen[after] {
			t.Fatal("reused dataset identity")
		}
		seen[after] = true
		settings, err := restored.GetSettings(ctx, owner)
		must(t, err)
		if settings.BaseDayCost.Amount != 12345 {
			t.Fatal("snapshot missed WAL or included uncommitted update")
		}
		must(t, restored.Close())
		if _, _, err := registry.Authenticate(ctx, token, after, now); !errors.Is(err, assistantaccess.ErrInvalidToken) {
			t.Fatal("old grant accepted", err)
		}
		original := read(t, target)
		if err := Restore(ctx, file, target); !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
		if !bytes.Equal(original, read(t, target)) {
			t.Fatal("overwrote existing file")
		}
		clean(t, filepath.Dir(target))
	}
	if !bytes.Equal(before, read(t, file)) {
		t.Fatal("archive changed")
	}
	if _, _, err := registry.Authenticate(ctx, token, id, now); err != nil {
		t.Fatal("changed registry")
	}
	var cost int
	must(t, db.QueryRowContext(ctx, "SELECT base_day_cost FROM settings").Scan(&cost))
	var mode string
	must(t, db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode))
	if cost != 98765 || mode != "wal" {
		t.Fatal("source changed")
	}
	clean(t, o.Directory)
}

func TestWatchRetryAndRotation(t *testing.T) {
	o, _, _ := fixture(t)
	other, _, _ := fixture(t)
	other.Directory = o.Directory
	foreign := create(t, other, 1)
	bad := create(t, o, 2)
	must(t, os.WriteFile(bad, []byte("bad"), 0600))
	untouched := filepath.Join(o.Directory, "dv1-foreign.dvb")
	must(t, os.WriteFile(untouched, []byte("foreign"), 0600))
	link := strings.Replace(bad, ".000000002Z", ".000000001Z", 1)
	must(t, os.Symlink(foreign, link))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var successes []string
	tries := 0
	err := Watch(ctx, o, time.Millisecond, func(path string, err error) {
		tries++
		switch tries {
		case 1:
			must(t, err)
			must(t, os.Rename(o.Database, o.Database+".away"))
		case 2:
			if !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("did not report failure %v", err)
			}
			must(t, absent(o.Database))
			must(t, os.Rename(o.Database+".away", o.Database))
			must(t, Verify(t.Context(), successes[0]))
			return
		case 4:
			cancel()
		}
		must(t, err)
		successes = append(successes, path)
	})
	if !errors.Is(err, context.Canceled) || tries != 4 {
		t.Fatal(err, tries)
	}
	must(t, absent(successes[0]))
	for _, path := range []string{successes[1], successes[2], foreign} {
		must(t, Verify(t.Context(), path))
	}
	if string(read(t, bad)) != "bad" || string(read(t, untouched)) != "foreign" {
		t.Fatal("foreign data removed")
	}
	_, err = os.Readlink(link)
	must(t, err)
	clean(t, o.Directory)
}

func TestCorruptionAndPathConflicts(t *testing.T) {
	o, _, _ := fixture(t)
	file := create(t, o, 1)
	ctx := t.Context()
	data := read(t, file)
	target := filepath.Join(privateDir(t), "new.db")
	for _, i := range []int{0, len(data) - 1, len(data) / 2, -1} {
		bad := bytes.Clone(data)
		if i < 0 {
			bad = bad[:len(bad)-1]
		} else {
			bad[i] ^= 1
		}
		must(t, os.WriteFile(file, bad, 0600))
		if !errors.Is(Verify(ctx, file), ErrInvalid) || !errors.Is(Restore(ctx, file, target), ErrInvalid) {
			t.Fatal("corruption accepted", i)
		}
		must(t, absent(target))
	}
	must(t, os.WriteFile(file, data, 0600))
	renamed := strings.Replace(file, ".000000001Z", ".000000002Z", 1)
	must(t, os.WriteFile(renamed, data, 0600))
	if !errors.Is(Verify(ctx, renamed), ErrInvalid) {
		t.Fatal("renamed file accepted")
	}
	for _, suffix := range journals {
		must(t, os.WriteFile(target+suffix, []byte("journal"), 0600))
		if !errors.Is(Restore(ctx, file, target), os.ErrExist) {
			t.Fatal("ignored sidecar", suffix)
		}
		must(t, absent(target))
		if string(read(t, target+suffix)) != "journal" {
			t.Fatal("changed sidecar")
		}
		must(t, os.Remove(target+suffix))
		if !errors.Is(Restore(ctx, file, target+suffix), ErrUnsafe) {
			t.Fatal("published as sidecar")
		}
	}
	must(t, os.Symlink("missing", target))
	if !errors.Is(Restore(ctx, file, target), os.ErrExist) {
		t.Fatal("followed symlink")
	}
	must(t, os.Chmod(file, 0644))
	if !errors.Is(Verify(ctx, file), ErrUnsafe) {
		t.Fatal("accepted readable archive")
	}
	must(t, os.Chmod(file, 0600))
	must(t, os.Link(file, filepath.Join(o.Directory, "alias")))
	if !errors.Is(Verify(ctx, file), ErrUnsafe) {
		t.Fatal("accepted hard link")
	}
	clean(t, o.Directory)
	clean(t, filepath.Dir(target))
}

func TestSchemaAndIntegrityFailures(t *testing.T) {
	for _, query := range []string{
		"DROP TABLE goal_savings_plans",
		"UPDATE schema_migrations SET checksum='wrong' WHERE version=1",
		"UPDATE dataset_identity SET dataset_id='00000000-0000-0000-0000-000000000000'",
		"UPDATE settings SET user_id='missing'",
		"CREATE TRIGGER wrong AFTER UPDATE ON dataset_identity BEGIN DELETE FROM users; END",
	} {
		t.Run(strings.Fields(query)[1], func(t *testing.T) {
			o, _, _ := fixture(t)
			o.Keep = 1
			first := create(t, o, 1)
			db, err := sql.Open("sqlite", o.Database)
			must(t, err)
			exec(t, db, query)
			must(t, db.Close())
			if _, err = Create(t.Context(), o, time.Now()); err == nil {
				t.Fatal("bad database accepted")
			}
			must(t, Verify(t.Context(), first))
			clean(t, o.Directory)
		})
	}
}

func TestWritersAndCancellation(t *testing.T) {
	o, _, _ := fixture(t)
	lock, err := lockDirectory(o.Directory)
	must(t, err)
	if _, err := Create(t.Context(), o, time.Now()); !errors.Is(err, ErrBusy) {
		t.Fatal("missing lock", err)
	}
	must(t, lock.Close())
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Create(cancelled, o, time.Now()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	file := create(t, o, 1)
	target := filepath.Join(privateDir(t), "race.db")
	var group sync.WaitGroup
	results := make(chan error, 4)
	for range 4 {
		group.Go(func() { results <- Restore(t.Context(), file, target) })
	}
	group.Wait()
	close(results)
	successful := 0
	for err := range results {
		if err == nil {
			successful++
		} else if !errors.Is(err, ErrBusy) && !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
	}
	if successful != 1 {
		t.Fatal("expected a single publisher", successful)
	}
	clean(t, filepath.Dir(target))
	clean(t, o.Directory)
}

func TestAccessBoundaries(t *testing.T) {
	o, _, _ := fixture(t)
	file := create(t, o, 1)
	dest := privateDir(t)
	ctx := t.Context()
	for _, dir := range []string{o.Directory, dest} {
		must(t, os.Chmod(dir, 0755))
		if dir == o.Directory {
			if _, err := Create(ctx, o, time.Now()); !errors.Is(err, ErrUnsafe) {
				t.Fatal(err)
			}
			if err := Verify(ctx, file); !errors.Is(err, ErrUnsafe) {
				t.Fatal(err)
			}
		}
		if err := Restore(ctx, file, filepath.Join(dest, "out.db")); !errors.Is(err, ErrUnsafe) {
			t.Fatal(err)
		}
		must(t, os.Chmod(dir, 0700))
	}
	link := filepath.Join(dest, "alias.db")
	must(t, os.Symlink(o.Database, link))
	sibling := o.Database + "-wal"
	must(t, os.Symlink("missing", sibling))
	for _, name := range []string{link, o.Database, ":memory:", "file:abc", o.Database + "?mode=rw", o.Database + "-wal"} {
		cfg := o
		cfg.Database = name
		if _, err := Create(ctx, cfg, time.Now()); !errors.Is(err, ErrUnsafe) {
			t.Fatal("unsafe path accepted", err)
		}
	}
	_, err := os.Readlink(sibling)
	must(t, err)
	must(t, Verify(ctx, file))
	clean(t, dest)
	clean(t, o.Directory)
}

func TestValidChecksumWithWrongPayload(t *testing.T) {
	o, _, id := fixture(t)
	path := filepath.Join(o.Directory, "staging")
	for i, test := range []struct {
		id          uuid.UUID
		appendBytes bool
	}{{uuid.New(), false}, {id, true}} {
		payload := read(t, o.Database)
		if test.appendBytes {
			payload = append(payload, 42)
		}
		source := filepath.Join(privateDir(t), "source.db")
		must(t, os.WriteFile(source, payload, 0600))
		name, err := pack(t.Context(), source, path, test.id, time.Unix(1700000000, int64(i)))
		must(t, err)
		file := filepath.Join(o.Directory, name)
		must(t, os.Rename(path, file))
		if !errors.Is(Verify(t.Context(), file), ErrInvalid) {
			t.Fatal("invalid payload accepted", i)
		}
		target := filepath.Join(privateDir(t), "restored.db")
		if !errors.Is(Restore(t.Context(), file, target), ErrInvalid) {
			t.Fatal("invalid payload restored", i)
		}
		must(t, absent(target))
	}
}
