package httptransport

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/savings"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/google/uuid"
)

func nullableID(id uuid.UUID) any {
	if id == uuid.Nil {
		return nil
	}
	return id
}

func savingsMoney(amount *int64) any {
	if amount == nil {
		return nil
	}
	return money(*amount)
}

func savingsPlans(plans []domain.EventOccurrence) []any {
	rows := make([]any, 0, len(plans))
	for _, plan := range plans {
		row := map[string]any{
			"operation_id": plan.OperationKey().String(), "goal_id": plan.PlannedGoalID,
			"scheduled_date": plan.PlanDate().String(), "amount": money(plan.Amount.Amount),
			"necessity": plan.Necessity, "comment": plan.Comment, "category_id": plan.CategoryID,
		}
		addPlanBounds(row, plan)
		rows = append(rows, row)
	}
	return rows
}

func (h *handler) savingsState(w http.ResponseWriter, r *http.Request) {
	state, err := h.app.SavingsSummary(r.Context(), userID(r))
	if err != nil {
		respondError(w, err)
		return
	}
	status := "AVAILABLE"
	if state.Free == nil {
		status = "ANCHOR_REQUIRED"
	}
	goals := make([]any, 0, len(state.GoalsInfo))
	for _, goal := range state.GoalsInfo {
		var forecast any
		if amount, ok := state.Forecasts[goal.ID]; ok {
			forecast = money(amount)
		}
		goals = append(goals, map[string]any{
			"id": goal.ID, "name": goal.Name, "balance": money(state.Goals[goal.ID].Balance),
			"archived_at": goal.ArchivedAt, "forecast": forecast,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"as_of": state.AsOf.UTC(), "financial_date": domain.DateFromTime(state.AsOf).String(),
		"version": state.Version, "revision": strconv.FormatInt(state.Revision, 10),
		"status": status, "needs_balance_review": state.NeedsBalanceReview,
		"free": savingsMoney(state.Free), "in_goals": money(state.InGoals), "total": savingsMoney(state.Total),
		"horizon_date": state.HorizonDate.String(), "goals": goals, "plans": savingsPlans(state.Plans),
	})
}

func (h *handler) savingsPreview(w http.ResponseWriter, r *http.Request) {
	data, ok := commandBody(w, r)
	if !ok {
		return
	}
	request, err := parseSavingsPreview(data)
	if err != nil {
		respondError(w, err)
		return
	}
	value, plans, err := h.app.PreviewSavings(r.Context(), userID(r), request)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"forecast": money(value), "plans": savingsPlans(plans)})
}

func parseSavingsPreview(data []byte) (service.SavingsPreview, error) {
	var request service.SavingsPreview
	var date, goal string
	var operation *string
	if err := operationObject(data, map[string]any{
		"expected_version": &request.ExpectedVersion, "goal_id": &goal, "scheduled_date": &date,
		"amount": &request.Amount, "necessity": &request.Necessity,
	}, map[string]any{"operation_id": &operation}); err != nil {
		return request, err
	}
	id, err := requestUUID("goal_id", goal)
	if err != nil {
		return request, err
	}
	request.GoalID = id
	if operation != nil {
		key, err := domain.ParseOperationKey(*operation)
		if err != nil {
			return request, err
		}
		request.Exclude = &key
	}
	request.Date, err = domain.ParseDate(date)
	return request, err
}

func (h *handler) savingsCommand(kind savings.Kind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, ok := commandBody(w, r)
		if !ok {
			return
		}
		cmd, err := parseSavingsCommand(kind, data)
		if err != nil {
			respondError(w, err)
			return
		}
		receipt, err := h.app.ApplySavings(r.Context(), userID(r), cmd)
		if err != nil {
			respondError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"command_id": receipt.CommandID, "created_goal_id": nullableID(receipt.CreatedGoalID),
			"version": receipt.State.Version, "executed_at": receipt.State.AsOf.UTC(),
		})
	}
}

func parseSavingsCommand(kind savings.Kind, data []byte) (savings.Command, error) {
	cmd := savings.Command{Kind: kind}
	var lines []json.RawMessage
	required := map[string]any{"command_id": &cmd.ID, "expected_version": &cmd.ExpectedVersion}
	switch kind {
	case savings.KindCreate:
		required["name"] = &cmd.Name
	case savings.KindRename:
		required["goal_id"], required["name"] = &cmd.GoalID, &cmd.Name
	case savings.KindArchive, savings.KindRestore:
		required["goal_id"] = &cmd.GoalID
	case savings.KindAllocate:
		required["lines"] = &lines
	case savings.KindReturn:
		required["goal_id"], required["amount"] = &cmd.GoalID, &cmd.Amount
	case savings.KindMove:
		required["from_goal_id"], required["to_goal_id"], required["amount"] = &cmd.FromGoalID, &cmd.ToGoalID, &cmd.Amount
	case savings.KindReconcile:
		required["amount"] = &cmd.Amount
	}
	if err := operationObject(data, required, nil); err != nil {
		return cmd, err
	}
	for _, raw := range lines {
		var line savings.Line
		if err := operationObject(raw, map[string]any{"goal_id": &line.GoalID, "amount": &line.Amount}, nil); err != nil {
			return cmd, err
		}
		cmd.Lines = append(cmd.Lines, line)
	}
	return cmd, nil
}
