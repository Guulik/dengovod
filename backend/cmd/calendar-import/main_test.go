package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/alshatilov/dengovod/backend/internal/productioncalendar"
	"os"
	"path/filepath"
	"testing"
)

func TestCLISeparatesCandidateAndVerifiedPublication(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(t.TempDir(), "calendar.xml")
	raw := []byte(`<calendar year="2026"><holidays/><days><day d="02.03" t="1"/></days></calendar>`)
	if err := os.WriteFile(input, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"-dir", dir, "-year", "2026", "-input", input, "-source-url", "https://xmlcalendar.ru/data/ru/2026/calendar.xml"}
	var output bytes.Buffer
	if err := run(context.Background(), args, &output); err != nil {
		t.Fatal(err)
	}
	var report productioncalendar.ImportReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "published", "2026.json")); !os.IsNotExist(err) {
		t.Fatal("download published candidate")
	}
	publish := []string{"-dir", dir, "-year", "2026", "-publish", "-revision", report.Revision, "-verified-by", "test-reviewer", "-reference", "https://example.test/primary"}
	if err := run(context.Background(), publish, &bytes.Buffer{}); err == nil {
		t.Fatal("publication accepted without explicit verified SHA")
	}
	if err := run(context.Background(), append(publish, "-source-sha256", productioncalendar.Hash(raw)), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	calendar, err := productioncalendar.NewProvider(os.DirFS(dir)).Year(context.Background(), 2026)
	if err != nil || calendar.Status != "VERIFIED" {
		t.Fatalf("publication failed: %+v %v", calendar, err)
	}
	if err := run(context.Background(), append(args, "-publish"), &bytes.Buffer{}); err == nil {
		t.Fatal("combined import/publication accepted")
	}
}
