package productioncalendar_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	pc "github.com/alshatilov/dengovod/backend/internal/productioncalendar"
)

// Independent review pins from docs/delivery/DV7-SOURCES.md, not values produced
// by Normalize/Hash. Changing a source fixture requires a new explicit review.
var businessApproved = map[int]struct {
	sha       string
	reference string
	working   int
	shortened int
}{
	2024: {"1959230340ff75d3186126fe8140b3ca5aef981aa078113270affc7e7683d548", "https://storage.consultant.ru/site20/202308/18/post_180823_1314.pdf", 248, 5},
	2025: {"fa53fb784c8394afe65d997cb6f543c25b78746fe5c9fd354adbc925753cdcce", "https://storage.consultant.ru/ondb/attachments/202410/04/iddoc_286124_idnews_56549_Vyhodnye_2025_sVh.pdf", 247, 4},
	2026: {"6126ba27b6fc85835122ee029c164e9f93ae2f8927f7e0a22c7fbd4c83f8c852", "https://proinfosoft.ru/assets/files/news/2025/24092025N1466.pdf", 247, 4},
	2027: {"0477d82967468c8f1948a791209acde120dbea6814ddf5fc63869eade6be2598", "https://pravo.ppt.ru/postanovlenie/pravitelstvo/n-1187-354781", 247, 4},
}

func businessDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func businessSource(t *testing.T, year int) []byte {
	t.Helper()
	data, err := os.ReadFile("data/objects/" + businessApproved[year].sha + ".xml")
	if err != nil {
		t.Fatalf("read reviewed %d source: %v", year, err)
	}
	if got := businessDigest(data); got != businessApproved[year].sha {
		t.Fatalf("reviewed %d raw bytes changed: %s", year, got)
	}
	return data
}

func businessSourceFS(t *testing.T) fstest.MapFS {
	t.Helper()
	result := fstest.MapFS{}
	source := os.DirFS("data")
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

func businessEditManifest(t *testing.T, source fstest.MapFS, year int, edit func(*pc.Manifest)) {
	t.Helper()
	path := fmt.Sprintf("published/%04d.json", year)
	data, err := fs.ReadFile(source, path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest pc.Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	edit(&manifest)
	data, err = json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	source[path] = &fstest.MapFile{Data: data}
}

func TestBusinessDV7ReviewedRawBytesAndManifestEvidence(t *testing.T) {
	source := businessSourceFS(t)
	provider := pc.NewProvider(source)
	years, err := provider.Years(context.Background())
	if err != nil || !reflect.DeepEqual(years, []int{2024, 2025, 2026, 2027}) {
		t.Fatalf("published reviewed years: %v, err=%v", years, err)
	}
	for _, year := range years {
		t.Run(fmt.Sprint(year), func(t *testing.T) {
			_ = businessSource(t, year)
			data, err := fs.ReadFile(source, fmt.Sprintf("published/%04d.json", year))
			if err != nil {
				t.Fatal(err)
			}
			var manifest pc.Manifest
			if err := json.Unmarshal(data, &manifest); err != nil {
				t.Fatal(err)
			}
			if manifest.Country != "RU" || manifest.Year != year || manifest.Status != "VERIFIED" || manifest.Source.SHA256 != businessApproved[year].sha || manifest.NormalizerVersion < 1 {
				t.Fatalf("invalid reviewed manifest: %+v", manifest)
			}
			if manifest.Verification == nil || strings.TrimSpace(manifest.Verification.VerifiedBy) == "" || manifest.Verification.VerifiedAt.IsZero() || manifest.Verification.SourceSHA256 != businessApproved[year].sha {
				t.Fatalf("verification is not bound to reviewed source bytes: %+v", manifest.Verification)
			}
			found := false
			for _, ref := range manifest.Verification.References {
				if ref == businessApproved[year].reference {
					found = true
				}
			}
			if !found {
				t.Fatalf("year %d lost its primary normative reference %s", year, businessApproved[year].reference)
			}
			calendar, err := provider.Year(context.Background(), year)
			if err != nil {
				t.Fatal(err)
			}
			var working, shortened int
			for _, month := range calendar.Months {
				working += month.WorkingDays
				shortened += month.ShortenedDays
			}
			if working != businessApproved[year].working || shortened != businessApproved[year].shortened {
				t.Fatalf("year %d literal annual oracle: got %d/%d want %d/%d", year, working, shortened, businessApproved[year].working, businessApproved[year].shortened)
			}
			if calendar.Source.SHA256 != businessApproved[year].sha || calendar.Revision != manifest.Revision {
				t.Fatal("published calendar and source/manifest identities differ")
			}
		})
	}
}

func TestBusinessDV7CorruptYearIsIsolatedFromHealthyYears(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*testing.T, fstest.MapFS)
		want error
	}{
		{"raw_checksum", func(t *testing.T, source fstest.MapFS) {
			path := "objects/" + businessApproved[2026].sha + ".xml"
			data, err := fs.ReadFile(source, path)
			if err != nil {
				t.Fatal(err)
			}
			source[path] = &fstest.MapFile{Data: append(append([]byte(nil), data...), '\n')}
		}, pc.ErrUnavailable},
		{"missing_object", func(t *testing.T, source fstest.MapFS) { delete(source, "objects/"+businessApproved[2026].sha+".xml") }, pc.ErrUnavailable},
		{"malformed_manifest", func(t *testing.T, source fstest.MapFS) {
			source["published/2026.json"] = &fstest.MapFile{Data: []byte(`{"year":`)}
		}, pc.ErrUnavailable},
		{"country", func(t *testing.T, source fstest.MapFS) {
			businessEditManifest(t, source, 2026, func(m *pc.Manifest) { m.Country = "BY" })
		}, pc.ErrUnavailable},
		{"year_mismatch", func(t *testing.T, source fstest.MapFS) {
			businessEditManifest(t, source, 2026, func(m *pc.Manifest) { m.Year = 2025 })
		}, pc.ErrUnavailable},
		{"normalizer_version", func(t *testing.T, source fstest.MapFS) {
			businessEditManifest(t, source, 2026, func(m *pc.Manifest) { m.NormalizerVersion++ })
		}, pc.ErrUnavailable},
		{"revision", func(t *testing.T, source fstest.MapFS) {
			businessEditManifest(t, source, 2026, func(m *pc.Manifest) { m.Revision = "sha256:" + strings.Repeat("0", 64) })
		}, pc.ErrUnavailable},
		{"source_date", func(t *testing.T, source fstest.MapFS) {
			businessEditManifest(t, source, 2026, func(m *pc.Manifest) { value := "2020-01-01"; m.Source.SourceDate = &value })
		}, pc.ErrUnavailable},
		{"verification_missing", func(t *testing.T, source fstest.MapFS) {
			businessEditManifest(t, source, 2026, func(m *pc.Manifest) { m.Verification = nil })
		}, pc.ErrUnavailable},
		{"verification_raw_sha", func(t *testing.T, source fstest.MapFS) {
			businessEditManifest(t, source, 2026, func(m *pc.Manifest) {
				if m.Verification == nil {
					t.Fatal("reviewed manifest has no verification")
				}
				m.Verification.SourceSHA256 = strings.Repeat("0", 64)
			})
		}, pc.ErrUnavailable},
		{"unverified", func(t *testing.T, source fstest.MapFS) {
			businessEditManifest(t, source, 2026, func(m *pc.Manifest) { m.Status = "CANDIDATE"; m.Verification = nil })
		}, pc.ErrYearUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := businessSourceFS(t)
			test.edit(t, source)
			provider := pc.NewProvider(source)
			calendar, err := provider.Year(context.Background(), 2026)
			if !errors.Is(err, test.want) || len(calendar.Days) != 0 {
				t.Fatalf("damaged/unverified year: err=%v want=%v, partial days=%d", err, test.want, len(calendar.Days))
			}
			years, err := provider.Years(context.Background())
			if err != nil || !reflect.DeepEqual(years, []int{2024, 2025, 2027}) {
				t.Fatalf("one damaged year changed healthy catalogue: %v, err=%v", years, err)
			}
			good, err := provider.Year(context.Background(), 2024)
			if err != nil || good.Year != 2024 || len(good.Days) != 366 {
				t.Fatalf("healthy year failed: year=%d days=%d err=%v", good.Year, len(good.Days), err)
			}
			if _, err := provider.Year(context.Background(), 2028); !errors.Is(err, pc.ErrYearUnavailable) {
				t.Fatalf("unknown year fell back: %v", err)
			}
		})
	}
}

func TestBusinessDV7ProviderHonorsCancelledContext(t *testing.T) {
	provider := pc.NewProvider(businessSourceFS(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if years, err := provider.Years(ctx); !errors.Is(err, context.Canceled) || len(years) != 0 {
		t.Fatalf("cancelled catalogue: %v, err=%v", years, err)
	}
	if calendar, err := provider.Year(ctx, 2026); !errors.Is(err, context.Canceled) || len(calendar.Days) != 0 {
		t.Fatalf("cancelled year: partial days=%d err=%v", len(calendar.Days), err)
	}
}

func TestBusinessDV7XMLMonthDayExceptionsAndZeroNorm(t *testing.T) {
	data := []byte(`<calendar year="2026" lang="ru"><holidays><holiday id="1" title="QA holiday"/></holidays><days>` +
		`<day d="01.01" t="1" h="1"/><day d="02.03" t="1" f="01.10"/><day d="04.25" t="3"/><day d="11.01" t="2"/>` +
		`</days></calendar>`)
	calendar, err := pc.Normalize(data, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if calendar.Status != "CANDIDATE" || calendar.Country != "RU" || calendar.Source.SourceDate != nil || calendar.Source.SHA256 != businessDigest(data) {
		t.Fatalf("legacy missing-country normalization/provenance: %+v", calendar.Source)
	}
	if len(calendar.Days) != 365 || len(calendar.Months) != 12 {
		t.Fatalf("synthetic normalized year is incomplete: %d days, %d months", len(calendar.Days), len(calendar.Months))
	}
	controls := map[string]string{"2026-01-01": "HOLIDAY", "2026-02-03": "DAY_OFF", "2026-03-02": "WORKING", "2026-04-25": "WORKING", "2026-11-01": "SHORTENED"}
	found := 0
	for _, day := range calendar.Days {
		if want, ok := controls[day.Date]; ok {
			found++
			if day.Type != want {
				t.Errorf("literal MM.DD/type oracle %s: got %s want %s", day.Date, day.Type, want)
			}
		}
		if day.Date == "2026-02-03" && (day.TransferredFrom == nil || *day.TransferredFrom != "2026-01-10") {
			t.Fatalf("f=01.10 did not become January 10 without a separate exception: %+v", day)
		}
	}
	if found != len(controls) || calendar.Months[3].WorkingDays != 23 || calendar.Months[10].WorkingDays != 22 || calendar.Months[10].ShortenedDays != 1 {
		t.Fatalf("explicit weekend WORKING/SHORTENED must each add one day: controls=%d, April=%+v November=%+v", found, calendar.Months[3], calendar.Months[10])
	}
	// All 31 January dates off is a valid synthetic candidate with zero norm.
	var zero strings.Builder
	zero.WriteString(`<calendar year="2026" country="ru"><holidays/><days>`)
	for day := 1; day <= 31; day++ {
		fmt.Fprintf(&zero, `<day d="01.%02d" t="1"/>`, day)
	}
	zero.WriteString(`</days></calendar>`)
	calendar, err = pc.Normalize([]byte(zero.String()), 2026)
	if err != nil || len(calendar.Months) != 12 || calendar.Months[0].WorkingDays != 0 || calendar.Months[0].ShortenedDays != 0 {
		t.Fatalf("zero monthly norm must be representable: months=%v err=%v", calendar.Months, err)
	}
}

func businessOptions(year int) pc.ImportOptions {
	return pc.ImportOptions{Year: year, SourceURL: fmt.Sprintf("https://xmlcalendar.ru/data/ru/%04d/calendar.xml", year), RetrievedAt: time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)}
}

func businessVerification(data []byte) pc.Verification {
	// Local temporary-store evidence for importer mechanics, never a change to
	// the shipped VERIFIED manifests or a normative review of future sources.
	return pc.Verification{VerifiedBy: "independent QA temporary fixture", VerifiedAt: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC), References: []string{businessApproved[2026].reference}, SourceSHA256: businessDigest(data)}
}
