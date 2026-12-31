package httptransport_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"testing/fstest"
	"time"

	pc "github.com/alshatilov/dengovod/backend/internal/productioncalendar"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
)

func dv7Problem(t *testing.T, value map[string]json.RawMessage, want string) {
	t.Helper()
	problem := businessField[map[string]json.RawMessage](t, value, "error")
	if code := businessField[string](t, problem, "code"); code != want {
		t.Fatalf("error code: got %q, want %q", code, want)
	}
	for _, key := range []string{"days", "months"} {
		if _, present := value[key]; present {
			t.Fatalf("error response includes partial calendar %s", key)
		}
	}
}

func dv7FixtureFS(t *testing.T) fstest.MapFS {
	t.Helper()
	source := os.DirFS("../../productioncalendar/data")
	result := fstest.MapFS{}
	if err := fs.WalkDir(source, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(source, path)
		if err != nil {
			return err
		}
		result[path] = &fstest.MapFile{Data: data}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return result
}

func dv7APIWithFS(t *testing.T, source fs.FS) businessAPI {
	t.Helper()
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "dv7-provider.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	app := service.New(store, service.WithProductionCalendar(pc.NewProvider(source)))
	now := time.Date(2026, 7, 11, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	return businessAPI{t: t, router: httptransport.NewHistoricalRouter(app), now: &now}
}

func dv7SHA256(t *testing.T, value string) {
	t.Helper()
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != 32 {
		t.Fatalf("not a SHA-256 digest: %q, err=%v", value, err)
	}
}

// Exact raw-byte hashes approved in docs/delivery/DV7-SOURCES.md. These must
// never be regenerated from the implementation under test.
var dv7ApprovedSourceSHA = map[int]string{
	2024: "1959230340ff75d3186126fe8140b3ca5aef981aa078113270affc7e7683d548",
	2025: "fa53fb784c8394afe65d997cb6f543c25b78746fe5c9fd354adbc925753cdcce",
	2026: "6126ba27b6fc85835122ee029c164e9f93ae2f8927f7e0a22c7fbd4c83f8c852",
	2027: "0477d82967468c8f1948a791209acde120dbea6814ddf5fc63869eade6be2598",
}

// This checks structural consistency without using a production normalizer or
// counting helper. Independent literal business oracles are asserted below.
func dv7CheckYearDTO(t *testing.T, value map[string]json.RawMessage, year int) map[string]string {
	t.Helper()
	if businessField[string](t, value, "country") != "RU" || businessField[string](t, value, "schedule") != "FIVE_DAY" ||
		businessField[int](t, value, "year") != year || businessField[string](t, value, "status") != "VERIFIED" {
		t.Fatalf("wrong calendar identity or verification: %v", value)
	}
	revision := businessField[string](t, value, "revision")
	if len(revision) != len("sha256:")+64 || revision[:len("sha256:")] != "sha256:" {
		t.Fatalf("invalid revision: %q", revision)
	}
	dv7SHA256(t, revision[len("sha256:"):])
	source := businessField[map[string]json.RawMessage](t, value, "source")
	if businessField[string](t, source, "name") != "XMLCalendar" {
		t.Fatalf("unexpected source: %s", value["source"])
	}
	sourceURL, err := url.Parse(businessField[string](t, source, "url"))
	if err != nil || sourceURL.Host == "" || (sourceURL.Scheme != "http" && sourceURL.Scheme != "https") {
		t.Fatalf("invalid source URL: %s", source["url"])
	}
	if _, err := time.Parse(time.RFC3339, businessField[string](t, source, "retrieved_at")); err != nil {
		t.Fatalf("invalid retrieved_at: %v", err)
	}
	dv7SHA256(t, businessField[string](t, source, "sha256"))
	if got := businessField[string](t, source, "sha256"); got != dv7ApprovedSourceSHA[year] {
		t.Fatalf("year %d source is not the independently reviewed raw bytes: %s", year, got)
	}
	if sourceDate := businessField[*string](t, source, "source_date"); sourceDate != nil {
		if parsed, err := time.Parse("2006-01-02", *sourceDate); err != nil || parsed.Year() < 1 {
			t.Fatalf("invalid source_date: %q", *sourceDate)
		}
	}
	days := businessField[[]map[string]json.RawMessage](t, value, "days")
	wantDays := 365
	if year == 2024 {
		wantDays = 366
	}
	if len(days) != wantDays {
		t.Fatalf("year %d contains %d days, want %d", year, len(days), wantDays)
	}
	result := make(map[string]string, len(days))
	var working, shortened [13]int
	first := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, day := range days {
		date := businessField[string](t, day, "date")
		wantDate := first.AddDate(0, 0, i).Format("2006-01-02")
		if date != wantDate {
			t.Fatalf("year %d day %d: got %q, want %q (missing, duplicate or unsorted date)", year, i, date, wantDate)
		}
		typeName := businessField[string](t, day, "type")
		month := int(first.AddDate(0, 0, i).Month())
		switch typeName {
		case "WORKING":
			working[month]++
		case "SHORTENED":
			working[month]++
			shortened[month]++
		case "DAY_OFF", "HOLIDAY":
		default:
			t.Fatalf("unknown day type %q on %s", typeName, date)
		}
		_ = businessField[*string](t, day, "holiday_title")
		if from := businessField[*string](t, day, "transferred_from"); from != nil {
			parsed, err := time.Parse("2006-01-02", *from)
			if err != nil || parsed.Year() != year {
				t.Fatalf("invalid same-year transfer on %s: %q", date, *from)
			}
		}
		result[date] = typeName
	}
	months := businessField[[]map[string]json.RawMessage](t, value, "months")
	if len(months) != 12 {
		t.Fatalf("year %d has %d month records", year, len(months))
	}
	seen := make(map[int]bool)
	for _, month := range months {
		number := businessField[int](t, month, "month")
		if number < 1 || number > 12 || seen[number] {
			t.Fatalf("invalid or duplicate month: %d", number)
		}
		seen[number] = true
		if businessField[int](t, month, "working_days") != working[number] || businessField[int](t, month, "shortened_days") != shortened[number] {
			t.Fatalf("month %d norms disagree with day types: %v", number, month)
		}
	}
	wantWorking, wantShortened := 247, 4
	if year == 2024 {
		wantWorking, wantShortened = 248, 5
	}
	var totalWorking, totalShortened int
	for month := 1; month <= 12; month++ {
		totalWorking += working[month]
		totalShortened += shortened[month]
	}
	if totalWorking != wantWorking || totalShortened != wantShortened {
		t.Fatalf("year %d literal annual norm: working=%d shortened=%d, want %d/%d", year, totalWorking, totalShortened, wantWorking, wantShortened)
	}
	return result
}

func dv7Norm(t *testing.T, value map[string]json.RawMessage, month, want int) {
	t.Helper()
	for _, item := range businessField[[]map[string]json.RawMessage](t, value, "months") {
		if businessField[int](t, item, "month") == month {
			if got := businessField[int](t, item, "working_days"); got != want {
				t.Fatalf("month %d working norm: got %d want literal oracle %d", month, got, want)
			}
			return
		}
	}
	t.Fatalf("month %d missing", month)
}

func dv7WorkingDates(t *testing.T, types map[string]string, prefix string, want []int) {
	t.Helper()
	var got []int
	for day := 1; day <= 31; day++ {
		switch types[fmt.Sprintf("%s-%02d", prefix, day)] {
		case "WORKING", "SHORTENED":
			got = append(got, day)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s working dates: got %v, want independently pinned %v", prefix, got, want)
	}
}

func TestBusinessDV7CatalogContainsInitialVerifiedYears(t *testing.T) {
	api := newBusinessAPI(t)
	token := api.login(t.Name())
	value := api.call(http.MethodGet, "/production-calendar", token, nil, http.StatusOK)
	got := businessField[[]int](t, value, "available_years")
	if !reflect.DeepEqual(got, []int{2024, 2025, 2026, 2027}) {
		t.Fatalf("initial verified year catalogue: %v", got)
	}
}

func TestBusinessDV7PublishedYearsHaveCompleteDTOAndLiteralNorms(t *testing.T) {
	for _, year := range []int{2024, 2025, 2026, 2027} {
		t.Run(fmt.Sprint(year), func(t *testing.T) {
			api := newBusinessAPI(t)
			token := api.login(t.Name())
			value := api.call(http.MethodGet, fmt.Sprintf("/production-calendar/%d", year), token, nil, http.StatusOK)
			types := dv7CheckYearDTO(t, value, year)
			controls := map[string]string{}
			switch year {
			case 2024:
				dv7Norm(t, value, 2, 20)
				dv7WorkingDates(t, types, "2024-02", []int{1, 2, 5, 6, 7, 8, 9, 12, 13, 14, 15, 16, 19, 20, 21, 22, 26, 27, 28, 29})
				controls = map[string]string{"2024-02-22": "SHORTENED", "2024-02-23": "HOLIDAY", "2024-02-29": "WORKING", "2024-04-27": "WORKING", "2024-11-02": "SHORTENED", "2024-12-28": "WORKING"}
			case 2025:
				controls = map[string]string{"2025-11-01": "SHORTENED", "2025-11-02": "DAY_OFF", "2025-11-03": "DAY_OFF", "2025-11-04": "HOLIDAY"}
			case 2026:
				dv7Norm(t, value, 1, 15)
				dv7Norm(t, value, 2, 19)
				dv7WorkingDates(t, types, "2026-01", []int{12, 13, 14, 15, 16, 19, 20, 21, 22, 23, 26, 27, 28, 29, 30})
				dv7WorkingDates(t, types, "2026-02", []int{2, 3, 4, 5, 6, 9, 10, 11, 12, 13, 16, 17, 18, 19, 20, 24, 25, 26, 27})
				controls = map[string]string{"2026-01-07": "HOLIDAY", "2026-01-09": "DAY_OFF", "2026-04-30": "SHORTENED"}
			case 2027:
				controls = map[string]string{"2027-01-07": "HOLIDAY", "2027-02-20": "SHORTENED", "2027-02-22": "DAY_OFF", "2027-11-05": "DAY_OFF", "2027-12-31": "DAY_OFF"}
			}
			for date, want := range controls {
				if got := types[date]; got != want {
					t.Errorf("%s: got %q, want independently pinned %q", date, got, want)
				}
			}
		})
	}
}

func TestBusinessDV7CalendarEndpointsRequireAuthentication(t *testing.T) {
	api := newBusinessAPI(t)
	for _, token := range []string{"", "invalid", "11111111-1111-4111-8111-111111111111"} {
		for _, path := range []string{"/production-calendar", "/production-calendar/2026", "/production-calendar/2028", "/production-calendar/0000"} {
			value := api.call(http.MethodGet, path, token, nil, http.StatusUnauthorized)
			dv7Problem(t, value, "UNAUTHORIZED")
		}
	}
}

func TestBusinessDV7InvalidAndUnavailableYearsNeverFallBack(t *testing.T) {
	for _, test := range []struct {
		year string
		code int
		err  string
	}{
		{"202", 400, "VALIDATION_ERROR"}, {"02026", 400, "VALIDATION_ERROR"}, {"2026x", 400, "VALIDATION_ERROR"},
		{"0000", 400, "VALIDATION_ERROR"}, {"-001", 400, "VALIDATION_ERROR"}, {"2e03", 400, "VALIDATION_ERROR"},
		{"2026.0", 400, "VALIDATION_ERROR"}, {"%202026", 400, "VALIDATION_ERROR"},
		{"0001", 404, "PRODUCTION_CALENDAR_YEAR_UNAVAILABLE"}, {"2023", 404, "PRODUCTION_CALENDAR_YEAR_UNAVAILABLE"},
		{"2028", 404, "PRODUCTION_CALENDAR_YEAR_UNAVAILABLE"}, {"9999", 404, "PRODUCTION_CALENDAR_YEAR_UNAVAILABLE"},
	} {
		t.Run(test.year, func(t *testing.T) {
			api := newBusinessAPI(t)
			token := api.login(t.Name())
			value := api.call(http.MethodGet, "/production-calendar/"+test.year, token, nil, test.code)
			dv7Problem(t, value, test.err)
		})
	}
}

func TestBusinessDV7SharedCalendarReadsPreservePrivateFinancialState(t *testing.T) {
	api := newBusinessAPI(t)
	owner, other := api.login("dv7-owner"), api.login("dv7-other")
	api.settings(owner, 40_000, "CUSTOM_DATE", "2026-07-12")
	api.anchor(owner, 1_000_000, "2026-07-11T08:00:00Z")
	api.create(owner, "EXPENSE", "2026-07-12", 150_001)
	paths := []string{"/settings", "/events", "/categories", "/day-cost-overrides", "/balance", "/forecast", "/calendar?from=2026-07-11&to=2026-07-12"}
	before := make(map[string]map[string]json.RawMessage)
	for _, path := range paths {
		before[path] = api.call(http.MethodGet, path, owner, nil, http.StatusOK)
	}
	for _, path := range []string{"/production-calendar", "/production-calendar/2024", "/production-calendar/2025", "/production-calendar/2026", "/production-calendar/2027"} {
		a := api.call(http.MethodGet, path, owner, nil, http.StatusOK)
		b := api.call(http.MethodGet, path, other, nil, http.StatusOK)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("shared calendar depends on user's financial profile: %s", path)
		}
	}
	api.call(http.MethodGet, "/balance", other, nil, http.StatusConflict)
	for _, path := range paths {
		after := api.call(http.MethodGet, path, owner, nil, http.StatusOK)
		if !reflect.DeepEqual(before[path], after) {
			t.Fatalf("calendar read changed private financial response %s", path)
		}
	}
}

func TestBusinessDV7ManualSalaryPersistsWhenCalendarYearIsUnavailable(t *testing.T) {
	api := newBusinessAPI(t)
	token := api.login(t.Name())
	missing := api.call(http.MethodGet, "/production-calendar/2028", token, nil, http.StatusNotFound)
	dv7Problem(t, missing, "PRODUCTION_CALENDAR_YEAR_UNAVAILABLE")
	categories := api.call(http.MethodGet, "/categories", token, nil, http.StatusOK)
	var salaryID string
	for _, category := range businessField[[]map[string]json.RawMessage](t, categories, "categories") {
		if systemCode := businessField[*string](t, category, "system_code"); systemCode != nil && *systemCode == "SALARY" {
			salaryID = businessField[string](t, category, "id")
		}
	}
	if salaryID == "" {
		t.Fatal("system SALARY category missing")
	}
	input := businessEvent(123_456, "2026-07-10")
	input["kind"], input["category_id"], input["comment"] = "INCOME", salaryID, ""
	created := api.call(http.MethodPost, "/events", token, input, http.StatusCreated)
	read := api.call(http.MethodGet, "/events/"+businessField[string](t, created, "id"), token, nil, http.StatusOK)
	businessMoney(t, read, "amount", 123_456)
	if businessField[string](t, read, "comment") != "" || businessField[string](t, read, "category_id") != salaryID {
		t.Fatal("manual salary changed category or materialized a display title into the comment")
	}
}

func TestBusinessDV7PublishedYearIsIndependentOfClockAndRepeatedReads(t *testing.T) {
	api := newBusinessAPI(t)
	token := api.login(t.Name())
	before := api.call(http.MethodGet, "/production-calendar/2026", token, nil, http.StatusOK)
	for _, now := range []string{"2024-02-28T20:59:59Z", "2024-02-28T21:00:00Z", "2027-12-31T21:00:00Z"} {
		api.at(now)
		after := api.call(http.MethodGet, "/production-calendar/2026", token, nil, http.StatusOK)
		if !reflect.DeepEqual(before, after) || !bytes.Equal(before["revision"], after["revision"]) {
			t.Fatalf("published 2026 calendar/provenance changed with app.Now=%s", now)
		}
	}
}

func TestBusinessDV7DamagedYearDoesNotDisableHealthyYearsOrFinancialAPI(t *testing.T) {
	for _, mode := range []string{"checksum", "manifest", "unverified"} {
		t.Run(mode, func(t *testing.T) {
			source := dv7FixtureFS(t)
			wantStatus, wantError := http.StatusServiceUnavailable, "PRODUCTION_CALENDAR_UNAVAILABLE"
			switch mode {
			case "checksum":
				path := "objects/" + dv7ApprovedSourceSHA[2026] + ".xml"
				data, err := fs.ReadFile(source, path)
				if err != nil {
					t.Fatal(err)
				}
				source[path] = &fstest.MapFile{Data: append(append([]byte(nil), data...), '\n')}
			case "manifest":
				source["published/2026.json"] = &fstest.MapFile{Data: []byte(`{"year":`)}
			case "unverified":
				data, err := fs.ReadFile(source, "published/2026.json")
				if err != nil {
					t.Fatal(err)
				}
				var manifest map[string]any
				if err := json.Unmarshal(data, &manifest); err != nil {
					t.Fatal(err)
				}
				manifest["status"], manifest["verification"] = "CANDIDATE", nil
				encoded, err := json.Marshal(manifest)
				if err != nil {
					t.Fatal(err)
				}
				source["published/2026.json"] = &fstest.MapFile{Data: encoded}
				wantStatus, wantError = http.StatusNotFound, "PRODUCTION_CALENDAR_YEAR_UNAVAILABLE"
			}
			api := dv7APIWithFS(t, source)
			token := api.login(t.Name())
			api.anchor(token, 1_000_000, "2026-07-11T08:00:00Z")
			bad := api.call(http.MethodGet, "/production-calendar/2026", token, nil, wantStatus)
			dv7Problem(t, bad, wantError)
			catalogue := api.call(http.MethodGet, "/production-calendar", token, nil, http.StatusOK)
			if got := businessField[[]int](t, catalogue, "available_years"); !reflect.DeepEqual(got, []int{2024, 2025, 2027}) {
				t.Fatalf("damaged/unverified year remained in catalogue: %v", got)
			}
			healthy := api.call(http.MethodGet, "/production-calendar/2024", token, nil, http.StatusOK)
			dv7CheckYearDTO(t, healthy, 2024)
			api.balance(token, 1_000_000)
			id := api.create(token, "INCOME", "2026-07-11", 12_345)
			api.call(http.MethodGet, "/events/"+id, token, nil, http.StatusOK)
			api.occurrence(token, id, "2026-07-11", map[string]any{"status": "CONFIRMED"}, http.StatusOK)
			api.balance(token, 1_012_345)
		})
	}
}

func TestBusinessDV7CatalogueReflectsLocalVerifiedFilesInsteadOfHardcodedYears(t *testing.T) {
	source := dv7FixtureFS(t)
	delete(source, "published/2025.json")
	delete(source, "published/2026.json")
	api := dv7APIWithFS(t, source)
	token := api.login(t.Name())
	value := api.call(http.MethodGet, "/production-calendar", token, nil, http.StatusOK)
	if got := businessField[[]int](t, value, "available_years"); !reflect.DeepEqual(got, []int{2024, 2027}) {
		t.Fatalf("catalogue ignored the actual local provider: %v", got)
	}
	missing := api.call(http.MethodGet, "/production-calendar/2026", token, nil, http.StatusNotFound)
	dv7Problem(t, missing, "PRODUCTION_CALENDAR_YEAR_UNAVAILABLE")
}

func TestBusinessDV7CandidateDirectoryIsNotAPIPublication(t *testing.T) {
	source := dv7FixtureFS(t)
	data, err := fs.ReadFile(source, "published/2026.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["status"], manifest["verification"] = "CANDIDATE", nil
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, year := range []int{2024, 2025, 2026, 2027} {
		delete(source, fmt.Sprintf("published/%d.json", year))
	}
	source["candidates/2026.json"] = &fstest.MapFile{Data: encoded}
	api := dv7APIWithFS(t, source)
	token := api.login(t.Name())
	catalogue := api.call(http.MethodGet, "/production-calendar", token, nil, http.StatusOK)
	if !bytes.Equal(catalogue["available_years"], []byte("[]")) {
		t.Fatalf("unverified candidate leaked into catalogue: %s", catalogue["available_years"])
	}
	missing := api.call(http.MethodGet, "/production-calendar/2026", token, nil, http.StatusNotFound)
	dv7Problem(t, missing, "PRODUCTION_CALENDAR_YEAR_UNAVAILABLE")
	api.create(token, "INCOME", "2026-07-11", 123_456)
}
