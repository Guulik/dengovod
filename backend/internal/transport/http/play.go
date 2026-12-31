package httptransport

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/play"
)

func (h *handler) getPlay(w http.ResponseWriter, r *http.Request) {
	state, flags, err := h.app.PlayState(r.Context(), userID(r))
	if err != nil {
		respondError(w, err)
		return
	}
	badges := make([]any, 0, len(state.Badges))
	for _, b := range state.Badges {
		badges = append(badges, map[string]any{"kind": b.Kind, "goal_id": b.GoalID, "earned_at": b.EarnedAt.In(domain.Moscow)})
	}
	challenges := make([]any, 0, len(state.Challenges))
	for _, c := range state.Challenges {
		row := map[string]any{"kind": c.Kind, "goal_id": c.GoalID}
		if state.Enabled && flags.Challenges && !state.FinanceUnavailable {
			row["deadline"], row["target_kopecks"] = c.Deadline, progressAmount(c.Target)
			row["initial_days"], row["extra_days"] = c.InitialDays, c.ExtraDays
			row["current_days"], row["status"] = c.CurrentDays, c.Status
		}
		challenges = append(challenges, row)
	}
	response := map[string]any{
		"version": state.Version, "financial_version": state.FinancialVersion, "today": state.Today.String(),
		"available": flags, "enabled": state.Enabled, "boss_goal_id": state.BossGoalID,
		"badges": badges, "challenges": challenges,
	}
	if state.FinanceUnavailable {
		response["finance_unavailable"] = true
	}
	if state.BadgeError {
		response["badge_error"] = true
	}
	writeJSON(w, http.StatusOK, response)
}

func (h *handler) postPlay(w http.ResponseWriter, r *http.Request) {
	data, ok := commandBody(w, r)
	if !ok {
		return
	}
	cmd, err := parsePlay(data)
	if err != nil {
		respondError(w, err)
		return
	}
	version, err := h.app.ApplyPlay(r.Context(), userID(r), cmd)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"command_id": cmd.ID, "version": version})
}

func parsePlay(data []byte) (play.Command, error) {
	var cmd play.Command
	// Select the shape first. The strict pass below still rejects duplicate,
	// unknown, case-mismatched and null fields including the discriminator.
	var tag struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(data, &tag) != nil {
		return cmd, domain.Validation("action", "invalid play command")
	}
	var sequence string
	required := map[string]any{"command_id": &cmd.ID, "action": &cmd.Action, "expected_version": &cmd.ExpectedVersion}
	switch tag.Action {
	case "boss", "save", "runway":
		required["goal_id"] = &cmd.GoalID
		required["expected_financial_version"] = &cmd.FinancialVersion
		if tag.Action == "runway" {
			required["extra_days"] = &cmd.ExtraDays
		} else {
			required["expected_target_sequence"] = &sequence
			if tag.Action == "save" {
				required["deadline"] = &cmd.Deadline
			}
		}
	}
	if err := operationObject(data, required, nil); err != nil {
		return cmd, err
	}
	if cmd.Action == "save" || cmd.Action == "boss" {
		seq, err := strconv.ParseInt(sequence, 10, 64)
		if err != nil || seq < 0 || strconv.FormatInt(seq, 10) != sequence {
			return cmd, domain.Validation("expected_target_sequence", "invalid target sequence")
		}
		cmd.TargetSequence = seq
	}
	return cmd, nil
}
