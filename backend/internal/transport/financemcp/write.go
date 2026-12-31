package financemcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/repository"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const writeHelp = `Propose ONE budget change. Only independent terminal approval can execute. Read budget_read first. Always reuse identical input on retry. command_json is a strict JSON object encoded as a string. Include a new UUID command_id. No confirmation fields. Actions:
goal.create name; goal.rename goal_id,name; goal.archive or goal.restore goal_id; goal.allocate lines [{goal_id,amount}]; goal.move from_goal_id,to_goal_id,amount; goal.return goal_id,amount; free.reconcile amount. For all of these include expected_version from budget_read.version. Amounts in integer RUB kopecks.
operation.create requires plan, optionally fact if paid. operation.edit requires plan. operation.confirm requires fact. operation.cancel, operation.restore, operation.delete and operation.unconfirm take no plan or fact. All operation commands require funding_aware:true. Except create, include operation_id and expected_version (calendar.version). For edits use range_aware:true. Optional restore_archived_goal_ids for delete,restore,unconfirm.
plan={date:YYYY-MM-DD,kind:INCOME|EXPENSE,necessity:REQUIRED|OPTIONAL,amount:{currency:RUB,amount:integer},category_id:UUID|null,goal_id:UUID|null,comment:string}. Optional date_to and amount_min (money). fact={effective_at:RFC3339,goal_id:UUID|null,counts_toward_day_budget:boolean,amount?:money}. Omit fact.amount on create. Never count goal expenses towards the day budget.`

type change struct {
	BudgetKey string `json:"budget_key"`
	Version   string `json:"version"`
	Action    string `json:"action"`
	Command   string `json:"command_json"`
}

var kinds = map[string]savings.Kind{
	"goal.create": savings.KindCreate, "goal.rename": savings.KindRename,
	"goal.allocate": savings.KindAllocate, "goal.move": savings.KindMove,
	"goal.archive": savings.KindArchive, "goal.restore": savings.KindRestore,
	"goal.return": savings.KindReturn, "free.reconcile": savings.KindReconcile,
}

type apply func(repository.AgentGuard) (repository.AgentResult, error)

func (s *session) prepare(ctx context.Context, c change) (apply, uuid.UUID, error) {
	data := []byte(c.Command)
	if c.BudgetKey != s.key || len(data) > 32*1024 || !utf8.Valid(data) || !json.Valid(data) || len(c.Version) != 64 {
		return nil, uuid.Nil, invalid
	}
	if kind, ok := kinds[c.Action]; ok {
		cmd, err := httptransport.ParseSavingsCommand(kind, data)
		if err != nil || cmd.ExpectedVersion != c.Version || cmd.Validate() != nil {
			return nil, uuid.Nil, invalid
		}
		return func(g repository.AgentGuard) (repository.AgentResult, error) {
			return s.db.AgentSavings(ctx, s.grant.Owner, cmd, g, s.app.Now)
		}, cmd.ID, nil
	}
	switch c.Action {
	case "operation.create", "operation.edit", "operation.confirm", "operation.cancel", "operation.restore", "operation.delete", "operation.unconfirm":
	default:
		return nil, uuid.Nil, invalid
	}
	cmd, err := httptransport.ParseOperation(strings.TrimPrefix(c.Action, "operation."), data)
	if err != nil || !cmd.FundingAware || cmd.ExpectedDatasetID != uuid.Nil || service.ValidateOperation(cmd) != nil {
		return nil, uuid.Nil, invalid
	}
	cmd.ExpectedDatasetID = s.grant.DatasetID
	return func(g repository.AgentGuard) (repository.AgentResult, error) {
		return s.db.AgentOperation(ctx, s.grant.Owner, cmd, g, s.app.Now)
	}, cmd.CommandID, nil
}

func stableError(err error) error {
	var de *domain.DomainError
	if errors.As(err, &de) {
		switch de.Code {
		case "COMMAND_ID_REUSED", "STALE_VERSION", "GOAL_NOT_EMPTY", "GOAL_HAS_PLANS", "PREVIEW_EXPIRED", "INSUFFICIENT_FUNDS":
			return errors.New(de.Code)
		}
	}
	return errors.New("request rejected, refresh the current budget")
}

func (s *session) write(ctx context.Context, _ *mcp.CallToolRequest, c change) (*mcp.CallToolResult, any, error) {
	if !s.grant.Write || s.grant.Approve == nil {
		return nil, nil, denied
	}
	select {
	case s.writing <- struct{}{}:
		defer func() { <-s.writing }()
	case <-ctx.Done():
		return nil, nil, denied
	}
	stop := s.app.Now().Add(2 * time.Minute)
	if s.grant.Expires.Before(stop) {
		stop = s.grant.Expires
	}
	ctx, cancel := context.WithDeadline(ctx, stop)
	defer cancel()
	if !s.authorized(ctx) {
		return nil, nil, denied
	}
	run, id, err := s.prepare(ctx, c)
	if err != nil {
		return nil, nil, invalid
	}
	guard := repository.AgentGuard{DatasetID: s.grant.DatasetID, ExpectedVersion: c.Version, Expires: stop, Preview: true}
	result, err := run(guard)
	if err != nil {
		return nil, nil, stableError(err)
	}
	if !s.authorized(ctx) {
		return nil, nil, denied
	}
	// SQLite guarantees the financial effect. A receipt is only visible to
	// the live grant that authorized the same request.
	fingerprint := sha256.Sum256([]byte(c.Action + "\x00" + c.Version + "\x00" + c.Command))
	if result.Replay {
		prior, ok := s.receipts[id]
		if !ok {
			return nil, nil, denied
		}
		if prior != fingerprint {
			return nil, nil, errors.New("COMMAND_ID_REUSED")
		}
	} else {
		preview := describe(c, result)
		if preview == "" {
			return nil, nil, invalid
		}
		if !s.grant.Approve(ctx, preview) || !s.authorized(ctx) {
			return nil, nil, denied
		}
		guard.Preview = false
		result, err = run(guard)
		if err != nil {
			return nil, nil, stableError(err)
		}
		if result.Replay {
			return nil, nil, denied
		}
		s.receipts[id] = fingerprint
	}
	if !s.authorized(ctx) {
		return nil, nil, denied
	}
	receipt := map[string]any{"command_id": id, "action": c.Action, "committed": true, "replay": result.Replay}
	if result.GoalID != uuid.Nil {
		receipt["created_goal_id"] = result.GoalID
	}
	if result.OperationID != "" {
		receipt["operation_id"] = result.OperationID
	}
	return reply(receipt)
}

// Render the parsed payload rather than raw terminal input. Quoting neutralizes
// control sequences, newlines and Unicode direction overrides in user data.
func describe(c change, r repository.AgentResult) string {
	var out strings.Builder
	fmt.Fprintf(&out, "Действие %s. Суммы в копейках. Исполнение при подтверждении.\n", c.Action)
	if e := r.Current; e.EventID != uuid.Nil {
		if e.DateTo != nil {
			fmt.Fprintf(&out, "Окно до %s\n", e.DateTo)
		}
		if e.AmountMin != nil {
			fmt.Fprintf(&out, "Минимум %d\n", e.AmountMin.Amount)
		}
		if e.PlannedAmount != nil {
			fmt.Fprintf(&out, "План %d\n", e.PlannedAmount.Amount)
		}
		if e.EffectiveAt != nil {
			fmt.Fprintf(&out, "Исполнено %s\n", e.EffectiveAt.Format(time.RFC3339Nano))
		}
		fmt.Fprintf(&out, "Исходная операция %s %s %s, план %s, сумма %d, цель плана %s, источник факта %s, комментарий %s\n", e.OperationKey(), e.Kind, e.Status, e.PlanDate(), e.Amount.Amount, e.PlannedGoalID, e.FundingGoalID, strconv.Quote(e.Comment))
	}
	var data any
	dec := json.NewDecoder(strings.NewReader(c.Command))
	dec.UseNumber()
	if dec.Decode(&data) != nil || data == nil {
		return ""
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return ""
	}
	fmt.Fprintf(&out, "Параметры %s\n", strconv.Quote(string(raw)))
	for _, entry := range []struct {
		name  string
		state savings.State
	}{{"До", r.Before}, {"После", r.After}} {
		st := entry.state
		show := func(x *int64) string {
			if x == nil {
				return "неизвестно"
			}
			return strconv.FormatInt(*x, 10)
		}
		fmt.Fprintf(&out, "%s — свободно %s, в целях %d, всего %s\n", entry.name, show(st.Free), st.InGoals, show(st.Total))
		for _, info := range st.GoalsInfo {
			goal := st.Goals[info.ID]
			label := info.ID.String()
			if info.ID == r.GoalID {
				label = "новая цель"
			}
			fmt.Fprintf(&out, "  %s %s → %d, архив %t\n", label, strconv.Quote(info.Name), goal.Balance, goal.Archived)
		}
	}
	return out.String()
}
