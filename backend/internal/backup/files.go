package backup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var (
	ErrUnsafe  = errors.New("unsafe file, path or permissions")
	ErrInvalid = errors.New("invalid backup or incompatible database")
	ErrOptions = errors.New("invalid backup configuration")
	ErrBusy    = errors.New("output directory locked")
)

func localPath(path string) (string, error) {
	path = strings.TrimPrefix(path, "./")
	if strings.TrimSpace(path) == "" || path == ":memory:" || strings.HasPrefix(path, "file:") ||
		strings.ContainsAny(path, "?#\x00") || filepath.Clean(path) != path {
		return "", ErrUnsafe
	}
	return filepath.Abs(path)
}

func directory(dir string, private bool) (string, error) {
	path, err := localPath(strings.TrimSuffix(dir, "/"))
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || !owned(info, false) || info.Mode().Perm()&0022 != 0 || private && info.Mode().Perm() != 0700 {
		return "", ErrUnsafe
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return localPath(resolved)
}

var journals = []string{"-journal", "-wal", "-shm"}

func dbPath(name string, output bool) (string, error) {
	path, err := localPath(name)
	if err != nil {
		return "", err
	}
	dir, err := directory(filepath.Dir(path), output)
	if err != nil {
		return "", err
	}
	path = filepath.Join(dir, filepath.Base(path))
	for _, suffix := range journals {
		if strings.HasSuffix(strings.ToLower(path), suffix) {
			return "", ErrUnsafe
		}
	}
	if strings.HasSuffix(strings.ToLower(path), ".dvb") {
		return "", ErrUnsafe
	}
	if output {
		return path, nil
	}
	if _, err := regular(path, false); err != nil {
		return "", err
	}
	for _, suffix := range journals {
		if _, err := regular(path+suffix, false); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return path, nil
}

func regular(path string, private bool) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !owned(info, true) || info.Mode().Perm()&0022 != 0 || private && info.Mode().Perm() != 0600 {
		return nil, ErrUnsafe
	}
	return info, nil
}

func absent(path string) error {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.ErrExist
}

func noJournals(path string) error {
	for _, suffix := range journals {
		if err := absent(path + suffix); err != nil {
			return err
		}
	}
	return nil
}

func lockDirectory(dir string) (*os.File, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := lock(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// A hard link fails if another writer has already created the final name.
// Remove our private staging name before reporting success or pruning.
func publish(dir *os.File, tmp, target string) error {
	if _, err := regular(tmp, true); err != nil {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := noJournals(target); err != nil {
		return err
	}
	if err := os.Link(tmp, target); err != nil {
		return err
	}
	if err := os.Remove(tmp); err != nil {
		return err
	}
	return dir.Sync()
}
