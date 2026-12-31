//go:build unix

package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// The installed server must never open the retired v1 listener, even
// after a restart with old settings and profiles with and without goals.
func TestAssistantE2E(t *testing.T) {
	e := newAssistantRun(t)
	stop := e.start(false)
	login := func(name string) string {
		var session struct{ Token string }
		raw := e.call("POST", "/api/v1/auth/login", "", fmt.Sprintf(`{"login":%q}`, name), 200)
		if json.Unmarshal(raw, &session) != nil || session.Token == "" {
			t.Fatal("missing UI session")
		}
		e.private = append(e.private, session.Token)
		return session.Token
	}
	a, b := login("alpha"), login("bravo")
	for _, name := range []string{"rent", "reserve"} {
		var state struct{ Version string }
		if json.Unmarshal(e.call("GET", "/api/v1/savings/state", b, "", 200), &state) != nil {
			t.Fatal("bad savings response")
		}
		e.call("POST", "/api/v1/savings/create", b, fmt.Sprintf(`{"command_id":%q,"expected_version":%q,"name":%q}`, uuid.NewString(), state.Version, name), 200)
	}
	stop()
	stop = e.start(true)
	defer stop()
	// A successful bind proves there is no listener, without sending a
	// request to a possibly unrelated local service.
	ln, err := net.Listen("tcp4", e.api)
	if err != nil {
		t.Fatal("legacy integration address is occupied")
	}
	defer ln.Close()
	for _, token := range []string{a, b, "synthetic-old-assistant-key"} {
		e.call("GET", "/api/integration/v1/snapshot", token, "", 404)
	}
	e.call("GET", "/api/v1/savings/state", "synthetic-old-assistant-key", "", 401)
	e.call("POST", "/api/v1/savings/create", "synthetic-old-assistant-key", "{}", 401)
	for i, bearer := range []string{a, b} {
		var state struct{ Goals []json.RawMessage }
		if json.Unmarshal(e.call("GET", "/api/v1/savings/state", bearer, "", 200), &state) != nil || len(state.Goals) != 2*i {
			t.Fatal("unexpected profile after restart")
		}
	}
	if _, err := os.Stat(e.keys); !errors.Is(err, os.ErrNotExist) {
		t.Error("disabled integration created credentials")
	}
}

type assistantRun struct {
	t                  *testing.T
	dir, finance, keys string
	ui, api            string
	client             *http.Client
	private            []string
}

func newAssistantRun(t *testing.T) *assistantRun {
	t.Helper()
	dir := t.TempDir()
	build := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-buildvcs=false", "-o", dir, "./cmd/server")
	build.Dir = filepath.Join("..", "..")
	build.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off")
	if build.Run() != nil {
		t.Fatal("build server failed")
	}
	client := &http.Client{
		Transport:     &http.Transport{},
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	t.Cleanup(client.CloseIdleConnections)
	return &assistantRun{t: t, dir: dir, finance: filepath.Join(dir, "finance.sqlite"), keys: filepath.Join(dir, "credentials.sqlite"), client: client}
}

// Use a fresh environment, an isolated working directory and absolute paths.
// Never forward child output or HTTP payloads to the test log, even on failure.
func (e *assistantRun) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, filepath.Join(e.dir, name), args...)
	cmd.Dir = e.dir
	cmd.Env = []string{"DATABASE_PATH=" + e.finance, "ASSISTANT_CREDENTIALS_PATH=" + e.keys, "TMPDIR=" + e.dir}
	return cmd
}

func (e *assistantRun) start(enabled bool, extraEnv ...string) func() {
	t := e.t
	t.Helper()
	listen := func() net.Listener {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal("cannot reserve loopback port")
		}
		return l
	}
	ui := listen()
	defer ui.Close()
	api := listen()
	defer api.Close()
	e.ui, e.api = ui.Addr().String(), api.Addr().String()
	cmd := e.command(t.Context(), "server")
	cmd.Env = append(cmd.Env, "HTTP_ADDR="+e.ui)
	cmd.Env = append(cmd.Env, extraEnv...)
	if enabled {
		cmd.Env = append(cmd.Env, "ASSISTANT_ADDR="+e.api)
	}
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	ui.Close()
	api.Close()
	if cmd.Start() != nil {
		t.Fatal("server start failed")
	}
	done := make(chan struct{})
	var exitErr error
	go func() { exitErr = cmd.Wait(); close(done) }()
	stopped := false
	stop := func() {
		t.Helper()
		if stopped {
			return
		}
		stopped = true
		e.client.CloseIdleConnections()
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
			if exitErr != nil {
				t.Error("server exited unsuccessfully")
			}
		case <-time.After(12 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			t.Error("server shutdown timed out")
		}
		e.checkPrivate(logs.String())
		if strings.Contains(logs.String(), "assistant API v1 is disabled") != enabled ||
			strings.Contains(logs.String(), e.api) || strings.Contains(logs.String(), e.keys) {
			t.Error("missing or unsafe legacy integration warning")
		}
	}
	t.Cleanup(stop)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			t.Fatal("server exited before readiness")
		default:
		}
		r, err := e.client.Get("http://" + e.ui + "/api/v1/settings")
		if err == nil {
			r.Body.Close()
			if r.StatusCode == 401 {
				return stop
			}
			t.Fatal("unexpected UI readiness status")
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("server readiness timed out")
	return stop
}

func (e *assistantRun) checkPrivate(output string) {
	e.t.Helper()
	for _, value := range e.private {
		if strings.Contains(output, value) {
			e.t.Fatal("private data in output")
		}
	}
}

func (e *assistantRun) call(method, path, token, body string, want int) []byte {
	t := e.t
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+e.ui+path, strings.NewReader(body))
	if err != nil {
		t.Fatal("cannot construct request")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("%s request failed", method)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, (4<<20)+1))
	if err != nil || len(raw) > 4<<20 {
		t.Fatal("invalid response size or read error")
	}
	if res.StatusCode != want {
		t.Fatalf("%s: got HTTP %d, want %d", method, res.StatusCode, want)
	}
	return raw
}
