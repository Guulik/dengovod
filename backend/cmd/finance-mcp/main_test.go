//go:build unix

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sys/unix"
)

func fixture(t *testing.T) options {
	t.Helper()
	// Darwin limits Unix socket paths to 103 bytes.
	dir, err := os.MkdirTemp("", "mcp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "test.db")
	s, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	u, err := s.ProvisionUser(t.Context(), "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	return options{db: path, socket: filepath.Join(dir, "s"), owner: u.ID, ttl: time.Minute}
}

func TestOptions(t *testing.T) {
	id := uuid.NewString()
	valid := []string{"serve", "--db", "data.db", "--socket", "/private/operator.sock", "--owner", id}
	cfg, err := parse(valid)
	if err != nil || cfg.write || cfg.ttl != 30*time.Minute {
		t.Fatal("unsafe defaults")
	}
	for _, bad := range [][]string{
		nil, {"serve"}, {"connect", "--socket", "/tmp/s", "--write"}, {"connect", "--socket", "/tmp/s", "--db", "db"},
		{"connect", "--socket", "relative"}, valid[:5], append(valid, "--yes"), append(valid, "--ttl=0"), append(valid, "--ttl=31m"),
		append(valid, "--owner="+uuid.Nil.String()), append(valid, "--write", "true"),
	} {
		if _, err := parse(bad); err == nil {
			t.Fatal("accepted invalid invocation")
		}
	}
}

func TestPrivateSocketNeverRemovesExistingPath(t *testing.T) {
	cfg := fixture(t)
	dir := filepath.Dir(cfg.socket)
	if err := os.Chmod(dir, 0750); err != nil {
		t.Fatal(err)
	}
	if privateSocket(cfg.socket, false) == nil {
		t.Fatal("shared directory accepted")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.socket, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := serve(t.Context(), cfg, func(context.Context, string) bool { t.Fatal("prompt for existing file"); return true }); err == nil {
		t.Fatal("accepted file")
	}
	if b, err := os.ReadFile(cfg.socket); err != nil || string(b) != "keep" {
		t.Fatal("file replaced")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(cfg.socket, link); err != nil {
		t.Fatal(err)
	}
	if privateSocket(link, false) == nil || privateSocket(link, true) == nil {
		t.Fatal("accepted symlink")
	}
}

func launch(t *testing.T, cfg options, approve approval) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, approve) }()
	timeout := time.After(3 * time.Second)
	for {
		if privateSocket(cfg.socket, true) == nil {
			return cancel, done
		}
		select {
		case err := <-done:
			t.Fatalf("early shutdown: %v", err)
		case <-timeout:
			t.Fatal("no listener")
		case <-time.After(time.Millisecond):
		}
	}
}

func stopped(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown blocked")
	}
}

func TestStopAndRefuse(t *testing.T) {
	cfg := fixture(t)
	if err := serve(t.Context(), cfg, func(_ context.Context, msg string) bool {
		if !strings.Contains(msg, cfg.owner.String()) || !strings.Contains(msg, "synthetic") || !strings.Contains(msg, "только чтение") {
			t.Fatal("missing grant details")
		}
		return false
	}); !errors.Is(err, denied) {
		t.Fatal("opened without consent")
	}
	cancel, done := launch(t, cfg, func(context.Context, string) bool { return true })
	cancel()
	stopped(t, done)
	if _, err := os.Lstat(cfg.socket); !os.IsNotExist(err) {
		t.Fatal("socket survived cancellation")
	}
	count := 0
	_, done = launch(t, cfg, func(context.Context, string) bool { count++; return count == 1 })
	c, err := net.Dial("unix", cfg.socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	stopped(t, done)
	if n, _ := c.Read(make([]byte, 1)); n != 0 || count != 2 {
		t.Fatal("served without connection consent")
	}
}

func TestTerminalFreshCodesAndCancellation(t *testing.T) {
	fd, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd[0])
	peer := os.NewFile(uintptr(fd[1]), "operator")
	defer peer.Close()
	tty := terminal{fd: fd[0]}
	reader := bufio.NewReader(peer)
	var first string
	for i := range 3 {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		done := make(chan bool, 1)
		go func() { done <- tty.approve(ctx, "preview") }()
		text, err := reader.ReadString(':')
		if err != nil {
			t.Fatal(err)
		}
		code := regexp.MustCompile(`[0-9]+-[0-9]{8}`).FindString(text)
		if code == "" || code == first {
			t.Fatal("no fresh code")
		}
		if i == 0 {
			first = code
		}
		if i == 2 {
			cancel()
		} else if _, err = io.WriteString(peer, first+"\n"); err != nil {
			t.Fatal(err)
		}
		if <-done != (i == 0) {
			t.Fatal("incorrect authorization")
		}
		cancel()
	}
}

func TestMCPBridgeAndRevocation(t *testing.T) {
	for _, write := range []bool{false, true} {
		t.Run(map[bool]string{false: "read", true: "write"}[write], func(t *testing.T) {
			cfg := fixture(t)
			cfg.write = write
			requested := make(chan struct{})
			_, done := launch(t, cfg, func(ctx context.Context, preview string) bool {
				if strings.Contains(preview, "goal.create") {
					close(requested)
					<-ctx.Done()
					return false
				}
				return true
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			endpoint, bridge := net.Pipe()
			defer bridge.Close()
			defer endpoint.Close()
			copied := make(chan error, 1)
			go func() { copied <- connect(ctx, cfg.socket, bridge, bridge) }()
			client := mcp.NewClient(&mcp.Implementation{Name: "synthetic", Version: "1"}, nil)
			session, err := client.Connect(ctx, &mcp.IOTransport{Reader: endpoint, Writer: endpoint}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			if second, err := net.Dial("unix", cfg.socket); err == nil {
				second.Close()
				t.Fatal("second client")
			}
			tools, err := session.ListTools(ctx, nil)
			if err != nil || len(tools.Tools) != map[bool]int{false: 1, true: 2}[write] {
				t.Fatal("wrong access", err)
			}
			read, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "budget_read", Arguments: map[string]any{}})
			if err != nil || read.IsError {
				t.Fatal("read unavailable", err)
			}
			if write {
				var snapshot map[string]any
				if err = json.Unmarshal([]byte(read.Content[0].(*mcp.TextContent).Text), &snapshot); err != nil {
					t.Fatal(err)
				}
				cmd, err := json.Marshal(map[string]any{"command_id": uuid.New(), "expected_version": snapshot["version"], "name": "sample"})
				if err != nil {
					t.Fatal(err)
				}
				args := map[string]any{"budget_key": snapshot["budget_key"], "version": snapshot["version"], "action": "goal.create", "command_json": string(cmd)}
				go session.CallTool(ctx, &mcp.CallToolParams{Name: "budget_change", Arguments: args})
				select {
				case <-requested:
				case <-ctx.Done():
					t.Fatal("missing approval")
				}
			}
			endpoint.Close()
			stopped(t, copied)
			stopped(t, done)
			s, err := sqlite.OpenReadOnly(t.Context(), cfg.db)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			state, err := s.SavingsState(t.Context(), cfg.owner, time.Now)
			if err != nil || len(state.GoalsInfo) != 0 {
				t.Fatal("unexpected write", err)
			}
		})
	}
}

func TestDisconnectedBeforeConnectionApproval(t *testing.T) {
	cfg := fixture(t)
	entered := make(chan struct{})
	_, done := launch(t, cfg, func(ctx context.Context, msg string) bool {
		if strings.Contains(msg, "Клиент подключился") {
			close(entered)
			<-ctx.Done()
			return false
		}
		return true
	})
	c, err := net.Dial("unix", cfg.socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("connection approval not requested")
	}
	if _, err := io.WriteString(c, "pending frame\n"); err != nil {
		t.Fatal(err)
	}
	c.Close()
	stopped(t, done)
}

func TestGrantExpiresDuringApproval(t *testing.T) {
	cfg := fixture(t)
	cfg.ttl = 500 * time.Millisecond
	_, done := launch(t, cfg, func(ctx context.Context, msg string) bool {
		if strings.Contains(msg, "Клиент подключился") {
			<-ctx.Done()
		}
		return true
	})
	c, err := net.Dial("unix", cfg.socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	stopped(t, done)
	if n, _ := c.Read(make([]byte, 1)); n != 0 {
		t.Fatal("access after expiry")
	}
}
