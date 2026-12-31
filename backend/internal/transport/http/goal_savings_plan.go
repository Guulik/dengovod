package httptransport

import (
	"net/http"
	"net/url"
	"strconv"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/goalplan"
)

func goalPlanEstimate(e *goalplan.Estimate) any {
	if e == nil {
		return nil
	}
	return map[string]any{
		"start_date": e.StartDate.String(), "contributions": e.Contributions,
		"remaining_kopecks": strconv.FormatInt(e.Remaining, 10), "monthly_kopecks": progressAmount(e.Monthly), "status": e.Status,
	}
}

func (h *handler) readGoalSavingsPlan(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) != 1 || len(query["goal_id"]) != 1 {
		respondError(w, domain.Validation("goal_id", "expected one goal ID"))
		return
	}
	goal, err := requestUUID("goal_id", query.Get("goal_id"))
	if err != nil {
		respondError(w, err)
		return
	}
	plan, result, err := h.app.GoalSavingsPlan(r.Context(), userID(r), goal)
	if err != nil {
		respondError(w, err)
		return
	}
	var deadline any
	if plan.Deadline != nil {
		deadline = plan.Deadline.String()
	}
	projections := make([]any, 0, len(result.Projections))
	for _, item := range result.Projections {
		projections = append(projections, map[string]any{"months": item.Months, "amount_kopecks": strconv.FormatInt(item.Amount, 10)})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"goal_id": goal, "version": plan.Version,
		"sequence": strconv.FormatInt(plan.Sequence, 10), "target_sequence": strconv.FormatInt(plan.TargetSequence, 10),
		"today": plan.Today.String(), "created_date": plan.Created.String(), "deadline": deadline,
		"balance_kopecks": strconv.FormatInt(plan.Balance, 10), "target_kopecks": progressAmount(plan.Target), "monthly_kopecks": progressAmount(plan.Monthly),
		"projections": projections, "from_creation": goalPlanEstimate(result.FromCreation), "from_today": goalPlanEstimate(result.FromToday),
	})
}

func (h *handler) setGoalSavingsPlan(w http.ResponseWriter, r *http.Request) {
	data, ok := commandBody(w, r)
	if !ok {
		return
	}
	var c domain.GoalPlanChange
	var expected string
	if err := operationObject(data, map[string]any{
		"command_id": &c.ID, "goal_id": &c.GoalID, "expected_sequence": &expected,
		"monthly_kopecks": &c.Monthly, "deadline": &c.Deadline,
	}, nil); err != nil {
		respondError(w, err)
		return
	}
	seq, err := strconv.ParseInt(expected, 10, 64)
	if err != nil || seq < 0 || strconv.FormatInt(seq, 10) != expected {
		respondError(w, domain.Validation("expected_sequence", "invalid plan sequence"))
		return
	}
	c.Expected = seq
	saved, err := h.app.SetGoalSavingsPlan(r.Context(), userID(r), c)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"command_id": c.ID, "sequence": strconv.FormatInt(saved, 10)})
}
