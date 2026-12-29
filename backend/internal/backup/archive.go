package backup

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/google/uuid"
)

const (
	signature = "DENGOVOD/1\n"
	timestamp = "20060102T150405.000000000Z"
)

var archiveName = regexp.MustCompile(`^(dv1-([a-f0-9-]{36})-([0-9]{8}T[0-9]{6}\.[0-9]{9}Z))-([a-f0-9]{64})\.dvb$`)

type archive struct {
	path, prefix, digest string
	dataset              uuid.UUID
}

func parse(path string) (archive, error) {
	match := archiveName.FindStringSubmatch(filepath.Base(path))
	if match == nil {
		return archive{}, ErrInvalid
	}
	id, err := uuid.Parse(match[2])
	if err != nil || id.String() != match[2] || id.Version() != 4 || id.Variant() != uuid.RFC4122 {
		return archive{}, ErrInvalid
	}
	if _, err = time.Parse(timestamp, match[3]); err != nil {
		return archive{}, ErrInvalid
	}
	return archive{path, match[1], match[4], id}, nil
}

type reader struct {
	ctx context.Context
	in  io.Reader
}

func (r reader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.in.Read(buf)
}

// Bind the timestamp and dataset in the filename to the exact SQLite bytes.
func transfer(ctx context.Context, dst io.Writer, src io.Reader, prefix string) (string, error) {
	sum := sha256.New()
	io.WriteString(sum, prefix+"\n"+signature)
	_, err := io.Copy(io.MultiWriter(dst, sum), reader{ctx, src})
	return fmt.Sprintf("%x", sum.Sum(nil)), err
}

func pack(ctx context.Context, path, dest string, id uuid.UUID, now time.Time) (string, error) {
	src, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer src.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	if _, err := io.WriteString(out, signature); err != nil {
		out.Close()
		return "", err
	}
	prefix := "dv1-" + id.String() + "-" + now.UTC().Format(timestamp)
	digest, err := transfer(ctx, out, src, prefix)
	if err = errors.Join(err, out.Close()); err != nil {
		return "", err
	}
	return prefix + "-" + digest + ".dvb", nil
}

func (a archive) unpack(ctx context.Context, path string, expected []definition) (os.FileInfo, error) {
	info, err := regular(a.path, true)
	if err != nil {
		return nil, err
	}
	src, err := os.Open(a.path)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	actual, err := src.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(actual, info) {
		return nil, ErrUnsafe
	}
	header := make([]byte, len(signature))
	if _, err = io.ReadFull(src, header); err != nil || string(header) != signature {
		return nil, ErrInvalid
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	digest, err := transfer(ctx, out, src, a.prefix)
	if err = errors.Join(err, out.Close()); err != nil {
		return nil, err
	}
	if digest != a.digest {
		return nil, ErrInvalid
	}
	id, err := inspect(ctx, path, expected)
	if err != nil {
		return nil, errors.Join(ErrInvalid, err)
	}
	if id != a.dataset {
		return nil, ErrInvalid
	}
	return info, noJournals(path)
}
