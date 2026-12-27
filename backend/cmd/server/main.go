package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/assistantaccess"
	"github.com/alshatilov/dengovod/backend/internal/domain"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/alshatilov/dengovod/backend/internal/service"
	httptransport "github.com/alshatilov/dengovod/backend/internal/transport/http"
	"github.com/alshatilov/dengovod/backend/internal/transport/integration"
	"github.com/google/uuid"
)

type config struct {
	uiAddr, assistantAddr        string
	financePath, credentialsPath string
}

func (c config) validate() error {
	if c.assistantAddr == "" {
		return nil
	}
	addr, err := netip.ParseAddrPort(c.assistantAddr)
	if err != nil || addr.Addr() != netip.MustParseAddr("127.0.0.1") || addr.Port() == 0 {
		return errors.New("ASSISTANT_ADDR must be 127.0.0.1 and an explicit port in 1..65535")
	}
	if strings.TrimSpace(c.financePath) == "" || strings.TrimSpace(c.credentialsPath) == "" {
		return errors.New("integration requires DATABASE_PATH and ASSISTANT_CREDENTIALS_PATH")
	}
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	cfg := config{
		uiAddr: os.Getenv("HTTP_ADDR"), assistantAddr: os.Getenv("ASSISTANT_ADDR"),
		financePath: os.Getenv("DATABASE_PATH"), credentialsPath: os.Getenv("ASSISTANT_CREDENTIALS_PATH"),
	}
	if cfg.uiAddr == "" {
		cfg.uiAddr = ":8080"
	}
	if err := run(ctx, cfg); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, cfg config) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	ui, err := net.Listen("tcp", cfg.uiAddr)
	if err != nil {
		return errors.New("cannot bind HTTP_ADDR")
	}
	defer ui.Close()

	var local net.Listener
	var access *assistantaccess.Store
	if cfg.assistantAddr != "" {
		local, err = net.Listen("tcp4", cfg.assistantAddr)
		if err != nil {
			return errors.New("cannot bind ASSISTANT_ADDR")
		}
		defer local.Close()
		access, err = assistantaccess.Open(cfg.financePath, cfg.credentialsPath)
		if err != nil {
			return errors.New("cannot open separate assistant credentials, check paths and permissions")
		}
		defer access.Close()
	}

	store, err := sqlite.Open(cfg.financePath)
	if err != nil {
		return errors.New("cannot open or migrate financial database")
	}
	defer store.Close()
	app := service.New(store)
	servers := []endpoint{{ui, &http.Server{
		Handler:           httptransport.NewRouter(app),
		ReadHeaderTimeout: 5 * time.Second,
	}}}
	if local != nil {
		if _, err := store.DatasetID(ctx); err != nil {
			return errors.New("invalid financial dataset identity")
		}
		router := integration.NewRouter(app, authenticator(store, access))
		servers = append(servers, endpoint{local, &http.Server{
			Handler: router, DisableGeneralOptionsHandler: true,
			ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second,
			WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second,
			MaxHeaderBytes: 8 << 10, ErrorLog: log.New(io.Discard, "", 0),
		}})
	}
	log.Printf("dengovod backend listening on %s", ui.Addr())
	return serve(ctx, servers)
}

func authenticator(store *sqlite.Store, access *assistantaccess.Store) func(context.Context, string) (uuid.UUID, uuid.UUID, error) {
	return func(ctx context.Context, token string) (uuid.UUID, uuid.UUID, error) {
		dataset, err := store.DatasetID(ctx)
		if err != nil {
			return uuid.Nil, uuid.Nil, err
		}
		owner, id, err := access.Authenticate(ctx, token, dataset, time.Now().UTC())
		if err != nil {
			return uuid.Nil, uuid.Nil, err
		}
		if _, err := store.UserByID(ctx, owner); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				err = assistantaccess.ErrInvalidToken
			}
			return uuid.Nil, uuid.Nil, err
		}
		return owner, id, nil
	}
}

type endpoint struct {
	listener net.Listener
	server   *http.Server
}

func serve(ctx context.Context, servers []endpoint) error {
	finished := make(chan error, len(servers))
	for _, s := range servers {
		go func() { finished <- s.server.Serve(s.listener) }()
	}
	var result error
	running := len(servers)
	select {
	case <-ctx.Done():
	case err := <-finished:
		running--
		if !errors.Is(err, http.ErrServerClosed) {
			result = errors.New("HTTP listener stopped unexpectedly")
		}
	}
	// Stop accepting on both ports immediately, then drain in-flight requests.
	drain, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stopped := make(chan error, len(servers))
	for _, s := range servers {
		go func() {
			err := s.server.Shutdown(drain)
			if err != nil {
				_ = s.server.Close()
			}
			stopped <- err
		}()
	}
	for range servers {
		result = errors.Join(result, <-stopped)
	}
	// Shutdown can race with the start of Serve. Wait for every listener
	// to be closed before releasing the databases or reporting success.
	for range running {
		if err := <-finished; !errors.Is(err, http.ErrServerClosed) {
			result = errors.Join(result, errors.New("HTTP listener stopped unexpectedly"))
		}
	}
	return result
}
