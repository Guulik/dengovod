package rules

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const on = "achievements: true\nboss: true\nchallenges: false\n"
const off = "achievements: false\nboss: false\nchallenges: true\n"

func TestRulesReload(t *testing.T) {
	file := filepath.Join(t.TempDir(), "values.yaml")
	if got := New("").Snapshot(); got != (Flags{true, true, true}) {
		t.Fatal(got)
	}
	s := New(file)
	if got := s.Snapshot(); got != (Flags{}) {
		t.Fatal("invalid first file allowed play")
	}
	write := func(txt string) {
		if err := os.WriteFile(file+".tmp", []byte(txt), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(file+".tmp", file); err != nil {
			t.Fatal(err)
		}
	}
	write(on)
	first := s.Snapshot()
	if first != (Flags{true, true, false}) {
		t.Fatal(first)
	}
	for _, bad := range []string{"", "[", "boss: true", on + "---\n" + off, on + "extra: 2", on + "boss: false", strings.Replace(off, "boss", "typo", 1), strings.Replace(off, "boss", "achievements", 1), strings.Replace(off, "true", "null", 1), strings.Replace(off, "true", "yes", 1), strings.Replace(off, "true", "'true'", 1), off + "#" + strings.Repeat("x", limit)} {
		write(bad)
		if got := s.Snapshot(); got != first {
			t.Fatal("partial reload", got)
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot() != first {
		t.Fatal("lost state when file unavailable")
	}
	write(off)
	if s.Snapshot() != (Flags{false, false, true}) || first != (Flags{true, true, false}) {
		t.Fatal("mixed snapshot")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 120 {
				got := s.Snapshot()
				if got != first && got != (Flags{false, false, true}) {
					t.Error(got)
					return
				}
			}
		})
	}
	for range 15 {
		write(on)
		write(off)
	}
	wg.Wait()
}
