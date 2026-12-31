// Package backup manages local financial snapshots without starting the server.
package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

type Options struct {
	Database, Directory string
	Keep                int
}

func (o Options) validate() error {
	if o.Keep < 1 {
		return ErrOptions
	}
	if _, err := localPath(o.Database); err != nil {
		return err
	}
	_, err := localPath(o.Directory)
	return err
}

// Create publishes a verified archive. A nonempty path with an error means
// the archive was published but retention or cleanup did not finish.
func Create(ctx context.Context, o Options, now time.Time) (published string, result error) {
	if err := o.validate(); err != nil {
		return "", err
	}
	source, err := dbPath(o.Database, false)
	if err != nil {
		return "", err
	}
	parent, err := directory(o.Directory, true)
	if err != nil {
		return "", err
	}
	dir, err := lockDirectory(parent)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	work, err := os.MkdirTemp(parent, ".dv-")
	if err != nil {
		return "", err
	}
	defer func() { result = errors.Join(result, os.RemoveAll(work)) }()
	expected, err := reference(ctx, work)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(work, "snapshot-")
	if err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := online(ctx, source, tmp.Name()); err != nil {
		return "", err
	}
	if err := standalone(ctx, tmp.Name()); err != nil {
		return "", err
	}
	id, err := inspect(ctx, tmp.Name(), expected)
	if err != nil {
		return "", errors.Join(ErrInvalid, err)
	}
	packed := filepath.Join(work, "packed")
	name, err := pack(ctx, tmp.Name(), packed, id, now)
	if err != nil {
		return "", err
	}
	path := filepath.Join(parent, name)
	current, err := parse(path)
	if err != nil {
		return "", err
	}
	staged := current
	staged.path = packed
	if _, err := staged.unpack(ctx, filepath.Join(work, "check.db"), expected); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := publish(dir, packed, path); err != nil {
		return "", err
	}
	return path, prune(ctx, dir, current, o.Keep, work, expected)
}

func prune(ctx context.Context, dir *os.File, current archive, keep int, work string, expected []definition) error {
	entries, err := os.ReadDir(dir.Name())
	if err != nil {
		return err
	}
	// The just-published archive always survives, even after clock rollback.
	remaining := keep - 1
	for i := len(entries) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		a, err := parse(filepath.Join(dir.Name(), entries[i].Name()))
		if err != nil || a.dataset != current.dataset || a.path == current.path {
			continue
		}
		path := filepath.Join(work, "older.db")
		info, err := a.unpack(ctx, path, expected)
		if err != nil && !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrUnsafe) {
			return err
		}
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return removeErr
		}
		if err != nil {
			continue
		}
		if remaining > 0 {
			remaining--
			continue
		}
		latest, err := regular(a.path, true)
		if err != nil || !os.SameFile(info, latest) {
			return ErrUnsafe
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.Remove(a.path); err != nil {
			return err
		}
	}
	return dir.Sync()
}

func readArchive(file string) (archive, error) {
	path, err := localPath(file)
	if err != nil {
		return archive{}, err
	}
	parent, err := directory(filepath.Dir(path), true)
	if err != nil {
		return archive{}, err
	}
	return parse(filepath.Join(parent, filepath.Base(path)))
}

func Verify(ctx context.Context, file string) (result error) {
	a, err := readArchive(file)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "dv-verify-")
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, os.RemoveAll(work)) }()
	expected, err := reference(ctx, work)
	if err != nil {
		return err
	}
	_, err = a.unpack(ctx, filepath.Join(work, "verify.db"), expected)
	return err
}

func Restore(ctx context.Context, file, output string) (result error) {
	a, err := readArchive(file)
	if err != nil {
		return err
	}
	target, err := dbPath(output, true)
	if err != nil {
		return err
	}
	parent := filepath.Dir(target)
	dir, err := lockDirectory(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := absent(target); err != nil {
		return err
	}
	if err := noJournals(target); err != nil {
		return err
	}
	work, err := os.MkdirTemp(parent, ".dv-")
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, os.RemoveAll(work)) }()
	expected, err := reference(ctx, work)
	if err != nil {
		return err
	}
	tmp := filepath.Join(work, "restore.db")
	if _, err := a.unpack(ctx, tmp, expected); err != nil {
		return err
	}
	next, err := newDataset(ctx, tmp, a.dataset)
	if err != nil {
		return err
	}
	id, err := inspect(ctx, tmp, expected)
	if err != nil {
		return err
	}
	if id != next || id == uuid.Nil {
		return ErrInvalid
	}
	if err := noJournals(tmp); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publish(dir, tmp, target)
}
