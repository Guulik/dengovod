//go:build unix

package main_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/alshatilov/dengovod/backend/internal/rules"
	"github.com/google/uuid"
)

func TestPlayHotReloadInRunningServer(t *testing.T) {
	e := newAssistantRun(t)
	file := filepath.Join(e.dir, "values.yaml")
	update := func(s string) {
		t.Helper()
		if err := os.WriteFile(file+".tmp", []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(file+".tmp", file); err != nil {
			t.Fatal(err)
		}
	}
	update("achievements: true\nboss: false\nchallenges: true\n")
	stop := e.start(false, "DENGOVOD_RULES_FILE="+file)
	defer stop()
	var session struct{ Token string }
	if json.Unmarshal(e.call("POST", "/api/v1/auth/login", "", `{"login":"file-rules-test"}`, 200), &session) != nil || session.Token == "" {
		t.Fatal("no login")
	}
	e.private = append(e.private, session.Token, "rejected-value-do-not-log")
	call := func(url string) []byte { return e.call("GET", "/api/v1/"+url, session.Token, "", 200) }
	type result struct {
		Available rules.Flags
		Enabled   bool
		Version   string
	}
	read := func() result {
		var res result
		if err := json.Unmarshal(call("play"), &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	a := read()
	if a.Available != (rules.Flags{Achievements: true, Challenges: true}) || a.Enabled {
		t.Fatal("wrong initial settings")
	}
	baseline := string(call("savings/progress"))
	e.call("POST", "/api/v1/play", session.Token, fmt.Sprintf(`{"command_id":"%s","expected_version":%q,"action":"enable"}`, uuid.New(), a.Version), 200)
	update("achievements: false\nboss: true\nchallenges: false\n")
	b := read()
	if b.Available != (rules.Flags{Boss: true}) || !b.Enabled {
		t.Fatal("flags were not updated on the running server")
	}
	update("boss: rejected-value-do-not-log\n")
	if got := read(); got != b {
		t.Fatal("invalid file changed the operator or user settings")
	}
	update("achievements: false\nboss: false\nchallenges: false\n")
	if got := read(); got.Available != (rules.Flags{}) || !got.Enabled || got.Version != b.Version {
		t.Fatal("personal choice lost")
	}
	if string(call("savings/progress")) != baseline {
		t.Fatal("play changed financial progress")
	}
	e.call("POST", "/api/v1/calculators/cushion/calendar", session.Token, `{"reserve_kopecks":0}`, 200)
	update("achievements: true\nboss: true\nchallenges: true\n")
	if got := read(); got.Available != (rules.Flags{Achievements: true, Boss: true, Challenges: true}) || !got.Enabled {
		t.Fatal("recovery failed")
	}
}
