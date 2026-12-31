package httptransport

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"github.com/google/uuid"
)

func TestCushionHTTP(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cushion.db")
	store, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app := service.New(store)
	_, token, err := app.Login(t.Context(), "synthetic-cushion")
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(app)

	// Compare on the same independent connection to detect any committed writes.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	version := func() int64 {
		t.Helper()
		var n int64
		if err := conn.QueryRowContext(t.Context(), "PRAGMA data_version").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := version()
	post := func(bearer, body string, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/calculators/cushion", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != status || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("got HTTP %d, Cache-Control %q, want %d, no-store", rec.Code, rec.Header().Get("Cache-Control"), status)
		}
		var response map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if status != http.StatusOK {
			if len(response) != 1 || response["error"] == nil {
				t.Fatal("expected only an error")
			}
			for _, marker := range []string{"1234567", "60000000", "15000000", "9007199254740992", "9223372036854775808", "private"} {
				if strings.Contains(rec.Body.String(), marker) {
					t.Fatal("input reflected in error response")
				}
			}
		}
		return response
	}

	const example = `{"reserve_kopecks":60000000,"expenses_30d_kopecks":15000000}`
	post("", example, http.StatusUnauthorized)
	post(uuid.NewString(), example, http.StatusUnauthorized)
	post("invalid", "{", http.StatusUnauthorized)
	for _, tc := range []struct {
		body                     string
		days                     string
		current, next, remaining any
	}{
		{example, "120", 90.0, 180.0, "30000000"},
		{example, "120", 90.0, 180.0, "30000000"},
		{`{"reserve_kopecks":0,"expenses_30d_kopecks":31}`, "0", nil, 7.0, "8"},
		{`{"reserve_kopecks":9007199254740991,"expenses_30d_kopecks":1}`, "270215977642229730", 180.0, nil, nil},
		{`{"reserve_kopecks":9007199254740991,"expenses_30d_kopecks":9007199254740991}`, "30", 30.0, 90.0, "18014398509481982"},
	} {
		got := post(token, tc.body, http.StatusOK)
		want := map[string]any{"full_days": tc.days, "current_milestone": tc.current, "next_milestone": tc.next, "remaining_kopecks": tc.remaining}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	}

	for _, body := range []string{
		"", "null", "[]", "{}", "{", example + "{}", example + "x", example + strings.Repeat(" ", 1<<20),
		`{"reserve_kopecks":1234567}`, `{"expenses_30d_kopecks":1234567}`,
		`{"RESERVE_KOPECKS":1234567,"expenses_30d_kopecks":1234567}`,
		`{"reserve_kopecks":1234567,"expenses_30d_kopecks":0}`,
		`{"reserve_kopecks":1234567,"expenses_30d_kopecks":1234567,"private":1234567}`,
		`{"reserve_kopecks":1234567,"reserve_kopecks":1234567,"expenses_30d_kopecks":1234567}`,
		`{"reserve_kopecks":1234567,"expenses_30d_kopecks":1234567,"expenses_30d_kopeck\u0073":1234567}`,
	} {
		post(token, body, http.StatusBadRequest)
	}
	for _, bad := range []string{"null", "true", "[]", `"1234567"`, "-1234567", "1234567.1", "1234567e0", "9007199254740992", "9223372036854775808"} {
		post(token, `{"reserve_kopecks":`+bad+`,"expenses_30d_kopecks":1234567}`, http.StatusBadRequest)
		post(token, `{"reserve_kopecks":1234567,"expenses_30d_kopecks":`+bad+`}`, http.StatusBadRequest)
	}
	if version() != before {
		t.Fatal("calculator committed changes to the database")
	}
}
