package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/assistantaccess"
	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/google/uuid"
)

func TestAssistantConfig(t *testing.T) {
	if err := (config{}).validate(); err != nil {
		t.Fatalf("default must disable integration: %v", err)
	}
	for _, addr := range []string{"127.0.0.1:1", "127.0.0.1:65535"} {
		cfg := config{assistantAddr: addr}
		if cfg.validate() == nil {
			t.Error("missing paths accepted")
		}
		cfg.credentialsPath = "credentials.db"
		if cfg.validate() == nil {
			t.Error("missing financial path accepted")
		}
		cfg.financePath = "finance.db"
		if err := cfg.validate(); err != nil {
			t.Error(err)
		}
		cfg.credentialsPath = " "
		if cfg.validate() == nil {
			t.Error("blank credentials path accepted")
		}
	}
	for _, addr := range []string{
		":80", "0.0.0.0:1234", "localhost:80", "[::]:80", "[::1]:80", "[::ffff:127.0.0.1]:80",
		"127.1:80", "127.0.0.2:80", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:", "127.0.0.1",
		"127.0.0.1:http", "127.0.0.1:80 ", " 127.0.0.1:80", "127.0.0.1:80/path", "user@127.0.0.1:80",
	} {
		cfg := config{assistantAddr: addr, financePath: "finance.db", credentialsPath: "credentials.db"}
		if cfg.validate() == nil {
			t.Errorf("accepted %q", addr)
		}
	}
}

func loopback(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

func checkReleased(t *testing.T, addr string) {
	t.Helper()
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		t.Fatalf("listener retained after failure: %v", err)
	}
	ln.Close()
}

func TestStartupFailuresReleasePortsBeforeOpeningFinance(t *testing.T) {
	ui, api := loopback(t), loopback(t)
	dir := t.TempDir()
	cfg := config{ui.Addr().String(), api.Addr().String(), filepath.Join(dir, "finance.db"), filepath.Join(dir, "keys.db")}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := run(ctx, cfg); err == nil || err.Error() != "cannot bind HTTP_ADDR" {
		t.Fatal("occupied UI port was not rejected")
	}
	ui.Close()
	if err := run(ctx, cfg); err == nil || err.Error() != "cannot bind ASSISTANT_ADDR" {
		t.Fatal("occupied integration port was not rejected")
	}
	checkReleased(t, cfg.uiAddr)
	api.Close()
	if err := run(ctx, cfg); err == nil {
		t.Fatal("missing files accepted")
	}
	checkReleased(t, cfg.uiAddr)
	checkReleased(t, cfg.assistantAddr)
	for _, path := range []string{cfg.financePath, cfg.credentialsPath} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Error("failed startup created a database")
		}
	}
}

func TestListenerFailureStopsSibling(t *testing.T) {
	first, second := loopback(t), loopback(t)
	first.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	err := serve(ctx, []endpoint{{first, &http.Server{}}, {second, &http.Server{}}})
	if err == nil || ctx.Err() != nil {
		t.Fatal("failed listener did not terminate the process promptly")
	}
	checkReleased(t, second.Addr().String())
}

func TestAuthenticatorRequiresExistingOwnerAndLiveStorage(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	finance, keys := filepath.Join(dir, "finance.db"), filepath.Join(dir, "keys.db")
	store, err := sqlite.Open(finance)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	dataset, err := store.DatasetID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	access, err := assistantaccess.OpenOrCreate(finance, keys)
	if err != nil {
		t.Fatal(err)
	}
	defer access.Close()
	auth := authenticator(store, access)
	owner := uuid.New()
	token, err := access.Issue(ctx, owner, dataset, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if user, key, err := auth(ctx, token); !errors.Is(err, assistantaccess.ErrInvalidToken) || user != uuid.Nil || key != uuid.Nil {
		t.Error("nonexistent owner accepted")
	}
	if _, err := store.UserByID(ctx, owner); !errors.Is(err, domain.ErrNotFound) {
		t.Error("authentication created a profile")
	}
	if err := os.Remove(keys); err != nil {
		t.Fatal(err)
	}
	if user, key, err := auth(ctx, token); err == nil || errors.Is(err, assistantaccess.ErrInvalidToken) || user != uuid.Nil || key != uuid.Nil {
		t.Error("storage failure must fail closed as unavailable")
	}
}
