package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/assistantaccess"
	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/google/uuid"
)

const (
	path   = "/api/integration/v1/snapshot"
	query  = "from=2026-12-18&to=2026-12-19"
	target = path + "?" + query
)

func newApp(t *testing.T) (*service.App, uuid.UUID) {
	t.Helper()
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "snapshot.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	app := service.New(store)
	app.Now = func() time.Time { return time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC) }
	owner, _, err := app.Login(t.Context(), "first")
	if err != nil {
		t.Fatal(err)
	}
	return app, owner.ID
}

func request(url string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, url, nil)
	r.Header.Set("Authorization", "Bearer synthetic")
	r.Header.Set("Origin", "https://example.org")
	return r
}

func check(t *testing.T, h http.Handler, r *http.Request, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: got %d, want %d", r.Method, r.URL.Path, w.Code, want)
	}
	if w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected headers: %v", w.Header())
	}
	if want != http.StatusOK {
		var body map[string]map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body) != 1 || len(body["error"]) != 2 ||
			body["error"]["code"] == "" || body["error"]["message"] == "" || strings.Contains(w.Body.String(), "synthetic") {
			t.Fatalf("invalid or unsafe error response for status %d", want)
		}
	}
	return w
}

func authorized(app *service.App, owner uuid.UUID) http.Handler {
	id := uuid.New()
	return NewRouter(app, func(context.Context, string) (uuid.UUID, uuid.UUID, error) {
		return owner, id, nil
	})
}

func TestSnapshotUsesOnlyAuthenticatedOwnerAndChecksEveryRequest(t *testing.T) {
	app, owner := newApp(t)
	other, uiToken, err := app.Login(t.Context(), "second")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.SetAnchor(t.Context(), owner, 12345, app.Now()); err != nil {
		t.Fatal(err)
	}
	tokenID := uuid.New()
	revoked := false
	h := NewRouter(app, func(ctx context.Context, token string) (uuid.UUID, uuid.UUID, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("authentication has no deadline")
		}
		if token != "synthetic" || revoked {
			return uuid.Nil, uuid.Nil, fmt.Errorf("synthetic: %w", assistantaccess.ErrInvalidToken)
		}
		return owner, tokenID, nil
	})
	r := request(target)
	r.Header.Set("X-Owner-ID", other.ID.String())
	r.AddCookie(&http.Cookie{Name: "owner", Value: other.ID.String()})
	w := check(t, h, r, 200)
	var s service.AssistantSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Version != 1 || !s.AsOf.Equal(app.Now()) || s.Balance.Actual == nil || s.Balance.Actual.Amount != 12345 ||
		len(s.Cashflow) != 2 || s.Capabilities.Writes || strings.Contains(w.Body.String(), "synthetic") {
		t.Fatal("incorrect owner, permissions or snapshot")
	}
	r = request(target)
	r.Header.Set("Authorization", "Bearer "+uiToken)
	check(t, h, r, 401)
	revoked = true
	check(t, h, request(target), 401)
}

func TestExactlyOneBearer(t *testing.T) {
	h := NewRouter(service.New(nil), func(context.Context, string) (uuid.UUID, uuid.UUID, error) {
		t.Fatal("malformed credentials reached authenticator")
		return uuid.Nil, uuid.Nil, nil
	})
	for _, headers := range [][]string{
		nil, {""}, {"Bearer"}, {"Bearer "}, {"Basic synthetic"}, {"Bearer  synthetic"},
		{"Bearer synthetic "}, {"Bearer synthetic\tother"}, {"Bearer synthetic,Bearer other"},
		{"Bearer synthetic", "Bearer synthetic"}, {"", "Bearer synthetic"},
	} {
		r := request(target)
		r.Header["Authorization"] = headers
		w := check(t, h, r, 401)
		if !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Bearer") {
			t.Fatal("missing bearer challenge")
		}
	}
}

func TestAuthFailsClosed(t *testing.T) {
	app, owner := newApp(t)
	check(t, NewRouter(app, nil), request(target), 503)
	check(t, authorized(nil, owner), request(target), 503)
	for _, tc := range []struct {
		owner, id uuid.UUID
		err       error
		status    int
	}{
		{owner, uuid.New(), fmt.Errorf("synthetic: %w", assistantaccess.ErrInsufficientScope), 403},
		{owner, uuid.New(), errors.New("synthetic database path"), 503},
		{owner, uuid.Nil, nil, 503},
		{uuid.Nil, uuid.New(), nil, 503},
	} {
		h := NewRouter(app, func(context.Context, string) (uuid.UUID, uuid.UUID, error) {
			return tc.owner, tc.id, tc.err
		})
		check(t, h, request(target), tc.status)
	}
	synctest.Test(t, func(t *testing.T) {
		h := NewRouter(app, func(ctx context.Context, _ string) (uuid.UUID, uuid.UUID, error) {
			<-ctx.Done()
			return owner, uuid.New(), nil
		})
		start := time.Now()
		check(t, h, request(target), 503)
		if time.Since(start) != 5*time.Second {
			t.Fatal("wrong processing deadline")
		}
	})
}

func TestOnlyExactGetRoute(t *testing.T) {
	h := NewRouter(service.New(nil), func(context.Context, string) (uuid.UUID, uuid.UUID, error) {
		t.Fatal("other routes must not authenticate")
		return uuid.Nil, uuid.Nil, nil
	})
	for _, url := range []string{"/api/v1/auth/login", "/api/v1/calendar", path + "/", path + "/../snapshot", "/api/integration/v1/%73napshot"} {
		check(t, h, request(url), 404)
	}
	for _, method := range []string{"HEAD", "PUT", "DELETE", "POST", "PATCH", "OPTIONS", "TRACE"} {
		r := request(target)
		r.Method = method
		w := check(t, h, r, 405)
		if w.Header().Get("Allow") != "GET" {
			t.Fatal("missing Allow: GET")
		}
	}
}

func TestInputOnlyFromAndTo(t *testing.T) {
	app, owner := newApp(t)
	h := authorized(app, owner)
	for _, q := range []string{
		"", "from=2026-12-18", "to=2026-12-19", "from=&to=2026-12-19",
		query + "&owner=" + owner.String(), query + "&token=synthetic", query + "&%zz", query + "&extra=1;foo",
		query + "&%66rom=2026-12-18", query + "&to=2026-12-19",
		"from=2026-12-19&to=2026-12-18", "from=2026-01-01&to=2027-01-02",
		"from=2026-02-29&to=2026-03-01", "from=2026-12-1&to=2026-12-18",
		"from=2099-12-18&to=2099-12-19",
	} {
		check(t, h, request(path+"?"+q), 400)
	}
	for _, length := range []int64{1, 0, -1} {
		r := httptest.NewRequest("GET", target, strings.NewReader("x"))
		r.Header.Set("Authorization", "Bearer synthetic")
		r.ContentLength = length
		if length == -1 {
			r.TransferEncoding = []string{"chunked"}
		}
		check(t, h, r, 400)
	}
	check(t, h, request(path+"?from=2026-01-01&to=2027-01-01"), 200)
	check(t, h, request(path+"?to=2026-12-18&from=2026-12-18"), 200)
}

func createIncome(t *testing.T, app *service.App, owner uuid.UUID) domain.FinancialEvent {
	t.Helper()
	e, err := app.CreateEvent(t.Context(), domain.FinancialEvent{
		UserID: owner, Kind: domain.EventKindIncome, Amount: domain.Rub(1),
		Recurrence: domain.RecurrenceRule{Type: domain.RecurrenceNone, StartDate: domain.CalendarDate{Year: 2026, Month: 12, Day: 19}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestOverflowIsNeverAPartialSnapshot(t *testing.T) {
	app, owner := newApp(t)
	if _, err := app.SetAnchor(t.Context(), owner, domain.MaxMoney, app.Now()); err != nil {
		t.Fatal(err)
	}
	createIncome(t, app, owner)
	w := check(t, authorized(app, owner), request(target), 409)
	if !strings.Contains(w.Body.String(), "CALCULATION_OVERFLOW") {
		t.Fatal("lost overflow code")
	}
}

func TestResponseLimitIncludesEveryByte(t *testing.T) {
	app, owner := newApp(t)
	e := createIncome(t, app, owner)
	h := authorized(app, owner)
	w := check(t, h, request(target), 200)
	e.Comment = strings.Repeat("x", service.MaxAssistantSnapshotBytes-w.Body.Len())
	if _, err := app.UpdateEvent(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	w = check(t, h, request(target), 200)
	if w.Body.Len() != service.MaxAssistantSnapshotBytes || !json.Valid(w.Body.Bytes()) {
		t.Fatal("expected a complete snapshot at the exact byte limit")
	}
	e.Comment += "x"
	if _, err := app.UpdateEvent(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	w = check(t, h, request(target), 400)
	if !strings.Contains(w.Body.String(), "reduce the range") {
		t.Fatal("missing instruction for oversized snapshot")
	}
}

func TestReadUnavailable(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "unavailable.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	check(t, authorized(service.New(store), uuid.New()), request(target), 503)
}

func TestSeparateAuthorizationAndTokenQuotas(t *testing.T) {
	app, owner := newApp(t)
	first, second := uuid.New(), uuid.New()
	h := NewRouter(app, func(ctx context.Context, token string) (uuid.UUID, uuid.UUID, error) {
		switch token {
		case "synthetic":
			return owner, first, nil
		case "second":
			return owner, second, nil
		default:
			return uuid.Nil, uuid.Nil, assistantaccess.ErrInvalidToken
		}
	})
	for i := range 31 {
		r := request(target)
		r.Header.Del("Authorization")
		if i%2 == 0 {
			r.Header.Set("Authorization", "Bearer "+uuid.NewString())
		}
		if i < 30 {
			check(t, h, r, 401)
		} else {
			check(t, h, r, 429)
		}
	}
	for range 60 {
		check(t, h, request(target), 200)
	}
	check(t, h, request(target), 429)
	r := request(target)
	r.Header.Set("Authorization", "Bearer second")
	check(t, h, r, 200)
}

func TestQueryWireLimit(t *testing.T) {
	app, owner := newApp(t)
	h := authorized(app, owner)
	// Empty query segments are ignored by net/url but count on the wire.
	padded := target + strings.Repeat("&", 256-len(query))
	check(t, h, request(padded), 200)
	check(t, h, request(padded+"&"), 400)
}

func TestSnapshotRequestCancellation(t *testing.T) {
	app, owner := newApp(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	now := app.Now()
	app.Now = func() time.Time {
		cancel()
		return now
	}
	check(t, authorized(app, owner), request(target).WithContext(ctx), 503)
}

func TestNoPanicDetailsOnAuthFailure(t *testing.T) {
	h := NewRouter(service.New(nil), func(context.Context, string) (uuid.UUID, uuid.UUID, error) {
		panic("synthetic authorization failure")
	})
	check(t, h, request(target), 503)
}
