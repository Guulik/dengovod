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
)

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

func TestStartupFailuresReleasePortBeforeOpeningFinance(t *testing.T) {
	ui := loopback(t)
	addr := ui.Addr().String()
	dir := t.TempDir()
	path := filepath.Join(dir, "finance.db")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := run(ctx, addr, path); err == nil || err.Error() != "cannot bind HTTP_ADDR" {
		t.Fatal("occupied UI port was not rejected")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("failed startup created a database")
	}
	ui.Close()
	if err := run(ctx, addr, dir); err == nil {
		t.Fatal("accepted a directory as the database")
	}
	checkReleased(t, addr)
}

func TestListenerFailureStopsServer(t *testing.T) {
	ln := loopback(t)
	ln.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := serve(ctx, ln, &http.Server{}); err == nil || ctx.Err() != nil {
		t.Fatal("failed listener did not terminate the process promptly")
	}
}
