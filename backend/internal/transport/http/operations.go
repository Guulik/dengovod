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
		data, ok := commandBody(w, r)
		if !ok {
			return
		}
		cmd, err := ParseOperation(action, data)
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

func commandBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || !utf8.Valid(data) || !json.Valid(data) {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "malformed JSON request", "")
		return nil, false
	}
	return data, true
}

func requestUUID(field, value string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil || len(value) != 36 || id == uuid.Nil {
		return uuid.Nil, domain.Validation(field, "must be a non-zero UUID")
	}
	return id, nil
}

func ParseOperation(action string, data []byte) (domain.OperationCommand, error) {
	cmd := domain.OperationCommand{Action: action}
	var operationID string
	var plan, fact json.RawMessage
	required := map[string]any{"command_id": &cmd.CommandID}
	if action != "create" {
		required["operation_id"] = &operationID
		required["expected_version"] = &cmd.ExpectedVersion
	}
	var restore []string
	optional := map[string]any{"plan": &plan, "fact": &fact, "funding_aware": &cmd.FundingAware,
		"restore_archived_goal_ids": &restore}
	var dataset *string
	if action == "create" {
		optional["expected_dataset_id"] = &dataset
	}
	if action == "edit" {
		optional["range_aware"] = &cmd.RangeAware
	}
	if err := operationObject(data, required, optional); err != nil {
		return cmd, err
	}
	if dataset != nil {
		id, err := requestUUID("expected_dataset_id", *dataset)
		if err != nil {
			return cmd, err
		}
		cmd.ExpectedDatasetID = id
	}
	if restore != nil && !cmd.FundingAware {
		return cmd, domain.Validation("restore_archived_goal_ids", "requires funding_aware")
	}
	for _, value := range restore {
		goal, err := requestUUID("restore_archived_goal_ids", value)
		if err != nil {
			return cmd, err
		}
		cmd.RestoreArchivedGoalIDs = append(cmd.RestoreArchivedGoalIDs, goal)
	}
	var err error
	if action != "create" {
		cmd.Key, err = domain.ParseOperationKey(operationID)
		if err != nil {
			return cmd, err
		}
	}
	if plan != nil {
		cmd.Plan, err = parseOperationPlan(plan, cmd.FundingAware)
		if err != nil {
			return cmd, err
		}
	}
	if fact != nil {
		cmd.Fact, err = parseOperationFact(fact, cmd.FundingAware)
	}
	return cmd, err
}

func operationMoney(data json.RawMessage) (*domain.Money, error) {
	var m domain.Money
	err := operationObject(data, map[string]any{"amount": &m.Amount, "currency": &m.Currency}, nil)
	return &m, err
}

func parseOperationPlan(data []byte, aware bool) (*domain.OperationPlan, error) {
	var plan domain.OperationPlan
	var date string
	var category, goal, dateTo *string
	var amount, minimum json.RawMessage
	required := map[string]any{
		"date": &date, "kind": &plan.Kind, "necessity": &plan.Necessity,
		"amount": &amount, "category_id": &category, "comment": &plan.Comment,
	}
	if aware {
		required["goal_id"] = &goal
	}
	if err := operationObject(data, required, map[string]any{"date_to": &dateTo, "amount_min": &minimum}); err != nil {
		return nil, err
	}
	if goal != nil {
		id, err := requestUUID("goal_id", *goal)
		if err != nil {
			return nil, err
		}
		plan.GoalID = id
	}
	maximum, err := operationMoney(amount)
	if err != nil {
		return nil, err
	}
	plan.Amount = *maximum
	if minimum != nil {
		plan.AmountMin, err = operationMoney(minimum)
		if err != nil {
			return nil, err
		}
	}
	if dateTo != nil {
		end, err := domain.ParseDate(*dateTo)
		if err != nil {
			return nil, domain.Validation("date_to", "expected a calendar date")
		}
		plan.DateTo = &end
	}
	if category != nil {
		id, err := requestUUID("category_id", *category)
		if err != nil {
			return nil, err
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

func parseOperationFact(data []byte, aware bool) (*domain.OperationFact, error) {
	var fact domain.OperationFact
	var at string
	var amount json.RawMessage
	var goal *string
	required := map[string]any{"effective_at": &at}
	if aware {
		required["goal_id"] = &goal
	}
	if err := operationObject(data, required,
		map[string]any{"amount": &amount, "counts_toward_day_budget": &fact.CountsTowardDayBudget}); err != nil {
		return nil, err
	}
	if goal != nil {
		id, err := requestUUID("goal_id", *goal)
		if err != nil {
			return nil, err
		}
		fact.GoalID = id
	}
	parsed, err := time.Parse(time.RFC3339Nano, at)
	if err != nil || !operationTimestamp.MatchString(at) || parsed.Year() < 1 || parsed.UTC().Year() < 1 || parsed.UTC().Year() > 9999 {
		return nil, domain.Validation("effective_at", "must be an RFC3339 timestamp")
	}
	if amount != nil {
		fact.Amount, err = operationMoney(amount)
		if err != nil {
			return nil, err
		}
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
		_, isNullableString := dest.(**string)
		nullable := isNullableString && (key == "category_id" || key == "goal_id" || key == "deadline") ||
			key == "target_kopecks" || key == "monthly_kopecks"
		if err := decoder.Decode(&raw); err != nil || (!nullable && bytes.Equal(raw, []byte("null"))) {
			return domain.Validation(key, "invalid field value")
		}
		if id, ok := dest.(*uuid.UUID); ok {
			var value string
			if json.Unmarshal(raw, &value) != nil {
				return domain.Validation(key, "expected a UUID")
			}
			parsed, err := requestUUID(key, value)
			if err != nil {
				return err
			}
			*id = parsed
		} else if json.Unmarshal(raw, dest) != nil {
			return domain.Validation(key, "invalid field value")
		}
	}
	for missing := range required {
		return domain.Validation(missing, "is required")
	}
	return nil
}
