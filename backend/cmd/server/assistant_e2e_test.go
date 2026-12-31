//go:build unix

package main_test

import (
	"bytes"
	"context"
	"database/sql"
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
	_ "modernc.org/sqlite"
)

// Exercise the installed interfaces only. No production router, auth or financial
// helper is used to construct expected results.
func TestAssistantE2E(t *testing.T) {
	e := newAssistantRun(t)
	day := time.Now().UTC().Add(3 * time.Hour)
	yesterday, tomorrow := day.AddDate(0, 0, -1).Format(time.DateOnly), day.AddDate(0, 0, 1).Format(time.DateOnly)
	snapshot := "/api/integration/v1/snapshot?from=" + yesterday + "&to=" + tomorrow

	t.Log("disabled integration and two independent UI profiles")
	stop := e.start(false)
	e.call(e.ui, "GET", snapshot, "", "", 404)
	a := e.seed("alpha", 81234567, yesterday, tomorrow)
	b := e.seed("bravo", 92345678, yesterday, tomorrow)
	if a.owner == b.owner {
		t.Fatal("UI reused owner")
	}
	stop()
	if _, err := os.Stat(e.keys); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("disabled server touched credentials store")
	}
	a.key = e.issue(a.owner)
	idA := e.tokenID("")
	b.key = e.issue(b.owner)
	idB := e.tokenID(idA)
	if a.key == b.key {
		t.Fatal("CLI reused a credential")
	}
	backup := e.financeBytes()

	t.Log("separate routes, bearer types, owners and read-only access")
	stop = e.start(true)
	e.call(e.ui, "GET", snapshot, a.key, "", 404)
	e.call(e.ui, "GET", "/api/v1/balance", a.key, "", 401)
	e.call(e.api, "POST", "/api/v1/auth/login", "", "{}", 404)
	e.call(e.api, "POST", "/api/v1/balance/anchor", a.owner, `{"amount":{"amount":1,"currency":"RUB"}}`, 404)
	e.call(e.api, "GET", "/api/v1/balance", a.owner, "", 404)
	for _, bad := range []string{"", a.owner, b.owner, a.key + "x"} {
		e.call(e.api, "GET", snapshot, bad, "", 401)
	}
	e.call(e.api, "GET", snapshot+"&owner=another", a.key, "", 400)
	e.call(e.api, "GET", snapshot, a.key, "x", 400)
	for _, days := range []int{1, 366, 367} {
		end := day.AddDate(0, 0, days-2).Format(time.DateOnly)
		path := "/api/integration/v1/snapshot?from=" + yesterday + "&to=" + end
		if days == 367 {
			e.call(e.api, "GET", path, a.key, "", 400)
			continue
		}
		var result struct{ Cashflow []json.RawMessage }
		if json.Unmarshal(e.call(e.api, "GET", path, a.key, "", 200), &result) != nil || len(result.Cashflow) != days {
			t.Fatal("wrong inclusive range")
		}
	}
	e.checkSnapshot(snapshot, a)
	e.checkSnapshot(snapshot, b)
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		e.call(e.api, method, snapshot, a.key, "", 405)
	}
	e.checkSnapshot(snapshot, a)

	stop()
	t.Log("independent denial and token quotas")
	stop = e.start(true)
	for range 30 {
		e.call(e.api, "GET", snapshot, "", "", 401)
	}
	e.call(e.api, "GET", snapshot, "", "", 429)
	for range 60 {
		e.checkSnapshot(snapshot, a)
	}
	e.call(e.api, "GET", snapshot, a.key, "", 429)
	e.checkSnapshot(snapshot, b)
	stop()

	t.Log("live revocation and restart")
	stop = e.start(true)
	e.checkSnapshot(snapshot, a)
	e.cli("revoke", idA)
	e.call(e.api, "GET", snapshot, a.key, "", 401)
	e.checkSnapshot(snapshot, b)
	stop()
	if !bytes.Equal(backup, e.financeBytes()) {
		t.Fatal("read-only session changed financial SQLite")
	}
	stop = e.start(true)
	e.call(e.api, "GET", snapshot, a.key, "", 401)
	e.checkSnapshot(snapshot, b)
	stop()

	t.Log("replacement dataset, identical users, old key rejected")
	e.replaceDataset(backup)
	replacement := b
	replacement.key = e.issue(b.owner)
	stop = e.start(true)
	e.call(e.api, "GET", snapshot, b.key, "", 401)
	e.checkSnapshot(snapshot, replacement)
	e.credentialFailures(snapshot, replacement)
	stop()

	t.Log("revoke offline and restore financial copy without restoring credentials")
	if strings.Contains(e.cli("list"), idB) {
		t.Fatal("foreign token listed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, err := e.command(ctx, "assistant-token", "revoke", idB).Output()
	var failed *exec.ExitError
	if !errors.As(err, &failed) || failed.ExitCode() != 1 || len(out) != 0 {
		t.Fatal("foreign dataset revoke should fail without stdout")
	}
	e.checkPrivate(string(failed.Stderr))
	restore := func() {
		if os.WriteFile(e.finance, backup, 0600) != nil {
			t.Fatal("restore failed")
		}
	}
	restore()
	if e.tokenID("") != idB {
		t.Fatal("original permission not active after rejected foreign revoke")
	}
	e.cli("revoke", idB)
	restore()
	restored := b
	restored.key = e.issue(b.owner)
	stop = e.start(true)
	for _, old := range []string{a.key, b.key, replacement.key} {
		e.call(e.api, "GET", snapshot, old, "", 401)
	}
	e.checkSnapshot(snapshot, restored)

	t.Log("overflow rejects the entire snapshot")
	// A valid plan can exceed the range after a later reconciliation. New
	// operation commands already reject plans that overflow at creation.
	income := fmt.Sprintf(`{"command_id":"%s","plan":{"date":"%s","kind":"INCOME","necessity":"REQUIRED","amount":{"amount":200,"currency":"RUB"},"category_id":null,"comment":""}}`, uuid.NewString(), tomorrow)
	e.call(e.ui, "POST", "/api/v1/operations/create", b.owner, income, 200)
	e.call(e.ui, "POST", "/api/v1/balance/anchor", b.owner, `{"amount":{"amount":9007199254740990,"currency":"RUB"}}`, 201)
	if !bytes.Contains(e.call(e.api, "GET", snapshot, restored.key, "", 409), []byte("CALCULATION_OVERFLOW")) {
		t.Fatal("missing overflow code")
	}
	stop()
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
	build := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-buildvcs=false", "-o", dir, "./cmd/server", "./cmd/assistant-token")
	build.Dir = filepath.Join("..", "..")
	build.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off")
	if build.Run() != nil {
		t.Fatal("build server and assistant-token failed")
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

func (e *assistantRun) start(enabled bool) func() {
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

func (e *assistantRun) cli(args ...string) string {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.t.Context(), 10*time.Second)
	defer cancel()
	cmd := e.command(ctx, "assistant-token", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		e.t.Fatalf("assistant-token %s failed", args[0])
	}
	if args[0] == "issue" && bytes.Contains(stderr.Bytes(), bytes.TrimSpace(out)) {
		e.t.Fatal("issued secret in stderr")
	}
	e.checkPrivate(stderr.String())
	e.checkPrivate(string(out))
	return strings.TrimSpace(string(out))
}

func (e *assistantRun) issue(owner string) string {
	e.t.Helper()
	key := e.cli("issue", "--owner", owner, "--ttl", "1h")
	if len(strings.Fields(key)) != 1 {
		e.t.Fatal("expected single issued secret")
	}
	e.private = append(e.private, key)
	return key
}

func (e *assistantRun) tokenID(previous string) string {
	e.t.Helper()
	var items []struct {
		ID        string
		RevokedAt *time.Time `json:"revoked_at"`
	}
	if json.Unmarshal([]byte(e.cli("list")), &items) != nil {
		e.t.Fatal("invalid permission list")
	}
	var id string
	for _, item := range items {
		if item.ID == previous || item.RevokedAt != nil {
			continue
		}
		if uuid.Validate(item.ID) != nil || id != "" {
			e.t.Fatal("invalid or ambiguous token list")
		}
		id = item.ID
	}
	if id == "" {
		e.t.Fatal("new token ID missing from list")
	}
	return id
}

func (e *assistantRun) call(addr, method, path, token, body string, want int) []byte {
	t := e.t
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+addr+path, strings.NewReader(body))
	if err != nil {
		t.Fatal("cannot construct request")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if addr == e.api {
		req.Header.Set("Origin", "http://"+e.ui)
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
	if addr == e.api {
		if res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Content-Type") != "application/json" || res.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("integration cache, content type or CORS policy mismatch")
		}
		if want >= 400 {
			var problem map[string]map[string]string
			if json.Unmarshal(raw, &problem) != nil || len(problem) != 1 || len(problem["error"]) != 2 || problem["error"]["code"] == "" || problem["error"]["message"] == "" {
				t.Fatal("expected an error only")
			}
			e.checkPrivate(string(raw))
		}
	}
	return raw
}

type profile struct {
	owner, key, marker string
	balance            int
}

// Use a completed Moscow day for the fact and a future day for the plan.
// Keep the fixture valid if the clock crosses midnight during the run.
func (e *assistantRun) seed(name string, balance int, past, future string) profile {
	t := e.t
	t.Helper()
	var login struct {
		Token string
		User  struct{ ID string }
	}
	raw := e.call(e.ui, "POST", "/api/v1/auth/login", "", fmt.Sprintf(`{"login":"qa-%s"}`, name), 200)
	if json.Unmarshal(raw, &login) != nil || uuid.Validate(login.Token) != nil || login.Token != login.User.ID {
		t.Fatal("invalid UI identity")
	}
	p := profile{owner: login.Token, balance: balance, marker: "private-" + name}
	e.private = append(e.private, p.owner, p.marker, fmt.Sprintf(`"amount":%d`, balance))
	anchor := fmt.Sprintf(`{"amount":{"amount":%d,"currency":"RUB"},"anchored_at":"%sT01:00:00Z"}`, balance+123, past)
	e.call(e.ui, "POST", "/api/v1/balance/anchor", p.owner, anchor, 201)
	for _, date := range []string{past, future} {
		fact := ""
		if date == past {
			fact = fmt.Sprintf(`,"fact":{"effective_at":"%sT09:00:00Z"}`, past)
		}
		body := fmt.Sprintf(`{"command_id":"%s","plan":{"date":"%s","kind":"EXPENSE","necessity":"REQUIRED","amount":{"amount":123,"currency":"RUB"},"category_id":null,"comment":"%s"}%s}`, uuid.NewString(), date, p.marker, fact)
		raw := e.call(e.ui, "POST", "/api/v1/operations/create", p.owner, body, 200)
		var receipt struct {
			OperationID string `json:"operation_id"`
			Version     string `json:"version"`
		}
		if json.Unmarshal(raw, &receipt) != nil || receipt.Version == "" {
			t.Fatal("invalid operation receipt")
		}
		id, original, _ := strings.Cut(receipt.OperationID, ":")
		if uuid.Validate(id) != nil || original != date {
			t.Fatal("invalid operation ID")
		}
	}
	return p
}

func (e *assistantRun) checkSnapshot(path string, p profile) {
	e.t.Helper()
	type money struct {
		Amount   int
		Currency string
	}
	type item struct {
		Status, Comment string
		Amount          money
	}
	var s struct {
		Version int
		Balance struct {
			Status            string
			Actual, Estimated money
		}
		Operations, Plans []item
		Capabilities      struct{ Writes *bool }
	}
	raw := e.call(e.api, "GET", path, p.key, "", 200)
	if json.Unmarshal(raw, &s) != nil || s.Version != 1 || s.Capabilities.Writes == nil || *s.Capabilities.Writes ||
		s.Balance.Status != "AVAILABLE" || s.Balance.Actual != (money{p.balance, "RUB"}) || s.Balance.Estimated != s.Balance.Actual ||
		len(s.Operations) != 1 || s.Operations[0] != (item{"CONFIRMED", p.marker, money{123, "RUB"}}) ||
		len(s.Plans) != 1 || s.Plans[0] != (item{"PLANNED", p.marker, money{123, "RUB"}}) {
		e.t.Fatal("wrong owner, balance, operation, plan or read-only capability")
	}
	for _, value := range e.private {
		if value != p.marker && value != fmt.Sprintf(`"amount":%d`, p.balance) && bytes.Contains(raw, []byte(value)) {
			e.t.Fatal("credential or foreign profile data in snapshot")
		}
	}
}

func (e *assistantRun) financeBytes() []byte {
	e.t.Helper()
	b, err := os.ReadFile(e.finance)
	if err != nil || len(b) == 0 {
		e.t.Fatal("cannot read closed financial database")
	}
	return b
}

// Change only the dataset UUID on a detached synthetic copy. A missing user
// must never be the reason the old key is rejected on the new dataset.
func (e *assistantRun) replaceDataset(backup []byte) {
	e.t.Helper()
	replacement := filepath.Join(e.dir, "replacement.sqlite")
	if os.WriteFile(replacement, backup, 0600) != nil {
		e.t.Fatal("cannot copy synthetic dataset")
	}
	db, err := sql.Open("sqlite", replacement)
	if err != nil {
		e.t.Fatal("cannot open replacement dataset")
	}
	result, err := db.Exec("UPDATE dataset_identity SET dataset_id = ?", uuid.NewString())
	if db.Close() != nil || err != nil {
		e.t.Fatal("cannot change replacement dataset identity")
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		e.t.Fatal("expected one dataset identity")
	}
	if os.Rename(replacement, e.finance) != nil {
		e.t.Fatal("cannot replace closed database")
	}
}

// Issue a second key to seed synthetic denials without invalidating the
// replacement key used later to verify the reverse dataset change.
func (e *assistantRun) credentialFailures(path string, p profile) {
	t := e.t
	t.Helper()
	if os.Chmod(e.keys, 0000) != nil {
		t.Fatal("cannot simulate unsafe credential permissions")
	}
	e.call(e.api, "GET", path, p.key, "", 503)
	if os.Chmod(e.keys, 0600) != nil {
		t.Fatal("cannot restore credential permissions")
	}
	e.checkSnapshot(path, p)

	// Simulate an unsafe sidecar while the server holds the store open.
	// Never truncate an existing WAL or unlink a file created by SQLite.
	func() {
		wal := e.keys + "-wal"
		f, err := os.OpenFile(wal, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal("cannot create isolated WAL fixture")
		}
		defer f.Close()
		created, err := f.Stat()
		if err != nil {
			t.Fatal("cannot identify WAL fixture")
		}
		defer func() {
			current, err := os.Lstat(wal)
			if err != nil || !os.SameFile(created, current) || os.Remove(wal) != nil {
				t.Fatal("cannot safely remove WAL fixture")
			}
		}()
		if f.Chmod(0644) != nil {
			t.Fatal("cannot simulate unsafe WAL permissions")
		}
		e.call(e.api, "GET", path, p.key, "", 503)
	}()
	e.checkSnapshot(path, p)
	original := e.tokenID("")
	p.key = e.issue(p.owner)
	id := e.tokenID(original)
	e.checkSnapshot(path, p)
	db, err := sql.Open("sqlite", e.keys)
	if err != nil {
		t.Fatal("cannot open temporary credentials")
	}
	defer db.Close()
	if _, err = db.Exec("UPDATE tokens SET scope='unrelated' WHERE id=?", id); err != nil {
		t.Fatal("cannot seed unrelated scope")
	}
	e.call(e.api, "GET", path, p.key, "", 403)
	if _, err = db.Exec("UPDATE tokens SET scope='finance:read',issued_ns=1,expires_ns=2 WHERE id=?", id); err != nil {
		t.Fatal("cannot seed expired credential")
	}
	e.call(e.api, "GET", path, p.key, "", 401)
}
