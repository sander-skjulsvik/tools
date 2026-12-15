// printer-maintenance prints a small, low-ink test page on an inkjet printer so
// its nozzles don't dry out, then reports whether it printed and the ink
// levels: always to the log, and by email and to Discord when configured.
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
  run          print the maintenance page once, then report
  daemon       run on SCHEDULE until stopped (for docker compose)
  status       report the printer's state and ink levels without printing
  page         write the maintenance page to a JPEG file without printing
  fingerprint  show an ipps:// printer's certificate fingerprint, for PRINTER_TLS_SHA256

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
	switch command {
	case "page":
		return writePage(args)
	case "fingerprint":
		return showFingerprint(ctx, os.Getenv("PRINTER_URI"))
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

	transport := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.PrinterCert != nil {
		transport.TLSClientConfig = ipp.PinnedTLSConfig(cfg.PrinterCert)
	}
	httpClient := &http.Client{Timeout: 2 * time.Minute, Transport: transport}
	client, err := ipp.NewClient(cfg.PrinterURI, "printer-maintenance", httpClient)
	if err != nil {
		return err
	}
	runner := &Runner{Config: cfg, Client: client, Now: time.Now, PollInterval: 5 * time.Second}

	switch command {
	case "run":
		rep, err := runner.Run(ctx)
		return report(ctx, cfg, log, rep, err)
	case "status":
		fs := flag.NewFlagSet("status", flag.ContinueOnError)
		notify := fs.Bool("notify", false, "also send the report by email and to Discord, if configured")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if !*notify {
			cfg.Mail, cfg.DiscordURL = nil, ""
		}
		rep, err := runner.Status(ctx)
		return report(ctx, cfg, log, rep, err)
	case "daemon":
		return daemon(ctx, cfg, log, func(ctx context.Context) {
			rep, err := runner.Run(ctx)
			if err := report(ctx, cfg, log, rep, err); err != nil {
				log.Error("run failed", "error", err)
			}
		})
	default:
		return fmt.Errorf("unknown command %q\n\n%s", command, usage)
	}
}

// report logs the report and sends it to every configured channel (email,
// Discord), unless NOTIFY_ON=problems and there is nothing wrong. It returns
// the run's error joined with any sending errors: one channel failing doesn't
// stop the others.
func report(ctx context.Context, cfg *Config, log *slog.Logger, rep *Report, runErr error) error {
	if runErr != nil && rep.Error == "" {
		rep.Error = runErr.Error()
	}
	fmt.Println(rep.Text())
	level := map[string]slog.Level{"ok": slog.LevelInfo, "warning": slog.LevelWarn, "error": slog.LevelError}[rep.Severity()]
	log.Log(ctx, level, "printer report",
		"printer", rep.Printer, "severity", rep.Severity(), "printing", rep.Printing, "printed", rep.Printed,
		"error", rep.Error, "job_id", rep.JobID, "job_state", rep.JobState,
		"printer_state", rep.PrinterState, "state_reasons", rep.StateReasons,
		"low_inks", rep.LowInks(), "inks", rep.Inks)
	logInkLevels(ctx, log, rep)

	if cfg.NotifyOn == "problems" && rep.Severity() == "ok" {
		return runErr
	}
	errs := []error{runErr}
	if cfg.Mail != nil {
		msg, err := buildMessage(cfg.Mail.From, cfg.Mail.To, rep.Subject(), rep.Text(), time.Now())
		if err == nil {
			err = sendMail(cfg.Mail, msg)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("sending the report by email: %w", err))
		} else {
			log.Info("report emailed", "to", cfg.Mail.To)
		}
	}
	if cfg.DiscordURL != "" {
		// Not the shutdown context: a report about a failed run should still go out.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := sendDiscord(dctx, discordClient, cfg.DiscordURL, rep); err != nil {
			errs = append(errs, fmt.Errorf("sending the report to Discord: %w", err))
		} else {
			log.Info("report posted to Discord")
		}
	}
	return errors.Join(errs...)
}

// logInkLevels writes one "ink level" line per ink with a known level, so a
// log store can graph them: Loki's json parser skips arrays such as "inks"
// in the report line. The value is "percent" because "level" is the log
// level's key.
func logInkLevels(ctx context.Context, log *slog.Logger, rep *Report) {
	for _, ink := range rep.Inks {
		if ink.Level < 0 {
			continue // unknown to the printer; shown as "?" in the report
		}
		log.LogAttrs(ctx, slog.LevelInfo, "ink level",
			slog.String("printer", rep.Printer), slog.String("ink", ink.Name),
			slog.Int("percent", ink.Level), slog.Bool("low", ink.Low))
	}
}

// showFingerprint prints the certificate an ipps:// printer offers. Check it
// against the printer's own pages (Web Config shows its certificate) before
// pinning it with PRINTER_TLS_SHA256.
func showFingerprint(ctx context.Context, printerURI string) error {
	if printerURI == "" {
		return errors.New("PRINTER_URI is required, e.g. ipps://192.168.1.20/ipp/print")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	fp, subject, err := ipp.FetchFingerprint(ctx, printerURI)
	if err != nil {
		return err
	}
	fmt.Printf("certificate: %s\nPRINTER_TLS_SHA256=%s\n", subject, fp)
	return nil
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
