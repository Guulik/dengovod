package httptransport

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/google/uuid"
)

func (h *handler) operation(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil || !utf8.Valid(data) || !json.Valid(data) {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", "malformed JSON request", "")
			return
		}
		cmd, err := parseOperation(action, data)
		if err != nil {
			respondError(w, err)
			return
		}
		receipt, err := h.app.ExecuteOperation(r.Context(), userID(r), cmd)
		if err != nil {
			respondError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, receipt)
	}
}

func parseOperation(action string, data []byte) (domain.OperationCommand, error) {
	cmd := domain.OperationCommand{Action: action}
	var commandID, operationID string
	var plan, fact json.RawMessage
	required := map[string]any{"command_id": &commandID}
	if action != "create" {
		required["operation_id"] = &operationID
		required["expected_version"] = &cmd.ExpectedVersion
	}
	if err := operationObject(data, required, map[string]any{"plan": &plan, "fact": &fact}); err != nil {
		return cmd, err
	}
	id, err := uuid.Parse(commandID)
	if err != nil || len(commandID) != 36 {
		return cmd, domain.Validation("command_id", "must be a UUID")
	}
	cmd.CommandID = id
	if action != "create" {
		cmd.Key, err = domain.ParseOperationKey(operationID)
		if err != nil {
			return cmd, err
		}
	}
	if plan != nil {
		cmd.Plan, err = parseOperationPlan(plan)
		if err != nil {
			return cmd, err
		}
	}
	if fact != nil {
		cmd.Fact, err = parseOperationFact(fact)
	}
	return cmd, err
}

func parseOperationPlan(data []byte) (*domain.OperationPlan, error) {
	var plan domain.OperationPlan
	var date string
	var category *string
	var amount json.RawMessage
	if err := operationObject(data, map[string]any{
		"date": &date, "kind": &plan.Kind, "necessity": &plan.Necessity,
		"amount": &amount, "category_id": &category, "comment": &plan.Comment,
	}, nil); err != nil {
		return nil, err
	}
	if err := operationObject(amount, map[string]any{
		"amount": &plan.Amount.Amount, "currency": &plan.Amount.Currency,
	}, nil); err != nil {
		return nil, err
	}
	if category != nil {
		id, err := uuid.Parse(*category)
		if err != nil || len(*category) != 36 || id == uuid.Nil {
			return nil, domain.Validation("category_id", "must be a UUID or null")
		}
		plan.CategoryID = &id
	}
	parsed, err := domain.ParseDate(date)
	if err != nil {
		return nil, err
	}
	plan.Date = parsed
	return &plan, nil
}

// time.Parse alone accepts a single digit hour, a comma before fractions,
// invalid zone offsets and precision that would silently be truncated.
var operationTimestamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func parseOperationFact(data []byte) (*domain.OperationFact, error) {
	var fact domain.OperationFact
	var at string
	if err := operationObject(data, map[string]any{"effective_at": &at},
		map[string]any{"counts_toward_day_budget": &fact.CountsTowardDayBudget}); err != nil {
		return nil, err
	}
	parsed, err := time.Parse(time.RFC3339Nano, at)
	if err != nil || !operationTimestamp.MatchString(at) || parsed.Year() < 1 || parsed.UTC().Year() < 1 || parsed.UTC().Year() > 9999 {
		return nil, domain.Validation("effective_at", "must be an RFC3339 timestamp")
	}
	fact.EffectiveAt = parsed.UTC()
	return &fact, nil
}

// The input has already passed json.Valid. Consume each allowed key once,
// including nested values. Struct decoding alone accepts duplicate keys,
// case-insensitive field names and null for scalar fields.
func operationObject(data []byte, required, optional map[string]any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return domain.Validation("", "expected a JSON object")
	}
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return domain.Validation("", "invalid JSON field")
		}
		dest := required[key]
		if dest == nil {
			dest = optional[key]
		}
		if dest == nil {
			return domain.Validation("", "unknown or duplicate field")
		}
		delete(required, key)
		delete(optional, key)
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil || (key != "category_id" && bytes.Equal(raw, []byte("null"))) || json.Unmarshal(raw, dest) != nil {
			return domain.Validation(key, "invalid field value")
		}
	}
	for missing := range required {
		return domain.Validation(missing, "is required")
	}
	return nil
}
