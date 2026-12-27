package httptransport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/domain/repository"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/google/uuid"
)

// Record only requests reaching the writer. This also detects reads of the
// owner snapshot or application clock before the transaction.
type operationProbe struct {
	repository.Store
	owner    uuid.UUID
	commands []domain.OperationCommand
}

func (p *operationProbe) UserByID(_ context.Context, id uuid.UUID) (domain.User, error) {
	if id != p.owner {
		return domain.User{}, domain.ErrNotFound
	}
	return domain.User{ID: id}, nil
}

func (p *operationProbe) ExecuteOperation(ctx context.Context, owner uuid.UUID, cmd domain.OperationCommand, clock func() time.Time) (domain.OperationReceipt, error) {
	if _, ok := ctx.Deadline(); !ok || owner != p.owner || clock == nil {
		panic("operation lost its deadline, authenticated owner or clock")
	}
	p.commands = append(p.commands, cmd)
	return domain.OperationReceipt{OperationID: cmd.Key.String(), Version: "7"}, nil
}

func sendOperationRequest(router http.Handler, method, path, bearer, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestOperationAuthenticationAndOldClients(t *testing.T) {
	probe := &operationProbe{owner: uuid.New()}
	router := NewRouter(service.New(probe))
	for _, route := range []struct{ method, path string }{
		{"GET", "events"}, {"GET", "events/id"}, {"POST", "events"}, {"PUT", "events/id"}, {"DELETE", "events/id"}, {"PUT", "events/id/occurrences/not-a-date"},
	} {
		for _, bearer := range []string{"", uuid.NewString(), probe.owner.String()} {
			want, code := http.StatusUnauthorized, "UNAUTHORIZED"
			if bearer == probe.owner.String() {
				want, code = http.StatusConflict, "CLIENT_UPDATE_REQUIRED"
			}
			w := sendOperationRequest(router, route.method, route.path, bearer, "not JSON")
			var response struct{ Error struct{ Code string } }
			if w.Code != want || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Error.Code != code {
				t.Errorf("%s %s got %d %s", route.method, route.path, w.Code, w.Body)
			}
		}
	}
	for _, action := range []string{"create", "edit", "delete", "confirm", "unconfirm", "cancel", "restore"} {
		if w := sendOperationRequest(router, "POST", "operations/"+action, "", "bad"); w.Code != http.StatusUnauthorized {
			t.Errorf("%s checked input before auth: %d", action, w.Code)
		}
	}
	if len(probe.commands) != 0 {
		t.Fatal("unexpected write")
	}
}

func TestOperationStrictCommandBoundary(t *testing.T) {
	probe := &operationProbe{owner: uuid.New()}
	app := service.New(probe)
	app.Now = func() time.Time { panic("clock read before writer") }
	router := NewRouter(app)
	command := uuid.NewString()
	category := uuid.NewString()
	create := `{"command_id":"` + command + `","plan":{"date":"2026-07-11","kind":"EXPENSE","necessity":"REQUIRED","amount":{"amount":9007199254740991,"currency":"RUB"},"category_id":"` + category + `","comment":""},"fact":{"effective_at":"2026-07-11T12:00:00.123+03:00","counts_toward_day_budget":true}}`
	send := func(action, body string, want int) {
		t.Helper()
		w := sendOperationRequest(router, "POST", "operations/"+action, probe.owner.String(), body)
		if w.Code != want {
			t.Fatalf("%s got %d %s, want %d", action, w.Code, w.Body, want)
		}
	}
	send("create", create, 200)
	if len(probe.commands) != 1 {
		t.Fatal("valid request did not reach the writer once")
	}
	cmd := probe.commands[0]
	if cmd.CommandID.String() != command || cmd.Action != "create" || cmd.Plan.Amount != domain.Rub(domain.MaxMoney) ||
		cmd.Plan.CategoryID.String() != category || !cmd.Fact.CountsTowardDayBudget ||
		cmd.Fact.EffectiveAt.Format(time.RFC3339Nano) != "2026-07-11T09:00:00.123Z" {
		t.Fatalf("unexpected command: %+v", cmd)
	}
	for _, bad := range []string{create + " {}", create + strings.Repeat(" ", 1<<20), "null", "[]", `{"command_id":"` + command + `"}`} {
		send("create", bad, 400)
	}
	for _, change := range [][2]string{
		{command, uuid.Nil.String()}, {command, "invalid"},
		{"command_id", "COMMAND_ID"}, {"command_id", `command_id":"` + command + `","command_id`},
		{`"plan":`, `"expected_version":"1","plan":`}, {`"plan":`, `"operation_id":null,"plan":`},
		{`"plan":`, `"user_id":"` + uuid.NewString() + `","plan":`},
		{`"date":`, `"recurrence":null,"date":`}, {"2026-07-11", "2026-02-29"},
		{"EXPENSE", "TRANSFER"}, {"REQUIRED", "invalid"},
		{`"category_id":"` + category + `",`, ""}, {category, "bad"},
		{`,"comment":""`, ""}, {`"comment":""`, `"comment":null`},
		{"9007199254740991", "9007199254740992"}, {"9007199254740991", "0"}, {"9007199254740991", "-1"},
		{"9007199254740991", "1.0"}, {"9007199254740991", `"10"`}, {"9007199254740991", `10,"amount":20`},
		{"RUB", "USD"}, {`,"currency":"RUB"`, ""}, {`"currency":`, `"extra":0,"currency":`},
		{"12:00", "1:00"}, {"+03:00", "+24:00"}, {".123", ".1234567891"}, {"true", "null"},
		{`"effective_at":`, `"status":"CONFIRMED","effective_at":`},
	} {
		t.Run(change[0]+"_to_"+change[1], func(t *testing.T) {
			bad := strings.Replace(create, change[0], change[1], 1)
			w := sendOperationRequest(router, "POST", "operations/create", probe.owner.String(), bad)
			if bad == create || w.Code != 400 {
				t.Errorf("expected rejection, got %d %s", w.Code, w.Body)
			}
		})
	}
	target := `"operation_id":"` + uuid.NewString() + `:2026-07-11","expected_version":"2"`
	basic := `{"command_id":"` + command + `",` + target + `}`
	withPlanAndFact := strings.Replace(create, `"plan":`, target+`,"plan":`, 1)
	for _, action := range []string{"edit", "confirm"} {
		send(action, basic, 400)
		send(action, withPlanAndFact, 400)
	}
	for _, action := range []string{"delete", "cancel", "restore", "unconfirm"} {
		send(action, withPlanAndFact, 400)
		send(action, strings.Replace(basic, `"2"`, `2`, 1), 400)
		send(action, strings.Replace(basic, `"2"`, `"-1"`, 1), 400)
		send(action, strings.Replace(basic, `"2"`, `"9223372036854775808"`, 1), 400)
		send(action, strings.Replace(basic, "2026-07-11", "2026-07-32", 1), 400)
	}
	if len(probe.commands) != 1 {
		t.Fatal("invalid request reached the writer")
	}
}
