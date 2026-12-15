package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// missedRun reports whether a scheduled run fell between the last run and
// now, for example because the machine was off on Monday morning. Without a
// recorded last run there is nothing to catch up on.
func missedRun(sched cron.Schedule, last time.Time, now time.Time) bool {
	return !last.IsZero() && !sched.Next(last).After(now)
}

func readLastRun(path string) (time.Time, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	if err != nil {
		return time.Time{}, fmt.Errorf("state file %s: %w", path, err)
	}
	return t, nil
}

// writeLastRun replaces the state file atomically.
func writeLastRun(path string, t time.Time) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".last-run-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(t.Format(time.RFC3339) + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// daemon runs job on the cron schedule until ctx ends. A failed run is
// reported by job and doesn't stop the daemon; a state file that can't be
// read or written does, since catching up would silently stop working.
func daemon(ctx context.Context, cfg *Config, log *slog.Logger, job func(context.Context)) error {
	sched, err := cron.ParseStandard(cfg.Schedule)
	if err != nil {
		return fmt.Errorf("SCHEDULE %q: %w", cfg.Schedule, err)
	}
	runAndRecord := func() error {
		start := time.Now()
		job(ctx)
		if cfg.StateFile == "" {
			return nil
		}
		return writeLastRun(cfg.StateFile, start)
	}

	if cfg.StateFile != "" {
		last, err := readLastRun(cfg.StateFile)
		if err != nil {
			return err
		}
		if missedRun(sched, last, time.Now()) {
			log.Info("catching up on a missed run", "last_run", last, "was_due", sched.Next(last))
			if err := runAndRecord(); err != nil {
				return err
			}
		}
	}

	for {
		next := sched.Next(time.Now())
		log.Info("waiting for the next run", "schedule", cfg.Schedule, "next", next)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Until(next)):
		}
		if err := runAndRecord(); err != nil {
			return err
		}
	}
}
