//go:build unix

package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
	"github.com/google/uuid"
)

func TestRestoreDBRejectsOldQueue(t *testing.T) {
	ctx := t.Context()
	dir, _, _ := fixture(t)
	must(t, run(ctx, io.Discard, "init-db"))
	path := filepath.Join(dir, "demo.db")
	source, err := sqlite.OpenExisting(ctx, path)
	must(t, err)
	id, err := source.DatasetID(ctx)
	must(t, err)
	user, err := source.ProvisionUser(ctx, "demo")
	must(t, err)

	// Submit an ordinary payment through the same handler used by the demo.
	post := func(store *sqlite.Store, command uuid.UUID, status int) {
		t.Helper()
		app := service.New(store)
		app.Now = func() time.Time { return time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC) }
		body := fmt.Sprintf(`{"command_id":%q,"expected_dataset_id":%q,"funding_aware":true,
			"plan":{"date":"2026-07-01","kind":"EXPENSE","necessity":"REQUIRED","amount":{"amount":10000,"currency":"RUB"},"comment":"test","category_id":null,"goal_id":null},
			"fact":{"effective_at":"2026-07-01T12:00:00+03:00","goal_id":null}}`, command.String(), id.String())
		req := httptest.NewRequest(http.MethodPost, "/api/v1/operations/create", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+user.ID.String())
		w := httptest.NewRecorder()
		httptransport.NewRouter(app).ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("status %d, want %d", w.Code, status)
		}
		if status == http.StatusConflict {
			var result struct{ Error struct{ Code string } }
			must(t, json.Unmarshal(w.Body.Bytes(), &result))
			if result.Error.Code != "DATASET_CHANGED" {
				t.Fatal("old queue was not rejected by dataset")
			}
		}
	}
	command := uuid.New()
	post(source, command, http.StatusOK)
	before, err := source.FinancialSnapshot(ctx, user.ID)
	must(t, err)
	must(t, source.Close())
	original, err := os.ReadFile(path)
	must(t, err)

	var out bytes.Buffer
	must(t, run(ctx, &out, "restore-db"))
	unchanged, err := os.ReadFile(path)
	must(t, err)
	if out.Len() != 0 || !bytes.Equal(original, unchanged) {
		t.Fatal("restore changed source or emitted output")
	}
	dest := filepath.Join(dir, "restored.db")
	restored, err := sqlite.OpenExisting(ctx, dest)
	must(t, err)
	defer restored.Close()
	current, err := restored.DatasetID(ctx)
	must(t, err)
	if current == id {
		t.Fatal("old dataset retained")
	}
	post(restored, command, http.StatusConflict)    // A committed receipt exists.
	post(restored, uuid.New(), http.StatusConflict) // Queued before restoration.
	after, err := restored.FinancialSnapshot(ctx, user.ID)
	must(t, err)
	if len(after.Occurrences) != 1 || after.Occurrences[0].Amount.Amount != 10000 || !reflect.DeepEqual(before, after) {
		t.Fatal("payment history changed")
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dest)+"?mode=ro")
	must(t, err)
	defer db.Close()
	var count int
	var saved string
	must(t, db.QueryRow("SELECT count(*),min(command_id) FROM operation_commands").Scan(&count, &saved))
	if count != 1 || saved != command.String() {
		t.Fatal("receipts changed")
	}
}
