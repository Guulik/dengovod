package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/rules"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if os.Getenv("ASSISTANT_ADDR") != "" {
		log.Print("assistant API v1 is disabled; ignoring ASSISTANT_ADDR")
	}
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if err := run(ctx, addr, os.Getenv("DATABASE_PATH")); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, addr, financePath string) error {
	ui, err := net.Listen("tcp", addr)
	if err != nil {
		return errors.New("cannot bind HTTP_ADDR")
	}
	defer ui.Close()
	store, err := sqlite.Open(financePath)
	if err != nil {
		return errors.New("cannot open or migrate financial database")
	}
	defer store.Close()
	app := service.New(store, service.WithRules(rules.New(os.Getenv("DENGOVOD_RULES_FILE"))))
	server := &http.Server{
		Handler:           httptransport.NewRouter(app),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("dengovod backend listening on %s", ui.Addr())
	return serve(ctx, ui, server)
}

func serve(ctx context.Context, listener net.Listener, server *http.Server) error {
	finished := make(chan error, 1)
	go func() { finished <- server.Serve(listener) }()
	select {
	case <-ctx.Done():
		drain, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := server.Shutdown(drain)
		if err != nil {
			_ = server.Close()
		}
		<-finished
		return err
	case err := <-finished:
		if !errors.Is(err, http.ErrServerClosed) {
			return errors.New("HTTP listener stopped unexpectedly")
		}
		return nil
	}
}
