// Command demo serves a single-machine HTTPS rehearsal using synthetic data.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Stdout, os.Args[1:]...); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, out io.Writer, args ...string) error {
	for _, name := range []string{"DATABASE_PATH", "HTTP_ADDR", "ASSISTANT_ADDR", "ASSISTANT_CREDENTIALS_PATH"} {
		if os.Getenv(name) != "" {
			return errors.New("unset " + name + " before starting demo")
		}
	}
	dir := os.Getenv("DEMO_DIR")
	if err := checkDir(dir); err != nil {
		return err
	}
	if len(args) == 1 {
		switch args[0] {
		case "init-db":
			return initDB(ctx, dir)
		case "restore-db":
			return restoreDB(ctx, dir)
		case "check-db":
			_, err := checkDB(ctx, dir)
			return err
		}
	}
	if len(args) != 0 {
		return errors.New("usage: demo [init-db|check-db|restore-db]")
	}
	addr := os.Getenv("DEMO_HTTPS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8443"
	}
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || ap.Addr() != netip.MustParseAddr("127.0.0.1") || ap.String() != addr {
		return errors.New("DEMO_HTTPS_ADDR must be 127.0.0.1:port")
	}
	dist := os.Getenv("DEMO_DIST")
	cert, err := checkFiles(dir, dist)
	if err != nil {
		return err
	}
	files, err := loadDist(dist)
	if err != nil {
		return errors.New("invalid DEMO_DIST production files")
	}
	public, err := net.Listen("tcp4", addr)
	if err != nil {
		return errors.New("cannot bind DEMO_HTTPS_ADDR")
	}
	defer public.Close()
	local, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return errors.New("cannot bind internal demo listener")
	}
	defer local.Close()

	expected, err := checkDB(ctx, dir)
	if err != nil {
		return err
	}
	store, err := sqlite.Open(filepath.Join(dir, "demo.db"))
	if err != nil {
		return errors.New("cannot open demo database")
	}
	defer store.Close()
	if id, err := store.DatasetID(ctx); err != nil || id.String() != expected {
		return errors.New("cannot verify demo database")
	}

	router := httptransport.NewRouter(service.New(store))
	proxy, guarded := localProxy(local.Addr().String(), router)
	defer proxy.Transport.(*http.Transport).CloseIdleConnections()
	host := public.Addr().String()
	inner := demoServer(guarded)
	outer := demoServer(frontend(host, store, proxy, files))
	outer.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	done := make(chan error, 2)
	go func() { done <- inner.Serve(local) }()
	go func() { done <- outer.ServeTLS(public, "", "") }()
	if _, err = fmt.Fprintln(out, "https://"+host); err != nil {
		err = errors.New("cannot report demo address")
	} else {
		select {
		case <-ctx.Done():
		case <-done:
			err = errors.New("demo listener stopped unexpectedly")
		}
	}
	// Drain proxy requests before stopping their upstream or closing SQLite.
	drain, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, server := range []*http.Server{outer, inner} {
		if server.Shutdown(drain) != nil {
			_ = server.Close()
			err = errors.New("demo shutdown timed out")
		}
	}
	return err
}

func demoServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 20 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
		DisableGeneralOptionsHandler: true, ErrorLog: log.New(io.Discard, "", 0),
	}
}
