package productioncalendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

type ImportOptions struct {
	Year           int
	SourceURL      string
	RetrievedAt    time.Time
	UpstreamCommit string
}
type ImportReport struct {
	Year             int      `json:"year"`
	Revision         string   `json:"revision"`
	PreviousRevision string   `json:"previous_revision,omitempty"`
	ChangedDates     []string `json:"changed_dates"`
	Unchanged        bool     `json:"unchanged"`
}

func referenceURL(text string) bool {
	u, err := url.Parse(text)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}
func trustedURL(text string, year int) error {
	u, err := url.Parse(text)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Port() != "" {
		return fmt.Errorf("untrusted XMLCalendar URL")
	}
	if u.Host == "xmlcalendar.ru" && u.Path == fmt.Sprintf("/data/ru/%04d/calendar.xml", year) {
		return nil
	}
	if u.Host == "raw.githubusercontent.com" {
		parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
		if len(parts) == 6 && parts[0] == "xmlcalendar" && parts[1] == "data" && parts[2] != "" && parts[3] == "ru" && parts[4] == fmt.Sprintf("%04d", year) && parts[5] == "calendar.xml" {
			return nil
		}
	}
	return fmt.Errorf("untrusted XMLCalendar URL for year %d", year)
}

// Fetch is a developer import operation, never called by the API provider.
func Fetch(ctx context.Context, client *http.Client, year int, sourceURL string) ([]byte, error) {
	if year < 1 || year > 9999 {
		return nil, fmt.Errorf("invalid year")
	}
	if err := trustedURL(sourceURL, year); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if client == nil {
		client = http.DefaultClient
	}
	copyClient := *client
	copyClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return fmt.Errorf("too many redirects")
		}
		return trustedURL(req.URL.String(), year)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return nil, err
	}
	response, err := copyClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("XMLCalendar returned HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, MaxSourceBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxSourceBytes {
		return nil, fmt.Errorf("XML source exceeds size limit")
	}
	return data, nil
}

func atomicWrite(ctx context.Context, path string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".calendar-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	if err = file.Chmod(0o644); err != nil {
		file.Close()
		return err
	}
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// Immutable objects are installed first. Only the final manifest rename
	// changes the active version, so a failed write cannot expose a mixed pair.
	return os.Rename(name, path)
}

func encodeManifest(value Manifest) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	return append(data, '\n'), err
}

func Stage(ctx context.Context, dir string, data []byte, options ImportOptions) (ImportReport, error) {
	var report ImportReport
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if err := trustedURL(options.SourceURL, options.Year); err != nil {
		return report, err
	}
	if options.RetrievedAt.IsZero() {
		return report, fmt.Errorf("retrieved_at is required")
	}
	calendar, err := Normalize(data, options.Year)
	if err != nil {
		return report, err
	}
	calendar.Source.URL = options.SourceURL
	calendar.Source.RetrievedAt = options.RetrievedAt.UTC()
	manifest := Manifest{Country: "RU", Year: options.Year, Status: "CANDIDATE", Source: calendar.Source, UpstreamCommit: options.UpstreamCommit, NormalizerVersion: NormalizerVersion, Revision: calendar.Revision}
	report = ImportReport{Year: options.Year, Revision: calendar.Revision, ChangedDates: []string{}}
	source := os.DirFS(dir)
	previous, previousErr := NewProvider(source).Year(ctx, options.Year)
	if previousErr == nil {
		report.PreviousRevision = previous.Revision
		if previous.Revision == calendar.Revision {
			report.Unchanged = true
			return report, nil
		}
	}
	priorDays := map[string]Day{}
	for _, day := range previous.Days {
		priorDays[day.Date] = day
	}
	for _, day := range calendar.Days {
		if prior, ok := priorDays[day.Date]; !ok || !reflect.DeepEqual(day, prior) {
			report.ChangedDates = append(report.ChangedDates, day.Date)
		}
	}
	candidatePath := fmt.Sprintf("candidates/%04d.json", options.Year)
	if priorBytes, readErr := readBounded(source, candidatePath); readErr == nil {
		if prior, decodeErr := decodeManifest(priorBytes); decodeErr == nil && prior.Year == options.Year && prior.Status == "CANDIDATE" && prior.Revision == calendar.Revision {
			if _, err = loadCalendar(source, prior); err == nil {
				report.Unchanged = true
				return report, nil
			}
		}
	}
	objectPath := filepath.Join(dir, "objects", calendar.Source.SHA256+".xml")
	if stored, readErr := os.ReadFile(objectPath); readErr == nil {
		if Hash(stored) != calendar.Source.SHA256 {
			return report, fmt.Errorf("existing content-addressed object is damaged")
		}
	} else if errors.Is(readErr, os.ErrNotExist) {
		if err = atomicWrite(ctx, objectPath, data); err != nil {
			return report, err
		}
	} else {
		return report, readErr
	}
	encoded, err := encodeManifest(manifest)
	if err != nil {
		return report, err
	}
	if err = atomicWrite(ctx, filepath.Join(dir, filepath.FromSlash(candidatePath)), encoded); err != nil {
		return report, err
	}
	return report, nil
}

// Publish requires an explicitly selected candidate revision and independent
// verification evidence. Fetching or staging alone never marks a year verified.
func Publish(ctx context.Context, dir string, year int, revision string, verification Verification) (ImportReport, error) {
	var report ImportReport
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if year < 1 || year > 9999 || revision == "" || !verificationValid(&verification) {
		return report, fmt.Errorf("year, exact candidate revision and verification evidence are required")
	}
	source := os.DirFS(dir)
	data, err := readBounded(source, fmt.Sprintf("candidates/%04d.json", year))
	if err != nil {
		return report, err
	}
	manifest, err := decodeManifest(data)
	if err != nil {
		return report, err
	}
	if manifest.Year != year || manifest.Status != "CANDIDATE" || manifest.Revision != revision {
		return report, fmt.Errorf("candidate year, status or revision changed")
	}
	if verification.SourceSHA256 != manifest.Source.SHA256 {
		return report, fmt.Errorf("candidate bytes differ from independently verified source checksum")
	}
	calendar, err := loadCalendar(source, manifest)
	if err != nil {
		return report, err
	}
	report = ImportReport{Year: year, Revision: revision, ChangedDates: []string{}}
	if previous, err := NewProvider(source).Year(ctx, year); err == nil {
		report.PreviousRevision = previous.Revision
		if previous.Revision == revision {
			report.Unchanged = true
			return report, nil
		}
		for i, day := range calendar.Days {
			if !reflect.DeepEqual(day, previous.Days[i]) {
				report.ChangedDates = append(report.ChangedDates, day.Date)
			}
		}
	} else {
		for _, day := range calendar.Days {
			report.ChangedDates = append(report.ChangedDates, day.Date)
		}
	}
	manifest.Status = "VERIFIED"
	verification.VerifiedAt = verification.VerifiedAt.UTC()
	manifest.Verification = &verification
	encoded, err := encodeManifest(manifest)
	if err != nil {
		return report, err
	}
	if err = atomicWrite(ctx, filepath.Join(dir, "published", fmt.Sprintf("%04d.json", year)), encoded); err != nil {
		return report, err
	}
	return report, nil
}
