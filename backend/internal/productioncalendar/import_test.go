package productioncalendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func testOptions() ImportOptions {
	return ImportOptions{Year: 2026, SourceURL: "https://xmlcalendar.ru/data/ru/2026/calendar.xml", RetrievedAt: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
}
func testVerification(raw []byte) Verification {
	return Verification{SourceSHA256: Hash(raw), VerifiedBy: "unit-test-reviewer", VerifiedAt: testOptions().RetrievedAt, References: []string{"https://example.test/primary-document"}}
}
func TestImportRequiresSeparateVerificationAndPreservesPublishedVersion(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	raw := rawFixture(t, 2026)
	report, err := Stage(ctx, dir, raw, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	p := NewProvider(os.DirFS(dir))
	if _, err = p.Year(ctx, 2026); !errors.Is(err, ErrYearUnavailable) {
		t.Fatalf("candidate was exposed: %v", err)
	}
	if _, err = Publish(ctx, dir, 2026, report.Revision, Verification{}); err == nil {
		t.Fatal("published without verification")
	}
	if _, err = Publish(ctx, dir, 2026, "sha256:wrong", testVerification(raw)); err == nil {
		t.Fatal("published wrong revision")
	}
	if _, err = Publish(ctx, dir, 2026, report.Revision, testVerification(raw)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "published", "2026.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	options := testOptions()
	options.RetrievedAt = options.RetrievedAt.Add(time.Hour)
	again, err := Stage(ctx, dir, raw, options)
	if err != nil || !again.Unchanged {
		t.Fatalf("identical import not no-op: %+v %v", again, err)
	}
	if _, err = Stage(ctx, dir, []byte("malformed"), options); err == nil {
		t.Fatal("malformed import accepted")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("failed/no-op import rewrote active manifest")
	}
	corrected := []byte(strings.Replace(string(raw), `<day d="04.30" t="2"/>`, `<day d="04.30" t="3"/>`, 1))
	correction, err := Stage(ctx, dir, corrected, options)
	if err != nil || correction.Revision == report.Revision || !reflect.DeepEqual(correction.ChangedDates, []string{"2026-04-30"}) {
		t.Fatalf("correction diff: %+v %v", correction, err)
	}
	old, err := p.Year(ctx, 2026)
	if err != nil || old.Revision != report.Revision {
		t.Fatal("staging replaced active version")
	}
	if _, err = Publish(ctx, dir, 2026, correction.Revision, testVerification(corrected)); err != nil {
		t.Fatal(err)
	}
	published, err := p.Year(ctx, 2026)
	if err != nil || published.Revision != correction.Revision {
		t.Fatalf("correction not published: %v", err)
	}
}
func TestRawChecksumPreventsSemanticallyEqualCandidateSubstitution(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	raw := rawFixture(t, 2026)
	report, err := Stage(ctx, dir, raw, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Publish(ctx, dir, 2026, report.Revision, testVerification(raw)); err != nil {
		t.Fatal(err)
	}
	publishedPath := filepath.Join(dir, "published", "2026.json")
	before, _ := os.ReadFile(publishedPath)
	changed := append(append([]byte{}, raw...), '\n')
	normalized, err := Normalize(changed, 2026)
	if err != nil || normalized.Revision != report.Revision || Hash(changed) == Hash(raw) {
		t.Fatal("bad substitution fixture")
	}
	candidatePath := filepath.Join(dir, "candidates", "2026.json")
	data, _ := os.ReadFile(candidatePath)
	candidate, err := decodeManifest(data)
	if err != nil {
		t.Fatal(err)
	}
	candidate.Source.SHA256 = Hash(changed)
	data, _ = encodeManifest(candidate)
	if err = os.WriteFile(candidatePath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "objects", Hash(changed)+".xml"), changed, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err = Publish(ctx, dir, 2026, report.Revision, testVerification(raw)); err == nil {
		t.Fatal("verification of different raw bytes accepted")
	}
	after, _ := os.ReadFile(publishedPath)
	if string(before) != string(after) {
		t.Fatal("rejected publication replaced old manifest")
	}
	var manifest Manifest
	if err = json.Unmarshal(before, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest.Source.SHA256 = Hash(changed)
	data, _ = encodeManifest(manifest)
	os.WriteFile(publishedPath, data, 0o644)
	if _, err = NewProvider(os.DirFS(dir)).Year(ctx, 2026); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("provider accepted raw verification mismatch: %v", err)
	}
}
func TestProviderIsolatesDamageAndRejectsUnverifiedYears(t *testing.T) {
	source, _ := fs.Sub(embedded, "data")
	files := fstest.MapFS{}
	fs.WalkDir(source, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			data, err := fs.ReadFile(source, path)
			if err != nil {
				return err
			}
			files[path] = &fstest.MapFile{Data: data}
		}
		return nil
	})
	files["published/2025.json"] = &fstest.MapFile{Data: []byte("invalid JSON")}
	raw, _ := readBounded(source, "published/2024.json")
	m, _ := decodeManifest(raw)
	m.Status = "CANDIDATE"
	m.Verification = nil
	data, _ := encodeManifest(m)
	files["published/2024.json"] = &fstest.MapFile{Data: data}
	p := NewProvider(files)
	years, err := p.Years(context.Background())
	if err != nil || !reflect.DeepEqual(years, []int{2026, 2027}) {
		t.Fatalf("damaged year poisoned catalog: %v %v", years, err)
	}
	for year, want := range map[int]error{2024: ErrYearUnavailable, 2025: ErrUnavailable, 2030: ErrYearUnavailable} {
		if _, err = p.Year(context.Background(), year); !errors.Is(err, want) {
			t.Fatalf("year %d: %v", year, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = p.Years(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel ignored")
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestImportFetchFailureAndAllowlist(t *testing.T) {
	called := 0
	client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) { called++; return nil, fmt.Errorf("offline") })}
	if _, err := Fetch(context.Background(), client, 2026, testOptions().SourceURL); err == nil || called != 1 {
		t.Fatal("offline fetch should fail")
	}
	for _, url := range []string{"http://xmlcalendar.ru/data/ru/2026/calendar.xml", "https://xmlcalendar.ru.evil.test/data/ru/2026/calendar.xml", "https://xmlcalendar.ru/data/ru/2025/calendar.xml", "https://example.test/2026.xml"} {
		if _, err := Fetch(context.Background(), client, 2026, url); err == nil {
			t.Fatalf("untrusted URL accepted: %s", url)
		}
	}
	if called != 1 {
		t.Fatal("untrusted URL reached network")
	}
	client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", MaxSourceBytes+1))), Header: make(http.Header)}, nil
	})
	if _, err := Fetch(context.Background(), client, 2026, testOptions().SourceURL); err == nil {
		t.Fatal("unbounded source accepted")
	}
}
