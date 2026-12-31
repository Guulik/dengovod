// Command assistant-token manages read-only permissions locally.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/assistantaccess"
	"github.com/alshatilov/dengovod/backend/internal/repository/sqlite"
	"github.com/google/uuid"
)

const usage = "usage: assistant-token issue --owner <uuid> [--ttl <duration>] | list | revoke <token-id>"

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := run(ctx, os.Args[1:], os.Stdout)
	cancel()
	if err != nil {
		// Never echo flag values, environment paths or database errors.
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	financePath, keysPath := os.Getenv("DATABASE_PATH"), os.Getenv("ASSISTANT_CREDENTIALS_PATH")
	if strings.TrimSpace(financePath) == "" || strings.TrimSpace(keysPath) == "" {
		return errors.New("set DATABASE_PATH and ASSISTANT_CREDENTIALS_PATH")
	}
	finance, err := sqlite.OpenReadOnly(ctx, financePath)
	if err != nil {
		return errors.New("cannot read migrated financial database")
	}
	defer finance.Close()
	dataset, err := finance.DatasetID(ctx)
	if err != nil {
		return errors.New("cannot read dataset identity")
	}
	if args[0] == "issue" {
		return issue(ctx, args[1:], out, finance, financePath, keysPath, dataset)
	}
	store, err := assistantaccess.Open(financePath, keysPath)
	if err != nil {
		return errors.New("cannot open existing credential store")
	}
	defer store.Close()
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return errors.New(usage)
		}
		return list(ctx, out, store, dataset)
	case "revoke":
		if len(args) != 2 {
			return errors.New(usage)
		}
		return revoke(ctx, store, dataset, args[1])
	default:
		return errors.New(usage)
	}
}

func issue(ctx context.Context, args []string, out io.Writer, finance *sqlite.Store, financePath, keysPath string, dataset uuid.UUID) error {
	flags := flag.NewFlagSet("issue", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	owner := flags.String("owner", "", "existing profile ID")
	ttl := flags.Duration("ttl", 30*24*time.Hour, "permission lifetime")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *ttl <= 0 || *ttl > assistantaccess.MaxTTL {
		return errors.New(usage)
	}
	id, err := uuid.Parse(*owner)
	if err != nil || id == uuid.Nil || len(*owner) != 36 {
		return errors.New(usage)
	}
	if _, err := finance.UserByID(ctx, id); err != nil {
		return errors.New("cannot verify existing profile")
	}
	store, err := assistantaccess.OpenOrCreate(financePath, keysPath)
	if err != nil {
		return errors.New("cannot initialize credential store")
	}
	defer store.Close()
	token, err := store.Issue(ctx, id, dataset, time.Now(), *ttl)
	if err != nil {
		return errors.New("cannot issue token")
	}
	if _, err := fmt.Fprintln(out, token); err != nil {
		return errors.New("token issued but output failed; list and revoke it")
	}
	return nil
}

func list(ctx context.Context, out io.Writer, store *assistantaccess.Store, dataset uuid.UUID) error {
	items, err := store.List(ctx, dataset)
	if err != nil {
		return errors.New("cannot read permissions")
	}
	if err := json.NewEncoder(out).Encode(items); err != nil {
		return errors.New("cannot write permission list")
	}
	return nil
}

func revoke(ctx context.Context, store *assistantaccess.Store, dataset uuid.UUID, raw string) error {
	id, err := uuid.Parse(raw)
	if err != nil || len(raw) != 36 || id == uuid.Nil {
		return errors.New(usage)
	}
	if err := store.Revoke(ctx, dataset, id, time.Now()); err != nil {
		return errors.New("cannot revoke credential")
	}
	return nil
}
