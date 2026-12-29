// Command backup creates, verifies and restores private local financial snapshots.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/alshatilov/dengovod/backend/internal/backup"
)

const usage = `Запускайте в доверенном локальном окружении. Каталоги копий и восстановления должны иметь права 0700.
  backup create -db FILE -dir DIR [-keep 7]
  backup watch -db FILE -dir DIR [-keep 7] [-interval 24h]
  backup verify -file SNAPSHOT.dvb
  backup restore -file SNAPSHOT.dvb -out NEW.db
Восстановление меняет UUID набора данных. Токены интерфейса по UUID пользователя остаются действительными.`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	status := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(status)
}

func run(ctx context.Context, args []string, out, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	var o backup.Options
	var file, output string
	var interval time.Duration
	cmd := args[0]
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	switch cmd {
	case "-h", "--help", "help":
		fmt.Fprintln(out, usage)
		return 0
	case "create", "watch":
		fs.StringVar(&o.Database, "db", "", "")
		fs.StringVar(&o.Directory, "dir", "", "")
		fs.IntVar(&o.Keep, "keep", 7, "")
		if cmd == "watch" {
			fs.DurationVar(&interval, "interval", 24*time.Hour, "")
		}
	case "verify", "restore":
		fs.StringVar(&file, "file", "", "")
		if cmd == "restore" {
			fs.StringVar(&output, "out", "", "")
		}
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(out, usage)
			return 0
		}
		fmt.Fprintln(stderr, usage)
		return 2
	}
	report := func(path string, err error) {
		if path != "" {
			fmt.Fprintln(out, filepath.Base(path))
		}
		if err != nil {
			fmt.Fprintln(stderr, diagnosis(err))
		}
	}
	if cmd == "watch" {
		err := backup.Watch(ctx, o, interval, report)
		if errors.Is(err, context.Canceled) {
			return 0
		}
		if err != nil {
			report("", err)
			return 2
		}
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var path string
	var err error
	switch cmd {
	case "create":
		path, err = backup.Create(ctx, o, time.Now())
	case "verify":
		err = backup.Verify(ctx, file)
	case "restore":
		err = backup.Restore(ctx, file, output)
	}
	report(path, err)
	if err != nil {
		return 1
	}
	if cmd == "verify" {
		fmt.Fprintln(out, "Копия проверена.")
	}
	if cmd == "restore" {
		fmt.Fprintln(out, "Создана новая база. Прежние токены интерфейса по UUID пользователя остаются действительными.")
	}
	return 0
}

// Do not write SQLite diagnostics, paths or record contents to logs.
func diagnosis(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "CANCELLED — команда остановлена."
	case errors.Is(err, context.DeadlineExceeded):
		return "TIMEOUT — истекло время выполнения."
	case errors.Is(err, backup.ErrOptions):
		return "OPTIONS — проверьте число копий и интервал."
	case errors.Is(err, backup.ErrBusy):
		return "BUSY — каталог занят другой командой."
	case errors.Is(err, backup.ErrUnsafe):
		return "UNSAFE — проверьте путь, владельца, права и ссылки."
	case errors.Is(err, backup.ErrInvalid):
		return "INVALID — проверьте версию, имя и целостность данных."
	case errors.Is(err, os.ErrNotExist):
		return "MISSING — файл или каталог отсутствует."
	case errors.Is(err, os.ErrExist):
		return "EXISTS — имя файла или его журнала занято."
	default:
		return "FAILED — проверьте доступ, свободное место и состояние SQLite."
	}
}
