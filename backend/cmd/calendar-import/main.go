package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/alshatilov/dengovod/backend/internal/productioncalendar"
	"io"
	"os"
	"os/signal"
	"time"
)

type references []string

func (r *references) String() string         { return fmt.Sprint([]string(*r)) }
func (r *references) Set(value string) error { *r = append(*r, value); return nil }
func run(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("calendar-import", flag.ContinueOnError)
	flags.SetOutput(out)
	dir := flags.String("dir", "internal/productioncalendar/data", "calendar data root")
	yearText := flags.String("year", "", "four-digit source year")
	input := flags.String("input", "", "local XML file (candidate import)")
	url := flags.String("url", "", "trusted XMLCalendar URL (candidate download)")
	sourceURL := flags.String("source-url", "", "provenance URL for local XML input")
	commit := flags.String("upstream-commit", "", "source repository commit, when known")
	publish := flags.Bool("publish", false, "publish an independently verified candidate; never combines with download/import")
	revision := flags.String("revision", "", "exact candidate revision to publish")
	verifiedBy := flags.String("verified-by", "", "reviewer who verified the source")
	verifiedSHA := flags.String("source-sha256", "", "exact independently verified source checksum (required for publication)")
	verifiedAt := flags.String("verified-at", "", "RFC3339 verification timestamp (defaults to current UTC)")
	var refs references
	flags.Var(&refs, "reference", "verified primary-document URL; repeatable")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	year, err := productioncalendar.ParseYear(*yearText)
	if err != nil {
		return err
	}
	var report productioncalendar.ImportReport
	if *publish {
		if *input != "" || *url != "" || *sourceURL != "" || *commit != "" {
			return fmt.Errorf("publication must be a separate step without import flags")
		}
		at := time.Now().UTC()
		if *verifiedAt != "" {
			at, err = time.Parse(time.RFC3339, *verifiedAt)
			if err != nil {
				return err
			}
		}
		report, err = productioncalendar.Publish(ctx, *dir, year, *revision, productioncalendar.Verification{SourceSHA256: *verifiedSHA, VerifiedBy: *verifiedBy, VerifiedAt: at, References: refs})
	} else {
		if *revision != "" || *verifiedSHA != "" || *verifiedBy != "" || *verifiedAt != "" || len(refs) != 0 {
			return fmt.Errorf("verification flags require an explicit separate -publish step")
		}
		if (*input == "") == (*url == "") {
			return fmt.Errorf("provide exactly one of -input or -url")
		}
		var data []byte
		if *input != "" {
			if *sourceURL == "" {
				return fmt.Errorf("-source-url is required for local XML")
			}
			file, openErr := os.Open(*input)
			if openErr != nil {
				return openErr
			}
			data, err = io.ReadAll(io.LimitReader(file, productioncalendar.MaxSourceBytes+1))
			file.Close()
		} else {
			if *sourceURL != "" {
				return fmt.Errorf("-source-url is only used with -input")
			}
			*sourceURL = *url
			data, err = productioncalendar.Fetch(ctx, nil, year, *url)
		}
		if err != nil {
			return err
		}
		report, err = productioncalendar.Stage(ctx, *dir, data, productioncalendar.ImportOptions{Year: year, SourceURL: *sourceURL, RetrievedAt: time.Now().UTC(), UpstreamCommit: *commit})
	}
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "calendar-import:", err)
		os.Exit(1)
	}
}
