package httptransport

import (
	"context"
	"encoding/json"
	"github.com/alshatilov/dengovod/backend/internal/productioncalendar"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestProductionCalendarHTTPContractAuthorizationAndDamageIsolation(t *testing.T) {
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app := service.New(store)
	_, token, err := app.Login(context.Background(), "calendar-own-http")
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(app)
	call := func(path, identity string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/v1"+path, nil)
		if identity != "" {
			r.Header.Set("Authorization", "Bearer "+identity)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("GET %s: %d %s want %d", path, w.Code, w.Body.String(), want)
		}
		return w
	}
	for _, path := range []string{"/production-calendar", "/production-calendar/2026"} {
		call(path, "", http.StatusUnauthorized)
	}
	catalog := call("/production-calendar", token, http.StatusOK)
	var years struct {
		Years []int `json:"available_years"`
	}
	if err = json.Unmarshal(catalog.Body.Bytes(), &years); err != nil || len(years.Years) != 4 {
		t.Fatalf("catalog: %s %v", catalog.Body.String(), err)
	}
	response := call("/production-calendar/2026", token, http.StatusOK)
	var c productioncalendar.Calendar
	if err = json.Unmarshal(response.Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	if c.Year != 2026 || c.Status != "VERIFIED" || c.Months[0].WorkingDays != 15 || len(c.Days) != 365 || len(c.Months) != 12 || c.Source.Name != "XMLCalendar" || c.Revision == "" {
		t.Fatalf("incomplete contract: %+v", c)
	}
	for _, text := range []string{"202", "02026", "0000", "abcd", "-001"} {
		w := call("/production-calendar/"+text, token, http.StatusBadRequest)
		if !json.Valid(w.Body.Bytes()) {
			t.Fatal("non-JSON validation error")
		}
	}
	w := call("/production-calendar/2030", token, http.StatusNotFound)
	var problem struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	json.Unmarshal(w.Body.Bytes(), &problem)
	if problem.Error.Code != "PRODUCTION_CALENDAR_YEAR_UNAVAILABLE" {
		t.Fatalf("missing year: %s", w.Body.String())
	}
	damaged := productioncalendar.NewProvider(fstest.MapFS{"published/2026.json": {Data: []byte("invalid")}})
	router = NewRouter(service.New(store, service.WithProductionCalendar(damaged)))
	w = call("/production-calendar/2026", token, http.StatusServiceUnavailable)
	json.Unmarshal(w.Body.Bytes(), &problem)
	if problem.Error.Code != "PRODUCTION_CALENDAR_UNAVAILABLE" {
		t.Fatalf("damaged year: %s", w.Body.String())
	}
	call("/production-calendar", token, http.StatusOK)
	call("/calendar?from=2026-07-10&to=2026-07-10", token, http.StatusOK)
	call("/settings", token, http.StatusOK)
}
