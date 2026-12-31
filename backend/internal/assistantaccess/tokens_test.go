package assistantaccess

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAuthenticationBoundariesAndScope(t *testing.T) {
	finance, path := files(t)
	s, err := OpenOrCreate(finance, path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	owner, dataset := uuid.New(), uuid.New()
	now := time.Date(2026, 12, 1, 10, 0, 0, 123, time.UTC)
	for _, ttl := range []time.Duration{0, -1, 90*24*time.Hour + 1} {
		if _, err := s.Issue(ctx, owner, dataset, now, ttl); err == nil {
			t.Fatal("accepted bad TTL")
		}
	}
	token, err := s.Issue(ctx, owner, dataset, now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(token))
	if bytes.Contains(raw, []byte(token)) || !bytes.Contains(raw, digest[:]) {
		t.Fatal("credential not stored as binary digest only")
	}
	s, err = Open(finance, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, id, err := s.Authenticate(ctx, token, dataset, now)
	if err != nil || got != owner || id == uuid.Nil {
		t.Fatal("reopen failed")
	}
	if _, _, err = s.Authenticate(ctx, token, dataset, now.Add(time.Hour-1)); err != nil {
		t.Fatal("early expiry")
	}
	reject := func(input string, db uuid.UUID, at time.Time, want error) {
		t.Helper()
		got, key, err := s.Authenticate(ctx, input, db, at)
		if !errors.Is(err, want) || got != uuid.Nil || key != uuid.Nil {
			t.Fatal("unexpected authentication result")
		}
	}
	reject(token, dataset, now.Add(-1), ErrInvalidToken)
	reject(token, dataset, now.Add(time.Hour), ErrInvalidToken)
	reject(token, uuid.New(), now, ErrInvalidToken)
	for _, bad := range []string{"", owner.String(), id.String(), " " + token, token + " ", token + "=", strings.ToUpper(token), token[:len(token)-1], token[:len(token)-2] + "!!"} {
		reject(bad, dataset, now, ErrInvalidToken)
	}
	if _, err := s.db.Exec("UPDATE tokens SET scope='other'"); err != nil {
		t.Fatal(err)
	}
	reject(token, dataset, now, ErrInsufficientScope)
	reject(token, dataset, now.Add(time.Hour), ErrInvalidToken)
	reject(token, uuid.New(), now, ErrInvalidToken)
	if _, err := s.db.Exec("DROP TABLE tokens"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Authenticate(ctx, token, dataset, now); err == nil || errors.Is(err, ErrInvalidToken) || errors.Is(err, ErrInsufficientScope) {
		t.Fatal("storage failure not distinguished")
	}
}

func TestConcurrentCredentialsAndRevocation(t *testing.T) {
	finance, path := files(t)
	a, err := OpenOrCreate(finance, path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(finance, path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	dataset := uuid.New()
	now := time.Now().UTC()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Go(func() {
			issuer, reader := a, b
			if i%2 == 1 {
				issuer, reader = reader, issuer
			}
			owner := uuid.New()
			token, err := issuer.Issue(ctx, owner, dataset, now, 90*24*time.Hour)
			if err != nil {
				t.Error("issue failed")
				return
			}
			got, key, err := reader.Authenticate(ctx, token, dataset, now)
			if err != nil || got != owner {
				t.Error("wrong owner or invalid token")
				return
			}
			if err := issuer.Revoke(ctx, dataset, key, now.Add(time.Minute)); err != nil {
				t.Error("revoke failed")
				return
			}
			if _, _, err := reader.Authenticate(ctx, token, dataset, now.Add(time.Minute)); !errors.Is(err, ErrInvalidToken) {
				t.Error("access after revoke")
			}
		})
	}
	wg.Wait()
}

func TestFailedIssueAndRevocationAreAtomic(t *testing.T) {
	finance, path := files(t)
	s, err := OpenOrCreate(finance, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	dataset, owner := uuid.New(), uuid.New()
	now := time.Now()
	if _, err := s.db.Exec("CREATE TRIGGER fail_insert AFTER INSERT ON tokens BEGIN SELECT RAISE(ABORT,'synthetic'); END"); err != nil {
		t.Fatal(err)
	}
	if secret, err := s.Issue(ctx, owner, dataset, now, time.Hour); err == nil || secret != "" {
		t.Fatal("secret exposed on failed write")
	}
	if items, err := s.List(ctx, dataset); err != nil || len(items) != 0 {
		t.Fatal("permission survived rollback")
	}
	if _, err := s.db.Exec("DROP TRIGGER fail_insert"); err != nil {
		t.Fatal(err)
	}
	secret, err := s.Issue(ctx, owner, dataset, now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, id, err := s.Authenticate(ctx, secret, dataset, now)
	if err != nil {
		t.Fatal("issued token failed")
	}
	if _, err := s.db.Exec("CREATE TRIGGER fail_revoke AFTER UPDATE ON tokens BEGIN SELECT RAISE(ABORT,'synthetic'); END"); err != nil {
		t.Fatal(err)
	}
	if err := s.Revoke(ctx, dataset, id, now); err == nil {
		t.Fatal("reported successful revoke")
	}
	if _, _, err := s.Authenticate(ctx, secret, dataset, now); err != nil {
		t.Fatal("failed revoke changed access")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Authenticate(ctx, secret, dataset, now); err == nil || errors.Is(err, ErrInvalidToken) {
		t.Fatal("permission loss should fail as a store error")
	}
}
