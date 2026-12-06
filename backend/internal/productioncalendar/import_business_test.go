package productioncalendar_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	pc "github.com/alshatilov/dengovod/backend/internal/productioncalendar"
)

func businessFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	result := map[string][]byte{}
	source := os.DirFS(dir)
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
		result[path] = data
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return result
}

func businessActive(t *testing.T, dir string) ([]byte, pc.ImportReport) {
	t.Helper()
	data := businessSource(t, 2026)
	staged, err := pc.Stage(context.Background(), dir, data, businessOptions(2026))
	if err != nil {
		t.Fatal(err)
	}
	published, err := pc.Publish(context.Background(), dir, 2026, staged.Revision, businessVerification(data))
	if err != nil {
		t.Fatal(err)
	}
	return data, published
}

func businessReadCalendar(t *testing.T, dir string) pc.Calendar {
	t.Helper()
	calendar, err := pc.NewProvider(os.DirFS(dir)).Year(context.Background(), 2026)
	if err != nil {
		t.Fatal(err)
	}
	return calendar
}

func businessCorrectedXML(t *testing.T, original []byte) []byte {
	t.Helper()
	decoder := xml.NewDecoder(bytes.NewReader(original))
	var out bytes.Buffer
	encoder := xml.NewEncoder(&out)
	changed := 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "day" {
			isTarget := false
			for _, attr := range start.Attr {
				if attr.Name.Local == "d" && attr.Value == "04.30" {
					isTarget = true
				}
			}
			if isTarget {
				for i := range start.Attr {
					if start.Attr[i].Name.Local == "t" {
						if start.Attr[i].Value != "2" {
							t.Fatal("reviewed April 30 source is no longer shortened")
						}
						start.Attr[i].Value = "3"
						changed++
					}
				}
				token = start
			}
		}
		if err := encoder.EncodeToken(token); err != nil {
			t.Fatal(err)
		}
	}
	if err := encoder.Flush(); err != nil {
		t.Fatal(err)
	}
	if changed != 1 {
		t.Fatalf("expected one synthetic correction, got %d", changed)
	}
	return out.Bytes()
}

func TestBusinessDV7StagePublishAndIdenticalImportsAreSeparateAndIdempotent(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	data := businessSource(t, 2026)
	options := businessOptions(2026)
	staged, err := pc.Stage(ctx, dir, data, options)
	if err != nil || staged.Unchanged || staged.Year != 2026 || staged.Revision == "" {
		t.Fatalf("first stage: %+v err=%v", staged, err)
	}
	provider := pc.NewProvider(os.DirFS(dir))
	if years, err := provider.Years(ctx); err != nil || len(years) != 0 {
		t.Fatalf("staging published an unverified year: %v err=%v", years, err)
	}
	if _, err := provider.Year(ctx, 2026); !errors.Is(err, pc.ErrYearUnavailable) {
		t.Fatalf("candidate became available before explicit publication: %v", err)
	}
	before := businessFiles(t, dir)
	options.RetrievedAt = options.RetrievedAt.Add(24 * time.Hour)
	again, err := pc.Stage(ctx, dir, data, options)
	if err != nil || !again.Unchanged || again.Revision != staged.Revision || !reflect.DeepEqual(before, businessFiles(t, dir)) {
		t.Fatalf("identical candidate/retrieval time is not a true no-op: %+v err=%v", again, err)
	}
	if _, err := pc.Publish(ctx, dir, 2026, staged.Revision, pc.Verification{}); err == nil {
		t.Fatal("publication without explicit verification accepted")
	}
	if _, err := pc.Publish(ctx, dir, 2026, "sha256:"+strings.Repeat("0", 64), businessVerification(data)); err == nil {
		t.Fatal("publication of a different candidate revision accepted")
	}
	if !reflect.DeepEqual(before, businessFiles(t, dir)) {
		t.Fatal("failed publication changed candidate/object files")
	}
	published, err := pc.Publish(ctx, dir, 2026, staged.Revision, businessVerification(data))
	if err != nil || published.Unchanged || published.Revision != staged.Revision {
		t.Fatalf("explicit verified publication: %+v err=%v", published, err)
	}
	calendar := businessReadCalendar(t, dir)
	if calendar.Status != "VERIFIED" || calendar.Revision != staged.Revision || calendar.Source.SHA256 != businessDigest(data) || !calendar.Source.RetrievedAt.Equal(businessOptions(2026).RetrievedAt) {
		t.Fatalf("published provenance does not match the staged source: %+v", calendar)
	}
	stable := businessFiles(t, dir)
	again, err = pc.Stage(ctx, dir, data, options)
	if err != nil || !again.Unchanged || again.Revision != staged.Revision {
		t.Fatalf("identical active source: %+v err=%v", again, err)
	}
	again, err = pc.Publish(ctx, dir, 2026, staged.Revision, businessVerification(data))
	if err != nil || !again.Unchanged || !reflect.DeepEqual(stable, businessFiles(t, dir)) {
		t.Fatalf("repeated publish changed the active pair: %+v err=%v", again, err)
	}
}

func TestBusinessDV7CorrectedCandidateCannotReplacePublishedDataUntilVerified(t *testing.T) {
	dir := t.TempDir()
	original, oldReport := businessActive(t, dir)
	old := businessReadCalendar(t, dir)
	corrected := businessCorrectedXML(t, original)
	staged, err := pc.Stage(context.Background(), dir, corrected, businessOptions(2026))
	if err != nil || staged.Unchanged || staged.Revision == oldReport.Revision || staged.PreviousRevision != oldReport.Revision || !reflect.DeepEqual(staged.ChangedDates, []string{"2026-04-30"}) {
		t.Fatalf("synthetic corrected source diff: %+v err=%v", staged, err)
	}
	if !reflect.DeepEqual(old, businessReadCalendar(t, dir)) {
		t.Fatal("staging a correction silently changed the verified calendar")
	}
	stagedFiles := businessFiles(t, dir)
	if _, err := pc.Publish(context.Background(), dir, 2026, staged.Revision, businessVerification(original)); err == nil {
		t.Fatal("old source-byte verification was accepted for changed data")
	}
	if !reflect.DeepEqual(stagedFiles, businessFiles(t, dir)) || !reflect.DeepEqual(old, businessReadCalendar(t, dir)) {
		t.Fatal("rejected correction changed published or candidate data")
	}
	// Explicit evidence here applies only to this synthetic temporary test store.
	published, err := pc.Publish(context.Background(), dir, 2026, staged.Revision, businessVerification(corrected))
	if err != nil || published.Revision != staged.Revision || !reflect.DeepEqual(published.ChangedDates, []string{"2026-04-30"}) {
		t.Fatalf("explicit corrected publication: %+v err=%v", published, err)
	}
	updated := businessReadCalendar(t, dir)
	if updated.Source.SHA256 != businessDigest(corrected) || updated.Revision == old.Revision {
		t.Fatal("corrected calendar lost its new source identity/revision")
	}
	for _, day := range updated.Days {
		if day.Date == "2026-04-30" && day.Type != "WORKING" {
			t.Fatalf("corrected day was not published: %+v", day)
		}
	}
	if stored, err := os.ReadFile(filepath.Join(dir, "objects", businessDigest(original)+".xml")); err != nil || !bytes.Equal(stored, original) {
		t.Fatalf("publication overwrote old immutable source: err=%v", err)
	}
}

func TestBusinessDV7SameRevisionDifferentRawBytesCannotReuseOldVerification(t *testing.T) {
	dir := t.TempDir()
	original, published := businessActive(t, dir)
	old := businessReadCalendar(t, dir)
	otherDir := t.TempDir()
	otherBytes := append(append([]byte(nil), original...), '\n')
	staged, err := pc.Stage(context.Background(), otherDir, otherBytes, businessOptions(2026))
	if err != nil || staged.Revision != published.Revision || businessDigest(original) == businessDigest(otherBytes) {
		t.Fatalf("equivalent XML must have same normalized revision but a different raw digest: %+v err=%v", staged, err)
	}
	// Install a genuinely Stage-produced candidate B beside active A. This
	// models a stale reviewer selection after the candidate file was replaced.
	for _, path := range []string{"candidates/2026.json", "objects/" + businessDigest(otherBytes) + ".xml"} {
		data, err := os.ReadFile(filepath.Join(otherDir, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(path)), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	before := businessFiles(t, dir)
	if _, err := pc.Publish(context.Background(), dir, 2026, staged.Revision, businessVerification(original)); err == nil {
		t.Fatal("same revision allowed publication with the verification SHA of different raw bytes")
	}
	if !reflect.DeepEqual(before, businessFiles(t, dir)) || !reflect.DeepEqual(old, businessReadCalendar(t, dir)) {
		t.Fatal("stale raw-byte verification damaged the active version")
	}
}

func TestBusinessDV7InvalidCandidatesPreserveEveryPublishedByte(t *testing.T) {
	for _, test := range []struct{ name, xml string }{
		{"malformed", `<calendar`},
		{"wrong_year", `<calendar year="2025" country="ru"><holidays/><days/></calendar>`},
		{"wrong_country", `<calendar year="2026" country="by"><holidays/><days/></calendar>`},
		{"missing_sections", `<calendar year="2026" country="ru"/>`},
		{"duplicate_date", `<calendar year="2026"><holidays/><days><day d="02.03" t="1"/><day d="02.03" t="2"/></days></calendar>`},
		{"bad_date", `<calendar year="2026"><holidays/><days><day d="02.30" t="1"/></days></calendar>`},
		{"non_leap_date", `<calendar year="2026"><holidays/><days><day d="02.29" t="1"/></days></calendar>`},
		{"not_MM_DD", `<calendar year="2026"><holidays/><days><day d="30.04" t="2"/></days></calendar>`},
		{"unpadded", `<calendar year="2026"><holidays/><days><day d="2.03" t="1"/></days></calendar>`},
		{"unknown_type", `<calendar year="2026"><holidays/><days><day d="02.03" t="9"/></days></calendar>`},
		{"missing_holiday_ref", `<calendar year="2026"><holidays/><days><day d="01.01" t="1" h="99"/></days></calendar>`},
		{"working_holiday", `<calendar year="2026"><holidays><holiday id="1" title="QA"/></holidays><days><day d="01.01" t="3" h="1"/></days></calendar>`},
		{"invalid_transfer", `<calendar year="2026"><holidays/><days><day d="02.03" t="1" f="02.30"/></days></calendar>`},
		{"self_transfer", `<calendar year="2026"><holidays/><days><day d="02.03" t="1" f="02.03"/></days></calendar>`},
		{"trailing_document", `<calendar year="2026"><holidays/><days/></calendar><calendar/>`},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			businessActive(t, dir)
			before := businessFiles(t, dir)
			if _, err := pc.Stage(context.Background(), dir, []byte(test.xml), businessOptions(2026)); err == nil {
				t.Fatal("invalid candidate accepted")
			}
			if !reflect.DeepEqual(before, businessFiles(t, dir)) {
				t.Fatal("invalid candidate changed a manifest, source object or active version")
			}
			if got := businessReadCalendar(t, dir).Source.SHA256; got != businessApproved[2026].sha {
				t.Fatalf("invalid candidate replaced reviewed source: %s", got)
			}
		})
	}
}

func TestBusinessDV7CandidateWriteFailureAndCancelledPublishKeepActivePair(t *testing.T) {
	dir := t.TempDir()
	original, _ := businessActive(t, dir)
	old := businessReadCalendar(t, dir)
	oldManifest, err := os.ReadFile(filepath.Join(dir, "published", "2026.json"))
	if err != nil {
		t.Fatal(err)
	}
	candidatePath := filepath.Join(dir, "candidates", "2026.json")
	if err := os.Rename(candidatePath, candidatePath+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(candidatePath, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Stage(context.Background(), dir, businessCorrectedXML(t, original), businessOptions(2026)); err == nil {
		t.Fatal("candidate replacement into an existing directory unexpectedly succeeded")
	}
	// An unreachable immutable object may remain; the active manifest/object
	// pair must remain valid and byte-identical after candidate write failure.
	if !reflect.DeepEqual(old, businessReadCalendar(t, dir)) {
		t.Fatal("failed candidate installation damaged active data")
	}
	if after, err := os.ReadFile(filepath.Join(dir, "published", "2026.json")); err != nil || !bytes.Equal(oldManifest, after) {
		t.Fatalf("failed installation changed published manifest: %v", err)
	}
	if after, err := os.ReadFile(filepath.Join(dir, "objects", businessDigest(original)+".xml")); err != nil || !bytes.Equal(original, after) {
		t.Fatalf("failed installation changed published source bytes: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := businessFiles(t, dir)
	if _, err := pc.Publish(ctx, dir, 2026, old.Revision, businessVerification(original)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled publish: %v", err)
	}
	if !reflect.DeepEqual(before, businessFiles(t, dir)) {
		t.Fatal("cancelled publish changed files")
	}
}

type businessTransport func(*http.Request) (*http.Response, error)

func (transport businessTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestBusinessDV7FetchUsesLocalTransportAndFailuresPreserveActiveVersion(t *testing.T) {
	dir := t.TempDir()
	data, _ := businessActive(t, dir)
	before := businessFiles(t, dir)
	for _, test := range []struct {
		name    string
		status  int
		body    []byte
		err     error
		fetchOK bool
	}{
		{"success", 200, data, nil, true},
		{"offline", 0, nil, errors.New("QA network unavailable"), false},
		{"upstream_503", 503, []byte("offline"), nil, false},
		{"malformed_200", 200, []byte("<calendar"), nil, true},
		{"oversized", 200, bytes.Repeat([]byte("x"), pc.MaxSourceBytes+1), nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: businessTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				if request.URL.String() != businessOptions(2026).SourceURL || request.Method != http.MethodGet {
					t.Errorf("wrong fetch request: %s %s", request.Method, request.URL)
				}
				if test.err != nil {
					return nil, test.err
				}
				return &http.Response{StatusCode: test.status, Body: io.NopCloser(bytes.NewReader(test.body)), Header: http.Header{}, Request: request}, nil
			})}
			fetched, err := pc.Fetch(context.Background(), client, 2026, businessOptions(2026).SourceURL)
			if (err == nil) != test.fetchOK || calls != 1 {
				t.Fatalf("fetch outcome: calls=%d err=%v expected success=%v", calls, err, test.fetchOK)
			}
			if test.name == "success" && !bytes.Equal(fetched, data) {
				t.Fatal("fetch altered source bytes")
			}
			if test.name == "malformed_200" {
				if _, err := pc.Stage(context.Background(), dir, fetched, businessOptions(2026)); err == nil {
					t.Fatal("fetched malformed XML staged successfully")
				}
			}
			if !reflect.DeepEqual(before, businessFiles(t, dir)) {
				t.Fatal("fetch/failure changed active or candidate files")
			}
		})
	}
}

func TestBusinessDV7UntrustedFetchAndRedirectAreRejectedBeforeLeavingTrustedSource(t *testing.T) {
	for _, sourceURL := range []string{
		"https://example.invalid/calendar.xml", "http://xmlcalendar.ru/data/ru/2026/calendar.xml",
		"https://xmlcalendar.ru/data/ru/2025/calendar.xml", "https://user:pass@xmlcalendar.ru/data/ru/2026/calendar.xml",
	} {
		t.Run(sourceURL, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: businessTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				return nil, errors.New("unexpected network access")
			})}
			if _, err := pc.Fetch(context.Background(), client, 2026, sourceURL); err == nil || calls != 0 {
				t.Fatalf("untrusted source reached transport: calls=%d err=%v", calls, err)
			}
		})
	}
	calls := 0
	client := &http.Client{Transport: businessTransport(func(request *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": []string{"https://example.invalid/calendar.xml"}}, Body: io.NopCloser(strings.NewReader("")), Request: request}, nil
	})}
	if _, err := pc.Fetch(context.Background(), client, 2026, businessOptions(2026).SourceURL); err == nil || calls != 1 {
		t.Fatalf("redirect escaped trusted host validation: calls=%d err=%v", calls, err)
	}
}
