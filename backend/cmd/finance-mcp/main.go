//go:build unix

// finance-mcp keeps owner approvals off the client's stdio channel.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/transport/financemcp"
	"github.com/google/uuid"
	"github.com/mattn/go-isatty"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/unix"
)

const maxLine = 128 << 10
const maxTTL = 30 * time.Minute

var denied = errors.New("access denied")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		// Never print flag values, protocol frames, database or terminal errors.
		fmt.Fprintln(os.Stderr, "finance-mcp: запуск отклонён или сеанс завершён с ошибкой")
		os.Exit(1)
	}
}

type options struct {
	db, socket string
	owner      uuid.UUID
	write      bool
	ttl        time.Duration
}

func parse(args []string) (options, error) {
	var cfg options
	if len(args) == 0 || (args[0] != "serve" && args[0] != "connect") {
		return cfg, denied
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&cfg.socket, "socket", "", "")
	var owner string
	if args[0] == "serve" {
		f.StringVar(&cfg.db, "db", "", "")
		f.StringVar(&owner, "owner", "", "")
		f.BoolVar(&cfg.write, "write", false, "")
		f.DurationVar(&cfg.ttl, "ttl", maxTTL, "")
	}
	if f.Parse(args[1:]) != nil || f.NArg() != 0 || !filepath.IsAbs(cfg.socket) || filepath.Clean(cfg.socket) != cfg.socket {
		return cfg, denied
	}
	if args[0] == "serve" {
		id, err := uuid.Parse(owner)
		if err != nil || id == uuid.Nil || len(owner) != 36 || cfg.db == "" || cfg.ttl <= 0 || cfg.ttl > maxTTL {
			return cfg, denied
		}
		cfg.owner = id
	}
	return cfg, nil
}

func run(ctx context.Context, args []string) error {
	cfg, err := parse(args)
	if err != nil {
		return err
	}
	if args[0] == "connect" {
		return connect(ctx, cfg.socket, os.Stdin, os.Stdout)
	}
	fd, err := unix.Open("/dev/tty", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
	if err != nil {
		return denied
	}
	defer unix.Close(fd)
	if !isatty.IsTerminal(uintptr(fd)) {
		return denied
	}
	tty := terminal{fd: fd}
	return serve(ctx, cfg, tty.approve)
}

// poll before nonblocking I/O so cancellation does not leave a pending read
// which could consume a code from a subsequent prompt.
func ready(ctx context.Context, fd int, event int16) bool {
	fds := []unix.PollFd{{Fd: int32(fd), Events: event}}
	for ctx.Err() == nil {
		n, err := unix.Poll(fds, 100)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return false
		}
		if n != 0 {
			return ctx.Err() == nil && fds[0].Revents == event
		}
	}
	return false
}

type terminal struct {
	fd       int
	sequence uint64 // The server serializes approvals.
}

func (t *terminal) approve(ctx context.Context, preview string) bool {
	n, err := rand.Int(rand.Reader, big.NewInt(100000000))
	if err != nil {
		return false
	}
	t.sequence++
	code := fmt.Sprintf("%d-%08d", t.sequence, n.Int64())
	msg := []byte(fmt.Sprintf("\n%s\nДля согласия введите %s и нажмите Enter. Иначе нажмите Enter: ", preview, code))
	for len(msg) > 0 {
		if !ready(ctx, t.fd, unix.POLLOUT) {
			return false
		}
		n, err := unix.Write(t.fd, msg)
		if err != nil || n <= 0 {
			return false
		}
		msg = msg[n:]
	}
	if !ready(ctx, t.fd, unix.POLLIN) {
		return false
	}
	var buf [128]byte
	count, err := unix.Read(t.fd, buf[:])
	return err == nil && count == len(code)+1 && string(buf[:count]) == code+"\n" && ctx.Err() == nil
}

func privateSocket(path string, existing bool) error {
	dir := filepath.Dir(path)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return denied
	}
	info, err = os.Lstat(path)
	if !existing && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if existing && err == nil && info.Mode()&os.ModeSocket != 0 && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid()) {
		return nil
	}
	return denied
}

func accept(ctx context.Context, path string) (*net.UnixConn, error) {
	if err := privateSocket(path, false); err != nil {
		return nil, err
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	l.SetUnlinkOnClose(false)
	defer l.Close()
	original, err := os.Lstat(path)
	if err != nil || original.Mode()&os.ModeSocket == 0 {
		return nil, denied
	}
	defer func() {
		current, err := os.Lstat(path)
		if err == nil && os.SameFile(original, current) {
			_ = os.Remove(path)
		}
	}()
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	return l.AcceptUnix()
}

type approval func(context.Context, string) bool

// The SDK does not read until approval. Retain at most one request's worth
// of bytes so even a client that disconnects after initialize cancels the prompt.
func approveConnection(ctx context.Context, conn *net.UnixConn, approve approval, prompt string) (io.Reader, error) {
	wait, cancel := context.WithCancel(ctx)
	defer cancel()
	ready := make(chan bool, 1)
	go func() {
		ok := approve(wait, prompt)
		_ = conn.SetReadDeadline(time.Now())
		ready <- ok
	}()
	var pending bytes.Buffer
	_, err := io.Copy(&pending, io.LimitReader(conn, maxLine+1))
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		cancel()
	}
	if !<-ready || wait.Err() != nil || conn.SetReadDeadline(time.Time{}) != nil {
		return nil, denied
	}
	return io.MultiReader(&pending, conn), nil
}

func serve(parent context.Context, cfg options, approve approval) error {
	ctx, cancel := context.WithTimeout(parent, cfg.ttl)
	defer cancel()
	expires, _ := ctx.Deadline()
	if err := privateSocket(cfg.socket, false); err != nil {
		return err
	}
	reader, err := sqlite.OpenReadOnly(ctx, cfg.db)
	if err != nil {
		return err
	}
	id, err := reader.DatasetID(ctx)
	if err != nil {
		reader.Close()
		return err
	}
	owner, err := reader.UserByID(ctx, cfg.owner)
	reader.Close()
	if err != nil {
		return err
	}
	rights := "только чтение"
	if cfg.write {
		rights = "чтение и запись с отдельным согласием на каждое изменение"
	}
	summary := fmt.Sprintf("Профиль %q (%s)\nНабор %s\nПрава: %s\nДо %s\nСокет %q", owner.Login, owner.ID, id, rights, expires.Format(time.RFC3339), cfg.socket)
	if !approve(ctx, summary+"\nОткрыть локальный сокет?") || ctx.Err() != nil {
		return denied
	}
	conn, err := accept(ctx, cfg.socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	input, err := approveConnection(ctx, conn, approve, summary+"\nКлиент подключился. Разрешить сеанс только ожидаемому клиенту?")
	if err != nil {
		return denied
	}
	open := sqlite.OpenReadOnly
	if cfg.write {
		open = sqlite.OpenExisting
	}
	store, err := open(ctx, cfg.db)
	if err != nil {
		return err
	}
	defer store.Close()
	current, err := store.UserByID(ctx, cfg.owner)
	if err != nil || current.Login != owner.Login {
		return denied
	}
	grant := financemcp.Grant{Owner: owner.ID, DatasetID: id, Expires: expires, Write: cfg.write}
	if cfg.write {
		grant.Approve = func(call context.Context, preview string) bool {
			wait, done := context.WithCancel(call)
			defer done()
			stop := context.AfterFunc(ctx, done)
			defer stop()
			return ctx.Err() == nil && approve(wait, preview) && wait.Err() == nil && ctx.Err() == nil
		}
	}
	server, err := financemcp.New(store, grant)
	if err != nil {
		return err
	}
	return server.Run(ctx, &mcp.IOTransport{Reader: sessionReader{input, conn, cancel}, Writer: conn, MaxLineLength: maxLine})
}

// Revoke pending approvals on EOF even if the SDK is still waiting for a tool.
type sessionReader struct {
	io.Reader
	io.Closer
	cancel context.CancelFunc
}

func (r sessionReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil {
		r.cancel()
	}
	return n, err
}

func connect(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	if err := privateSocket(path, true); err != nil {
		return err
	}
	conn, err := new(net.Dialer).DialContext(ctx, "unix", path)
	if err != nil {
		return err
	}
	defer conn.Close()
	// The dedicated bridge process exits when either endpoint goes away.
	done := make(chan error, 2)
	go func() { _, err := io.Copy(conn, in); done <- err }()
	go func() { _, err := io.Copy(out, conn); done <- err }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}
