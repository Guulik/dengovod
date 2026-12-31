package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/assistantaccess"
	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/google/uuid"
)

func invoke(t *testing.T, ok bool, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	err := run(t.Context(), args, &out)
	if (err == nil) != ok {
		t.Fatal("unexpected CLI status")
	}
	if !ok && out.Len() != 0 {
		t.Fatal("unexpected output on failure")
	}
	return strings.TrimSpace(out.String())
}

func TestIssueRequiresExistingOwnerAndExplicitFiles(t *testing.T) {
	dir := t.TempDir()
	finance, keys := filepath.Join(dir, "finance.db"), filepath.Join(dir, "keys.db")
	missing := uuid.New()
	t.Setenv("DATABASE_PATH", finance)
	t.Setenv("ASSISTANT_CREDENTIALS_PATH", keys)
	invoke(t, false, "issue", "--owner", missing.String())
	if _, err := os.Stat(finance); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created missing finance DB")
	}
	db, err := sqlite.Open(finance)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	invoke(t, false, "issue", "--owner", missing.String())
	if _, err := db.UserByID(t.Context(), missing); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal("unexpected owner lookup")
	}
	owner, err := db.ProvisionUser(t.Context(), "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	for _, ttl := range []string{"0", "-1s", "2160h1ns", "invalid"} {
		invoke(t, false, "issue", "--owner", owner.ID.String(), "--ttl", ttl)
	}
	invoke(t, false, "issue", "--owner", owner.ID.String(), "unexpected")
	invoke(t, false, "issue", "--owner", "invalid")
	invoke(t, false, "list")
	invoke(t, false, "revoke", uuid.NewString())
	if _, err := os.Stat(keys); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed command created credentials")
	}
	t.Setenv("ASSISTANT_CREDENTIALS_PATH", "")
	invoke(t, false, "issue", "--owner", owner.ID.String())
	t.Setenv("ASSISTANT_CREDENTIALS_PATH", keys)
	t.Setenv("DATABASE_PATH", "")
	invoke(t, false, "issue", "--owner", owner.ID.String())
}

func TestIssueListRevokeAndRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	finance, keys := filepath.Join(dir, "finance.db"), filepath.Join(dir, "keys.db")
	t.Setenv("DATABASE_PATH", finance)
	t.Setenv("ASSISTANT_CREDENTIALS_PATH", keys)
	db, err := sqlite.Open(finance)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := db.ProvisionUser(ctx, "local-owner")
	if err != nil {
		t.Fatal(err)
	}
	dataset, err := db.DatasetID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(finance)
	if err != nil {
		t.Fatal(err)
	}
	secret := invoke(t, true, "issue", "--owner", owner.ID.String())
	if len(strings.Fields(secret)) != 1 {
		t.Fatal("expected a single credential")
	}
	creds, err := assistantaccess.Open(finance, keys)
	if err != nil {
		t.Fatal(err)
	}
	defer creds.Close()
	id, keyID, err := creds.Authenticate(ctx, secret, dataset, time.Now())
	if err != nil || id != owner.ID || keyID == uuid.Nil {
		t.Fatal("issued token failed")
	}
	listed := invoke(t, true, "list")
	digest := sha256.Sum256([]byte(secret))
	if !strings.Contains(listed, keyID.String()) || strings.Contains(listed, secret) || strings.Contains(listed, hex.EncodeToString(digest[:])) || strings.Contains(listed, owner.ID.String()) || strings.Contains(listed, owner.Login) {
		t.Fatal("unsafe or incomplete token metadata")
	}
	if after, err := os.ReadFile(finance); err != nil || !bytes.Equal(after, backup) {
		t.Fatal("CLI modified finance data")
	}
	other := invoke(t, true, "issue", "--owner", owner.ID.String(), "--ttl", "2160h")
	var metadata []assistantaccess.Metadata
	if err := json.Unmarshal([]byte(invoke(t, true, "list")), &metadata); err != nil || len(metadata) != 2 {
		t.Fatal("expected two permissions")
	}
	for _, m := range metadata {
		want := 90 * 24 * time.Hour
		if m.ID == keyID {
			want = 30 * 24 * time.Hour
		}
		if m.Scope != "finance:read" || m.RevokedAt != nil || m.ExpiresAt.Sub(m.IssuedAt) != want {
			t.Fatal("invalid TTL or metadata")
		}
	}
	replacement := filepath.Join(dir, "replacement.db")
	second, err := sqlite.Open(replacement)
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_PATH", replacement)
	if invoke(t, true, "list") != "[]" {
		t.Fatal("list exposed another dataset")
	}
	invoke(t, false, "revoke", keyID.String())
	if _, _, err := creds.Authenticate(ctx, secret, dataset, time.Now()); err != nil {
		t.Fatal("other dataset revoked credential")
	}
	t.Setenv("DATABASE_PATH", finance)
	invoke(t, true, "revoke", keyID.String())
	invoke(t, true, "revoke", keyID.String())
	if got, _, err := creds.Authenticate(ctx, other, dataset, time.Now()); err != nil || got != owner.ID {
		t.Fatal("revocation affected second token")
	}
	if err := os.WriteFile(finance, backup, 0600); err != nil {
		t.Fatal(err)
	}
	restored, err := sqlite.Open(finance)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	restoredID, err := restored.DatasetID(ctx)
	if err != nil || restoredID != dataset {
		t.Fatal("restored identity changed")
	}
	if _, _, err := creds.Authenticate(ctx, secret, restoredID, time.Now()); !errors.Is(err, assistantaccess.ErrInvalidToken) {
		t.Fatal("restored finance backup revived revoked credential")
	}
}
