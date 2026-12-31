package httptransport

import (
	"encoding/json"
	"net/http"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

func (h *handler) previewStatement(w http.ResponseWriter, r *http.Request) {
	data, ok := commandBody(w, r)
	if !ok {
		return
	}
	var text string
	if err := operationObject(data, map[string]any{"csv": &text}, nil); err != nil {
		respondError(w, err)
		return
	}
	p, err := h.app.PreviewStatement(r.Context(), userID(r), text)
	if err != nil {
		respondError(w, err)
		return
	}
	type row struct {
		Line              int             `json:"line"`
		PossibleDuplicate bool            `json:"possible_duplicate"`
		Error             *string         `json:"error"`
		Command           json.RawMessage `json:"command"`
	}
	rows := make([]row, len(p.Rows))
	for i, entry := range p.Rows {
		rows[i] = row{Line: entry.Line, PossibleDuplicate: entry.PossibleDuplicate}
		if entry.Error != "" {
			rows[i].Error = &entry.Error
		} else {
			raw, err := json.Marshal(statementCommand(entry.Command))
			if err != nil {
				respondError(w, err)
				return
			}
			if len(raw) > 1<<20 {
				msg := "Команда слишком велика для отправки. Сократите описание."
				rows[i].Error = &msg
				continue
			}
			rows[i].Command = raw
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"dataset_id": p.DatasetID, "anchor_date": p.AnchorDate.String(), "rows": rows})
}

// Emit exactly the wire shape accepted by POST /operations/create.
func statementCommand(cmd *domain.OperationCommand) map[string]any {
	p := cmd.Plan
	return map[string]any{
		"command_id": cmd.CommandID, "expected_dataset_id": cmd.ExpectedDatasetID, "funding_aware": cmd.FundingAware,
		"plan": map[string]any{
			"date": p.Date.String(), "kind": p.Kind, "necessity": p.Necessity, "comment": p.Comment,
			"amount": moneyDTO{Amount: p.Amount.Amount, Currency: p.Amount.Currency}, "category_id": nil, "goal_id": nil,
		},
		"fact": map[string]any{"effective_at": cmd.Fact.EffectiveAt, "goal_id": nil, "counts_toward_day_budget": false},
	}
}
