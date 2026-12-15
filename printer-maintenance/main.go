// printer-maintenance prints a small, low-ink test page on an inkjet printer so
// its nozzles don't dry out, then reports whether it printed and the ink
// levels: always to the log, and by email when SMTP is configured.
//
// It talks IPP straight to the printer, so it needs no CUPS and no driver.
// Run `run` once from a scheduler (a Kubernetes CronJob, cron), or `daemon` to
// keep it running with its own schedule (docker compose). See README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // TZ works in a scratch image

	"github.com/sander-skjulsvik/tools/printer-maintenance/ipp"
)

const usage = `usage: printer-maintenance <command>

commands:
  run      print the maintenance page once, then report
  daemon   run on SCHEDULE until stopped (for docker compose)
  status   report the printer's state and ink levels without printing
  page     write the maintenance page to a JPEG file without printing

Configuration comes from environment variables; see README.md.`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "printer-maintenance:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, command string, args []string) error {
	if command == "page" {
		return writePage(args)
	}
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}
	var handler slog.Handler = slog.NewTextHandler(os.Stderr, nil)
	if cfg.LogFormat == "json" {
		handler = slog.NewJSONHandler(os.Stdout, nil)
	}
	log := slog.New(handler)

	client, err := ipp.NewClient(cfg.PrinterURI, "printer-maintenance", &http.Client{Timeout: 2 * time.Minute})
	if err != nil {
		return err
	}
	runner := &Runner{Config: cfg, Client: client, Now: time.Now, PollInterval: 5 * time.Second}

	switch command {
	case "run":
		rep, err := runner.Run(ctx)
		return report(cfg, log, rep, err)
	case "status":
		fs := flag.NewFlagSet("status", flag.ContinueOnError)
		email := fs.Bool("email", false, "also send the report by email")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if !*email {
			cfg.Mail = nil
		}
		rep, err := runner.Status(ctx)
		return report(cfg, log, rep, err)
	case "daemon":
		return daemon(ctx, cfg, log, func(ctx context.Context) {
			rep, err := runner.Run(ctx)
			if err := report(cfg, log, rep, err); err != nil {
				log.Error("run failed", "error", err)
			}
		})
	default:
		return fmt.Errorf("unknown command %q\n\n%s", command, usage)
	}
}

// report logs the report, emails it when mail is configured, and returns the
// run's error, or the email's.
func report(cfg *Config, log *slog.Logger, rep *Report, runErr error) error {
	fmt.Println(rep.Text())
	level := slog.LevelInfo
	if runErr != nil {
		level = slog.LevelError
	} else if len(rep.LowInks()) > 0 || len(rep.StateReasons) > 0 {
		level = slog.LevelWarn
	}
	log.Log(context.Background(), level, "printer report",
		"printer", rep.Printer, "printed", rep.Printed, "print_error", rep.PrintError,
		"job_id", rep.JobID, "job_state", rep.JobState,
		"printer_state", rep.PrinterState, "state_reasons", rep.StateReasons,
		"low_inks", rep.LowInks(), "inks", rep.Inks)

	if cfg.Mail == nil {
		return runErr
	}
	msg, err := buildMessage(cfg.Mail.From, cfg.Mail.To, rep.Subject(), rep.Text(), time.Now())
	if err == nil {
		err = sendMail(cfg.Mail, msg)
	}
	if err != nil {
		return errors.Join(runErr, fmt.Errorf("sending the report by email: %w", err))
	}
	log.Info("report emailed", "to", cfg.Mail.To)
	return runErr
}

func writePage(args []string) error {
	fs := flag.NewFlagSet("page", flag.ContinueOnError)
	out := fs.String("o", "maintenance-page.jpg", "output file")
	paperName := fs.String("paper", "A4", "paper size: A4 or Letter")
	title := fs.String("title", "Printer", "printer name in the page title")
	if err := fs.Parse(args); err != nil {
		return err
	}
	paper, err := paperByName(*paperName)
	if err != nil {
		return err
	}
	img, err := renderPage(paper, *title, time.Now())
	if err != nil {
		return err
	}
	b, err := encodeJPEG(img)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s (%dx%d, %s at %d DPI, %d KiB)\n", *out, paper.Width, paper.Height, paper.Name, dpi, len(b)/1024)
	return nil
}
