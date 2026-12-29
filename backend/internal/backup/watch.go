package backup

import (
	"context"
	"time"
)

// Watch runs one bounded attempt at a time and retries on the next interval.
func Watch(ctx context.Context, o Options, interval time.Duration, report func(string, error)) error {
	if interval <= 0 || report == nil {
		return ErrOptions
	}
	if err := o.validate(); err != nil {
		return err
	}
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 10*time.Minute)
		path, err := Create(attempt, o, time.Now())
		cancel()
		report(path, err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
	return ctx.Err()
}
