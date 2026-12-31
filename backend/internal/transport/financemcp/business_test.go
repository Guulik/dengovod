package financemcp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/alshatilov/dengovod/backend/internal/transport/financemcp"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type budgetArgs = map[string]any
type businessClient struct {
	t           *testing.T
	owner       uuid.UUID
	app         *service.App
	db          *sqlite.Store
	client      *mcp.ClientSession
	previews    chan string
	lastPreview string
}

type budgetView struct {
	Key      string `json:"budget_key"`
	Version  string
	Balances struct {
		Free, Total *int64
		InGoals     int64 `json:"in_goals"`
		Goals       []struct {
			ID       uuid.UUID `json:"goal_id"`
			Name     string
			Balance  int64
			Archived bool
		}
	}
	Calendar struct {
		Version string
		Days    []struct {
			Date   string
			Events []struct {
				ID           string `json:"operation_id"`
				Kind, Status string
				Amount       domain.Money
				Planned      uuid.UUID `json:"planned_goal_id"`
				Paid         uuid.UUID `json:"funded_goal_id"`
			}
		}
	}
}

type changeReceipt struct {
	ID                uuid.UUID `json:"command_id"`
	Goal              uuid.UUID `json:"created_goal_id"`
	Operation         string    `json:"operation_id"`
	Action            string
	Committed, Replay bool
}

func newBusinessClient(t *testing.T) *businessClient {
	t.Helper()
	ctx := t.Context()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "budget.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	user, err := db.ProvisionUser(ctx, "synthetic-budget")
	if err != nil {
		t.Fatal(err)
	}
	dataset, err := db.DatasetID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b := &businessClient{t: t, owner: user.ID, app: service.New(db), db: db, previews: make(chan string, 2)}
	server, err := financemcp.New(db, financemcp.Grant{
		Owner: user.ID, DatasetID: dataset, Write: true, Expires: time.Now().Add(10 * time.Minute),
		Approve: func(ctx context.Context, preview string) bool {
			select {
			case b.previews <- preview:
				return true
			default:
				return false
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	session, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "budget-qa", Version: "1"}, nil)
	b.client, err = client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.client.Close() })
	return b
}

func (b *businessClient) call(tool string, args budgetArgs, out any) {
	b.t.Helper()
	result, err := b.client.CallTool(b.t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		b.t.Fatalf("%s: %v", tool, err)
	}
	if len(result.Content) != 1 {
		b.t.Fatalf("%s: expected one MCP result", tool)
	}
	item, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		b.t.Fatalf("%s: expected JSON text", tool)
	}
	if result.IsError {
		b.t.Fatalf("%s %v: %s", tool, args["action"], item.Text)
	}
	if err := json.Unmarshal([]byte(item.Text), out); err != nil {
		b.t.Fatalf("%s: %v", tool, err)
	}
}

func (b *businessClient) read() budgetView {
	b.t.Helper()
	var view budgetView
	b.call("budget_read", budgetArgs{}, &view)
	if view.Key == "" || view.Version == "" || len(view.Calendar.Days) != 1 {
		b.t.Fatal("missing budget snapshot")
	}
	return view
}

func (b *businessClient) change(action string, cmd budgetArgs) changeReceipt {
	b.t.Helper()
	view := b.read()
	id := uuid.New()
	cmd["command_id"] = id
	if strings.HasPrefix(action, "operation.") {
		cmd["funding_aware"] = true
		if action != "operation.create" {
			cmd["expected_version"] = view.Calendar.Version
		}
	} else {
		cmd["expected_version"] = view.Version
	}
	data, err := json.Marshal(cmd)
	if err != nil {
		b.t.Fatal(err)
	}
	args := budgetArgs{"budget_key": view.Key, "version": view.Version, "action": action, "command_json": string(data)}
	var first, replay changeReceipt
	b.call("budget_change", args, &first)
	if first.ID != id || first.Action != action || !first.Committed || first.Replay {
		b.t.Fatalf("invalid %s receipt", action)
	}
	select {
	case preview := <-b.previews:
		b.lastPreview = preview
		if !strings.Contains(preview, action) {
			b.t.Fatalf("%s missing from proposal", action)
		}
	default:
		b.t.Fatalf("%s committed without approval", action)
	}
	// Simulate losing the response. Keep the original version, not a refreshed one.
	b.call("budget_change", args, &replay)
	want := first
	want.Replay = true
	if replay != want || len(b.previews) != 0 {
		b.t.Fatalf("%s replay changed receipt or requested a second approval", action)
	}
	return first
}

func (b *businessClient) check(free, goals, total int64) budgetView {
	t := b.t
	t.Helper()
	v := b.read()
	state, err := b.app.SavingsSummary(t.Context(), b.owner)
	if err != nil {
		t.Fatal(err)
	}
	if v.Version != state.Version || v.Calendar.Version != strconv.FormatInt(state.Revision, 10) {
		t.Fatal("MCP snapshot does not match service revisions")
	}
	if !strings.Contains(b.lastPreview, fmt.Sprintf("После — свободно %d, в целях %d, всего %d", free, goals, total)) {
		t.Fatal("amounts shown for approval differ from the expected result")
	}
	r := v.Balances
	if r.Free == nil || r.Total == nil || *r.Free != free || r.InGoals != goals || *r.Total != total ||
		state.Free == nil || state.Total == nil || *state.Free != free || state.InGoals != goals || *state.Total != total {
		t.Fatalf("MCP or service disagrees with free=%d goals=%d total=%d", free, goals, total)
	}
	if len(r.Goals) != len(state.Goals) {
		t.Fatal("different goal counts")
	}
	names := make(map[uuid.UUID]string)
	for _, info := range state.GoalsInfo {
		names[info.ID] = info.Name
	}
	for _, g := range r.Goals {
		actual, ok := state.Goals[g.ID]
		if !ok || g.Name == "" || names[g.ID] != g.Name || actual.Balance != g.Balance || actual.Archived != g.Archived {
			t.Fatal("MCP goal differs from service")
		}
		delete(names, g.ID)
	}
	return v
}

func TestFinanceMCPBusinessTransfers(t *testing.T) {
	b := newBusinessClient(t)
	b.change("free.reconcile", budgetArgs{"amount": 1_000_000})
	a := b.change("goal.create", budgetArgs{"name": "Отпуск"}).Goal
	c := b.change("goal.create", budgetArgs{"name": "Ремонт"}).Goal
	if a == uuid.Nil || c == uuid.Nil || a == c {
		t.Fatal("expected two distinct goal IDs")
	}
	b.change("goal.allocate", budgetArgs{"lines": []budgetArgs{{"goal_id": a, "amount": 300_000}, {"goal_id": c, "amount": 100_000}}})
	b.check(600_000, 400_000, 1_000_000)
	b.change("goal.move", budgetArgs{"from_goal_id": a, "to_goal_id": c, "amount": 100_000})
	b.check(600_000, 400_000, 1_000_000)
	b.change("goal.return", budgetArgs{"goal_id": a, "amount": 200_000})
	b.check(800_000, 200_000, 1_000_000)
	b.change("goal.archive", budgetArgs{"goal_id": a})
	v := b.check(800_000, 200_000, 1_000_000)
	if len(v.Calendar.Days[0].Events) != 0 {
		t.Fatal("transfer became income or expense")
	}
	state, err := b.app.SavingsSummary(t.Context(), b.owner)
	if err != nil || len(state.Goals) != 2 || !state.Goals[a].Archived || state.Goals[a].Balance != 0 || state.Goals[c].Archived || state.Goals[c].Balance != 200_000 {
		t.Fatalf("wrong archive or distribution: %v", err)
	}
	snapshot, err := b.db.FinancialSnapshot(t.Context(), b.owner)
	if err != nil || len(snapshot.Transfers) != 4 || len(snapshot.Occurrences) != 0 || len(snapshot.Anchors) != 1 {
		t.Fatalf("unexpected postings: %v", err)
	}
}

func fundedBusinessClient(t *testing.T) (*businessClient, uuid.UUID) {
	t.Helper()
	b := newBusinessClient(t)
	b.change("free.reconcile", budgetArgs{"amount": 600_000})
	goal := b.change("goal.create", budgetArgs{"name": "Отпуск"}).Goal
	b.change("goal.allocate", budgetArgs{"lines": []budgetArgs{{"goal_id": goal, "amount": 200_000}}})
	b.check(400_000, 200_000, 600_000)
	return b, goal
}

func businessPlan(day, kind, comment string, amount int64, goal any) budgetArgs {
	return budgetArgs{"date": day, "kind": kind, "necessity": "REQUIRED", "comment": comment, "goal_id": goal, "category_id": nil, "amount": budgetArgs{"amount": amount, "currency": "RUB"}}
}

func businessFact(goal any) budgetArgs {
	return budgetArgs{"effective_at": time.Now().UTC().Format(time.RFC3339Nano), "goal_id": goal, "counts_toward_day_budget": false}
}

// Check both views of the same original operation. The service is called
// independently, without reusing the MCP projection or HTTP response mapper.
func (b *businessClient) singleEvent(v budgetView, id string, kind domain.EventKind, status domain.OccurrenceStatus, amount int64, plan, paid uuid.UUID) {
	t := b.t
	t.Helper()
	day := v.Calendar.Days[0]
	date, err := domain.ParseDate(day.Date)
	if err != nil {
		t.Fatal(err)
	}
	out, err := b.app.OperationDays(t.Context(), b.owner, date, date)
	if err != nil {
		t.Fatal(err)
	}
	if len(day.Events) != 1 || len(out.Days) != 1 || len(out.Days[0].Events) != 1 {
		t.Fatal("expected one operation in MCP and the service")
	}
	row, actual := day.Events[0], out.Days[0].Events[0]
	if id == "" || row.ID != id || row.Kind != string(kind) || row.Status != string(status) || row.Amount != domain.Rub(amount) || row.Planned != plan || row.Paid != paid {
		t.Fatalf("MCP lost the key, status, source or amount for %s %s", status, kind)
	}
	if actual.OperationKey().String() != id || actual.Kind != kind || actual.Status != status || actual.Amount != domain.Rub(amount) || actual.PlannedGoalID != plan || actual.FundingGoalID != paid || actual.CountsTowardDayBudget {
		t.Fatalf("service disagrees with %s %s", status, kind)
	}
}

func TestFinanceMCPBusinessGoalPurchase(t *testing.T) {
	b, goal := fundedBusinessClient(t)
	day := b.read().Calendar.Days[0].Date
	plan := businessPlan(day, "EXPENSE", "Билеты", 60_000, goal)
	operation := b.change("operation.create", budgetArgs{"plan": plan}).Operation
	check := func(status domain.OccurrenceStatus, amount, balance, forecast int64, source uuid.UUID) {
		t.Helper()
		v := b.check(400_000, balance, 400_000+balance)
		b.singleEvent(v, operation, domain.EventKindExpense, status, amount, goal, source)
		summary, err := b.app.SavingsSummary(t.Context(), b.owner)
		if err != nil || summary.Goals[goal].Balance != balance || summary.Forecasts[goal] != forecast {
			t.Fatalf("unexpected goal balance or forecast after %s: %v", status, err)
		}
		free, err := b.app.Forecast(t.Context(), b.owner)
		if err != nil || free.MoneyForLife.Amount != 400_000 || free.RequiredRemaining.Amount != 0 {
			t.Fatalf("goal expense charged to free funds: %v", err)
		}
	}
	check(domain.OccurrencePlanned, 60_000, 200_000, 140_000, uuid.Nil)
	edit := businessPlan(day, "EXPENSE", "Билеты", 50_000, goal)
	b.change("operation.edit", budgetArgs{"operation_id": operation, "range_aware": true, "plan": edit})
	check(domain.OccurrencePlanned, 50_000, 200_000, 150_000, uuid.Nil)
	b.change("operation.confirm", budgetArgs{"operation_id": operation, "fact": businessFact(goal)})
	check(domain.OccurrenceConfirmed, 50_000, 150_000, 150_000, goal)
	b.change("operation.unconfirm", budgetArgs{"operation_id": operation})
	check(domain.OccurrencePlanned, 50_000, 200_000, 150_000, uuid.Nil)
	ledger, err := b.db.FinancialSnapshot(t.Context(), b.owner)
	if err != nil || len(ledger.Occurrences) != 0 || len(ledger.Transfers) != 1 {
		t.Fatalf("unconfirm left a posting or created a refund: %v", err)
	}
}

func TestFinanceMCPBusinessIncomeAndReconciliation(t *testing.T) {
	b, goal := fundedBusinessClient(t)
	day := b.read().Calendar.Days[0].Date
	income := businessPlan(day, "INCOME", "Подработка", 100_000, nil)
	id := b.change("operation.create", budgetArgs{"plan": income, "fact": businessFact(nil)}).Operation
	before := b.check(500_000, 200_000, 700_000)
	b.singleEvent(before, id, domain.EventKindIncome, domain.OccurrenceConfirmed, 100_000, uuid.Nil, uuid.Nil)
	b.change("free.reconcile", budgetArgs{"amount": 490_000})
	after := b.check(490_000, 200_000, 690_000)
	b.singleEvent(after, id, domain.EventKindIncome, domain.OccurrenceConfirmed, 100_000, uuid.Nil, uuid.Nil)
	balance, err := b.app.GetBalance(t.Context(), b.owner)
	if err != nil || balance.Anchor.Amount.Amount != 490_000 || balance.ComputedBalance.Amount != 490_000 {
		t.Fatalf("wrong free balance or anchor: %v", err)
	}
	summary, err := b.app.SavingsSummary(t.Context(), b.owner)
	if err != nil || summary.Goals[goal].Balance != 200_000 {
		t.Fatalf("reconciliation changed goal: %v", err)
	}
	ledger, err := b.db.FinancialSnapshot(t.Context(), b.owner)
	if err != nil || len(ledger.Anchors) != 2 || len(ledger.Occurrences) != 1 || len(ledger.Transfers) != 1 {
		t.Fatalf("income or reconciliation duplicated: %v", err)
	}
}
