package productioncalendar

import (
	"context"
	"fmt"
	"io/fs"
	"reflect"
	"strings"
	"testing"
)

func rawFixture(t *testing.T, year int) []byte {
	t.Helper()
	source, _ := fs.Sub(embedded, "data")
	data, err := readBounded(source, fmt.Sprintf("published/%04d.json", year))
	if err != nil {
		t.Fatal(err)
	}
	m, err := decodeManifest(data)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := readBounded(source, "objects/"+m.Source.SHA256+".xml")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func findDay(t *testing.T, c Calendar, date string) Day {
	t.Helper()
	for _, day := range c.Days {
		if day.Date == date {
			return day
		}
	}
	t.Fatalf("date absent: %s", date)
	return Day{}
}
func TestEmbeddedReviewedYearsHaveCompleteNormsAndExactSources(t *testing.T) {
	expected := map[int]struct {
		working, shortened, days int
		hash                     string
	}{
		2024: {248, 5, 366, "1959230340ff75d3186126fe8140b3ca5aef981aa078113270affc7e7683d548"}, 2025: {247, 4, 365, "fa53fb784c8394afe65d997cb6f543c25b78746fe5c9fd354adbc925753cdcce"},
		2026: {247, 4, 365, "6126ba27b6fc85835122ee029c164e9f93ae2f8927f7e0a22c7fbd4c83f8c852"}, 2027: {247, 4, 365, "0477d82967468c8f1948a791209acde120dbea6814ddf5fc63869eade6be2598"},
	}
	years, err := Embedded().Years(context.Background())
	if err != nil || !reflect.DeepEqual(years, []int{2024, 2025, 2026, 2027}) {
		t.Fatalf("catalog: %v %v", years, err)
	}
	for year, want := range expected {
		c, err := Embedded().Year(context.Background(), year)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Months) != 12 || len(c.Days) != want.days || c.Status != "VERIFIED" || c.Country != "RU" || c.Schedule != "FIVE_DAY" || c.Source.SHA256 != want.hash || Hash(rawFixture(t, year)) != want.hash {
			t.Fatalf("invalid fixture %d", year)
		}
		working, shortened := 0, 0
		for _, m := range c.Months {
			working += m.WorkingDays
			shortened += m.ShortenedDays
		}
		if working != want.working || shortened != want.shortened {
			t.Fatalf("year %d norms=%d/%d", year, working, shortened)
		}
		for i, day := range c.Days {
			if !strings.HasPrefix(day.Date, fmt.Sprintf("%04d-", year)) || (i > 0 && c.Days[i-1].Date >= day.Date) {
				t.Fatalf("incomplete/unordered year %d", year)
			}
		}
	}
}
func TestCalendarExceptionsAndAmbiguousMonthDay(t *testing.T) {
	for _, test := range []struct {
		year       int
		date, kind string
	}{{2024, "2024-04-27", "WORKING"}, {2024, "2024-11-02", "SHORTENED"}, {2024, "2024-12-28", "WORKING"}, {2025, "2025-11-01", "SHORTENED"}, {2025, "2025-11-03", "DAY_OFF"}, {2026, "2026-01-09", "DAY_OFF"}, {2026, "2026-04-30", "SHORTENED"}, {2027, "2027-02-20", "SHORTENED"}, {2026, "2026-01-01", "HOLIDAY"}} {
		c, err := Embedded().Year(context.Background(), test.year)
		if err != nil {
			t.Fatal(err)
		}
		if d := findDay(t, c, test.date); d.Type != test.kind {
			t.Fatalf("%s=%+v", test.date, d)
		}
	}
	for year, want := range map[int]int{2024: 20, 2026: 19} {
		c, err := Embedded().Year(context.Background(), year)
		if err != nil {
			t.Fatal(err)
		}
		if c.Months[1].WorkingDays != want {
			t.Fatalf("February %d: %+v", year, c.Months[1])
		}
	}
	c, err := Embedded().Year(context.Background(), 2026)
	if err != nil {
		t.Fatal(err)
	}
	if c.Months[0].WorkingDays != 15 {
		t.Fatal("January 2026 norm")
	}
	got, err := Normalize([]byte(`<calendar year="2026"><holidays/><days><day d="02.03" t="1" f="01.04"/></days></calendar>`), 2026)
	if err != nil {
		t.Fatal(err)
	}
	day := findDay(t, got, "2026-02-03")
	if day.Type != "DAY_OFF" || day.TransferredFrom == nil || *day.TransferredFrom != "2026-01-04" {
		t.Fatalf("MM.DD parsed as DD.MM: %+v", day)
	}
}
func TestNormalizeRejectsMalformedOrAmbiguousSources(t *testing.T) {
	base := `<calendar year="2026"><holidays><holiday id="1" title="Holiday"/></holidays><days>%s</days></calendar>`
	for _, d := range []string{`<day d="02.30" t="1"/>`, `<day d="02.03" t="9"/>`, `<day d="02.03" t="1" h="2"/>`, `<day d="02.03" t="1" f="13.01"/>`, `<day d="02.03" t="1" f="02.03"/>`, `<day d="02.03" t="1"/><day d="02.03" t="2"/>`, `<day d="02.03" d="03.02" t="1"/>`, `<day d="02.03" t="1" mystery="yes"/>`} {
		if _, err := Normalize([]byte(fmt.Sprintf(base, d)), 2026); err == nil {
			t.Fatalf("invalid exception accepted: %s", d)
		}
	}
	for _, raw := range []string{`<calendar year="2025"><holidays/><days/></calendar>`, `<calendar year="2026" country="kz"><holidays/><days/></calendar>`, `<calendar year="2026"><holidays/></calendar>`, `<calendar year="2026"><holidays/><days/><days/></calendar>`, `<calendar year="2026"><holidays/><days/></calendar><other/>`, `<!DOCTYPE calendar><calendar year="2026"><holidays/><days/></calendar>`} {
		if _, err := Normalize([]byte(raw), 2026); err == nil {
			t.Fatalf("invalid structure accepted: %s", raw)
		}
	}
	for _, year := range []string{"0000", "202", "02026", "2026x", "../2026", "２０２６"} {
		if _, err := ParseYear(year); err == nil {
			t.Fatalf("invalid path year %q", year)
		}
	}
}
func TestRevisionIgnoresSourceFormatting(t *testing.T) {
	raw := rawFixture(t, 2026)
	lf, err := Normalize(raw, 2026)
	if err != nil {
		t.Fatal(err)
	}
	changed := []byte(strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n", "\r\n"))
	crlf, err := Normalize(changed, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if lf.Revision != crlf.Revision {
		t.Fatal("revision depends on line endings")
	}
}

func TestNormalizeCanRepresentAZeroWorkingDayMonth(t *testing.T) {
	var exceptions strings.Builder
	for day := 1; day <= 31; day++ {
		fmt.Fprintf(&exceptions, `<day d="01.%02d" t="1"/>`, day)
	}
	raw := fmt.Sprintf(`<calendar year="2026"><holidays/><days>%s</days></calendar>`, exceptions.String())
	calendar, err := Normalize([]byte(raw), 2026)
	if err != nil {
		t.Fatal(err)
	}
	if calendar.Months[0].WorkingDays != 0 || calendar.Months[0].ShortenedDays != 0 || len(calendar.Days) != 365 {
		t.Fatalf("zero norm damaged calendar: %+v", calendar.Months[0])
	}
}
