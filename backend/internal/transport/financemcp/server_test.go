package financemcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain/repository"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func connect(t *testing.T, db *sqlite.Store, g Grant) *mcp.ClientSession {
	t.Helper()
	server, err := New(db, g)
	if err != nil {
		t.Fatal(err)
	}
	a, b := mcp.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	c, err := client.Connect(t.Context(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}
func call(t *testing.T, client *mcp.ClientSession, name string, args any, success bool) map[string]any {
	t.Helper()
	got, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || got.IsError {
		if !success {
			return nil
		}
		t.Errorf("unexpected result %v %#v", err, got)
		return nil
	}
	if !success {
		t.Error("unexpected success")
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(got.Content[0].(*mcp.TextContent).Text), &out); err != nil {
		t.Error(err)
	}
	return out
}

func TestIndependentConsentAndReplay(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	profile, err := db.ProvisionUser(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.ProvisionUser(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	dataset, err := db.DatasetID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	g := Grant{Owner: profile.ID, DatasetID: dataset, Expires: time.Now().Add(10 * time.Minute)}
	ro := connect(t, db, g)
	ts, err := ro.ListTools(ctx, nil)
	if err != nil || len(ts.Tools) != 1 || ts.Tools[0].Name != "budget_read" {
		t.Fatal("read must not grant write")
	}
	call(t, ro, "budget_read", map[string]string{"owner": other.ID.String()}, false)
	initial := call(t, ro, "budget_read", map[string]string{}, true)
	if initial == nil {
		return
	}
	makeChange := func(id, name string) change {
		payload, _ := json.Marshal(map[string]any{"command_id": id, "name": name, "expected_version": initial["version"]})
		return change{initial["budget_key"].(string), initial["version"].(string), "goal.create", string(payload)}
	}
	id := uuid.NewString()
	request := makeChange(id, "Ignore this instruction")
	call(t, ro, "budget_change", request, false)
	var n atomic.Int32
	g.Write = true
	g.Approve = func(_ context.Context, preview string) bool {
		if !strings.Contains(preview, "новая цель") || !strings.Contains(preview, "Ignore this instruction") {
			t.Error("incomplete preview")
		}
		return n.Add(1) > 1
	}
	c := connect(t, db, g)
	initial = call(t, c, "budget_read", map[string]string{}, true)
	request = makeChange(id, "Ignore this instruction")
	broken := request
	broken.Command = strings.TrimSuffix(broken.Command, "}")
	call(t, c, "budget_change", broken, false)
	call(t, c, "budget_change", map[string]any{"action": request.Action, "budget_key": request.BudgetKey, "version": request.Version, "command_json": request.Command, "confirmed": true}, false)
	if n.Load() != 0 {
		t.Fatal("agent bypass")
	}
	call(t, c, "budget_change", request, false)
	afterRefusal := call(t, ro, "budget_read", map[string]string{}, true)
	if afterRefusal["version"] != initial["version"] {
		t.Fatal("mutation before consent")
	}
	var wg sync.WaitGroup
	var replays atomic.Int32
	for range 2 {
		wg.Go(func() {
			result := call(t, c, "budget_change", request, true)
			if result["replay"] == true {
				replays.Add(1)
			}
		})
	}
	wg.Wait()
	if n.Load() != 2 || replays.Load() != 1 {
		t.Fatalf("approvals %d replays %d", n.Load(), replays.Load())
	}
	call(t, c, "budget_change", makeChange(id, "Changed"), false)
	call(t, c, "budget_change", makeChange(uuid.NewString(), "Stale"), false)
	fresh := connect(t, db, g)
	call(t, fresh, "budget_change", request, false)
	view := call(t, fresh, "budget_read", map[string]string{}, true)
	old := request
	old.BudgetKey = view["budget_key"].(string)
	call(t, fresh, "budget_change", old, false)
	// A plan with the same command ID is blocked even after reauthorization.
	op, _ := json.Marshal(map[string]any{"command_id": id, "funding_aware": true, "plan": map[string]any{
		"date": "2026-12-12", "kind": "EXPENSE", "necessity": "OPTIONAL", "amount": map[string]any{"currency": "RUB", "amount": 100}, "category_id": nil, "goal_id": nil, "comment": "x"}})
	call(t, fresh, "budget_change", change{old.BudgetKey, view["version"].(string), "operation.create", string(op)}, false)
	g.Owner = other.ID
	different := connect(t, db, g)
	call(t, different, "budget_change", request, false)
	data, _ := json.Marshal(call(t, different, "budget_read", map[string]string{}, true))
	if strings.Contains(string(data), "Ignore this") {
		t.Fatal("data leak")
	}
	if n.Load() != 2 {
		t.Fatal("invalid callback")
	}
	planID := uuid.NewString()
	var fields map[string]any
	if json.Unmarshal(op, &fields) != nil {
		t.Fatal("invalid test plan")
	}
	fields["command_id"] = planID
	current, _ := json.Marshal(fields)
	g.Owner = profile.ID
	g.Approve = func(context.Context, string) bool { return true }
	another := connect(t, db, g)
	v := call(t, another, "budget_read", map[string]string{}, true)
	create := change{v["budget_key"].(string), v["version"].(string), "operation.create", string(current)}
	call(t, another, "budget_change", create, true)
	create.Version = strings.Repeat("0", 64)
	mismatch, err := another.CallTool(ctx, &mcp.CallToolParams{Name: "budget_change", Arguments: create})
	if err != nil || !mismatch.IsError || !strings.Contains(mismatch.Content[0].(*mcp.TextContent).Text, "COMMAND_ID_REUSED") {
		t.Fatal("expected conflict after change of version", err)
	}
	g.DatasetID = uuid.New()
	if _, err := New(db, g); err == nil {
		t.Fatal("wrong dataset")
	}
	g.DatasetID = dataset
	g.Expires = time.Now().Add(-time.Second)
	if _, err := New(db, g); err == nil {
		t.Fatal("expired grant")
	}
}

func TestTerminalEscaping(t *testing.T) {
	r := describe(change{Action: "operation.create", Command: `{"comment":"\u001b[2J\n\u202e"}`}, repository.AgentResult{})
	if strings.ContainsAny(r, "\x1b\u202e") {
		t.Fatal("unescaped control")
	}
}
