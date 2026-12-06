package productioncalendar

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"reflect"
	"sort"
	"strings"
	"time"
)

//go:embed data
var embedded embed.FS

type Provider interface {
	Years(context.Context) ([]int, error)
	Year(context.Context, int) (Calendar, error)
}
type Registry struct{ source fs.FS }

func NewProvider(source fs.FS) *Registry { return &Registry{source: source} }
func Embedded() Provider                 { source, _ := fs.Sub(embedded, "data"); return NewProvider(source) }

type Verification struct {
	SourceSHA256 string    `json:"source_sha256"`
	VerifiedBy   string    `json:"verified_by"`
	VerifiedAt   time.Time `json:"verified_at"`
	References   []string  `json:"references"`
}
type Manifest struct {
	Country           string        `json:"country"`
	Year              int           `json:"year"`
	Status            string        `json:"status"`
	Source            Source        `json:"source"`
	UpstreamCommit    string        `json:"upstream_commit,omitempty"`
	NormalizerVersion int           `json:"normalizer_version"`
	Revision          string        `json:"revision"`
	Verification      *Verification `json:"verification"`
}

func decodeManifest(data []byte) (Manifest, error) {
	var value Manifest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return value, fmt.Errorf("trailing manifest content")
	}
	return value, nil
}
func readBounded(source fs.FS, path string) ([]byte, error) {
	file, err := source.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxSourceBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxSourceBytes {
		return nil, fmt.Errorf("calendar file exceeds size limit")
	}
	return data, nil
}
func verificationValid(v *Verification) bool {
	if v == nil || !digestPattern.MatchString(v.SourceSHA256) || strings.TrimSpace(v.VerifiedBy) == "" || v.VerifiedAt.IsZero() || len(v.References) == 0 {
		return false
	}
	for _, ref := range v.References {
		if !referenceURL(ref) {
			return false
		}
	}
	return true
}
func loadCalendar(source fs.FS, manifest Manifest) (Calendar, error) {
	var empty Calendar
	if manifest.Country != "RU" || manifest.Year < 1 || manifest.Year > 9999 || manifest.NormalizerVersion != NormalizerVersion || !digestPattern.MatchString(manifest.Source.SHA256) || manifest.Source.Name != "XMLCalendar" || manifest.Source.RetrievedAt.IsZero() || trustedURL(manifest.Source.URL, manifest.Year) != nil {
		return empty, fmt.Errorf("invalid manifest metadata")
	}
	if manifest.Status != "CANDIDATE" && manifest.Status != "VERIFIED" {
		return empty, fmt.Errorf("invalid manifest status")
	}
	if manifest.Status == "VERIFIED" && !verificationValid(manifest.Verification) {
		return empty, fmt.Errorf("missing verification evidence")
	}
	if manifest.Status == "VERIFIED" && manifest.Verification.SourceSHA256 != manifest.Source.SHA256 {
		return empty, fmt.Errorf("verification source checksum mismatch")
	}
	data, err := readBounded(source, "objects/"+manifest.Source.SHA256+".xml")
	if err != nil {
		return empty, err
	}
	if Hash(data) != manifest.Source.SHA256 {
		return empty, fmt.Errorf("source checksum mismatch")
	}
	calendar, err := Normalize(data, manifest.Year)
	if err != nil {
		return empty, err
	}
	if calendar.Revision != manifest.Revision || !reflect.DeepEqual(calendar.Source.SourceDate, manifest.Source.SourceDate) {
		return empty, fmt.Errorf("normalized revision or source date mismatch")
	}
	calendar.Source = manifest.Source
	calendar.Status = manifest.Status
	return calendar, nil
}
func (p *Registry) Year(ctx context.Context, year int) (Calendar, error) {
	var empty Calendar
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if year < 1 || year > 9999 {
		return empty, ErrYearUnavailable
	}
	data, err := readBounded(p.source, fmt.Sprintf("published/%04d.json", year))
	if errors.Is(err, fs.ErrNotExist) {
		return empty, ErrYearUnavailable
	}
	if err != nil {
		return empty, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	manifest, err := decodeManifest(data)
	if err != nil || manifest.Year != year {
		return empty, fmt.Errorf("%w: invalid manifest for %d", ErrUnavailable, year)
	}
	if manifest.Status == "CANDIDATE" {
		return empty, ErrYearUnavailable
	}
	calendar, err := loadCalendar(p.source, manifest)
	if err != nil {
		return empty, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	return calendar, nil
}
func (p *Registry) Years(ctx context.Context) ([]int, error) {
	years := []int{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(p.source, "published")
	if errors.Is(err, fs.ErrNotExist) {
		return years, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	for _, entry := range entries {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		year, err := ParseYear(strings.TrimSuffix(entry.Name(), ".json"))
		if err != nil {
			continue
		}
		if _, err = p.Year(ctx, year); err == nil {
			years = append(years, year)
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	sort.Ints(years)
	return years, nil
}
