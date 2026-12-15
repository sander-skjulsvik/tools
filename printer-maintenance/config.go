package main

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sander-skjulsvik/tools/printer-maintenance/ipp"
)

// Config comes from environment variables only, so the same image works under
// docker compose (env_file) and Kubernetes (env / envFrom a Secret).
type Config struct {
	PrinterURI    string        // PRINTER_URI, required: ipp:// or ipps://192.168.1.20/ipp/print
	PrinterCert   []byte        // PRINTER_TLS_SHA256: required with ipps://, the pinned certificate fingerprint
	PrinterLabel  string        // PRINTER_LABEL: name in reports; default printer-make-and-model
	Paper         Paper         // PAPER_SIZE: A4 (default) or Letter
	Quality       int           // PRINT_QUALITY: draft, normal (default) or high, as IPP enum 3/4/5
	InkLowPercent int           // INK_LOW_PERCENT: default 25
	JobTimeout    time.Duration // JOB_TIMEOUT: how long to wait for the page; default 5m
	Schedule      string        // SCHEDULE: cron expression for `daemon`; default "0 9 * * 1"
	StateFile     string        // STATE_FILE: optional, lets `daemon` catch up on a missed run
	LogFormat     string        // LOG_FORMAT: text (default) or json
	NotifyOn      string        // NOTIFY_ON: always (default) or problems (warnings and failures only)
	Mail          *MailConfig   // nil when SMTP_HOST is unset
	DiscordURL    string        // DISCORD_WEBHOOK_URL: optional, https only; a secret
}

// MailConfig is set when SMTP_HOST is set; then MAIL_FROM and MAIL_TO are
// required too.
type MailConfig struct {
	Host     string   // SMTP_HOST
	Port     int      // SMTP_PORT: default 587 (STARTTLS); 465 means implicit TLS
	Username string   // SMTP_USERNAME: optional
	Password string   // SMTP_PASSWORD: required with SMTP_USERNAME
	From     string   // MAIL_FROM
	To       []string // MAIL_TO: comma-separated
}

var qualities = map[string]int{"draft": 3, "normal": 4, "high": 5}

func loadConfig(getenv func(string) string) (*Config, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	var errs []error
	c := &Config{
		PrinterURI:   get("PRINTER_URI", ""),
		PrinterLabel: get("PRINTER_LABEL", ""),
		Schedule:     get("SCHEDULE", "0 9 * * 1"),
		StateFile:    get("STATE_FILE", ""),
		LogFormat:    get("LOG_FORMAT", "text"),
		NotifyOn:     get("NOTIFY_ON", "always"),
		DiscordURL:   get("DISCORD_WEBHOOK_URL", ""),
	}
	var err error
	pin := get("PRINTER_TLS_SHA256", "")
	if c.PrinterURI == "" {
		errs = append(errs, errors.New("PRINTER_URI is required, e.g. ipps://192.168.1.20/ipp/print"))
	} else if _, err := ipp.HTTPURL(c.PrinterURI); err != nil {
		errs = append(errs, fmt.Errorf("PRINTER_URI: %w", err))
	} else if strings.HasPrefix(c.PrinterURI, "ipps://") {
		if pin == "" {
			errs = append(errs, errors.New("PRINTER_TLS_SHA256 is required with ipps://: run `printer-maintenance fingerprint` to read the printer's certificate"))
		} else if c.PrinterCert, err = ipp.ParseFingerprint(pin); err != nil {
			errs = append(errs, fmt.Errorf("PRINTER_TLS_SHA256: %w", err))
		}
	} else if pin != "" {
		errs = append(errs, errors.New("PRINTER_TLS_SHA256 is set but PRINTER_URI is ipp://, which isn't encrypted: use ipps://"))
	}
	if c.Paper, err = paperByName(get("PAPER_SIZE", "A4")); err != nil {
		errs = append(errs, fmt.Errorf("PAPER_SIZE: %w", err))
	}
	q := strings.ToLower(get("PRINT_QUALITY", "normal"))
	if c.Quality = qualities[q]; c.Quality == 0 {
		errs = append(errs, fmt.Errorf("PRINT_QUALITY %q: use draft, normal or high", q))
	}
	if c.InkLowPercent, err = strconv.Atoi(get("INK_LOW_PERCENT", "25")); err != nil || c.InkLowPercent < 0 || c.InkLowPercent > 100 {
		errs = append(errs, fmt.Errorf("INK_LOW_PERCENT %q: want a number from 0 to 100", getenv("INK_LOW_PERCENT")))
	}
	if c.JobTimeout, err = time.ParseDuration(get("JOB_TIMEOUT", "5m")); err != nil || c.JobTimeout <= 0 {
		errs = append(errs, fmt.Errorf("JOB_TIMEOUT %q: want a duration such as 5m", getenv("JOB_TIMEOUT")))
	}
	if c.NotifyOn != "always" && c.NotifyOn != "problems" {
		errs = append(errs, fmt.Errorf("NOTIFY_ON %q: use always or problems", c.NotifyOn))
	}
	if c.DiscordURL != "" {
		// The URL holds the webhook's token: never echo it in an error.
		if u, err := url.Parse(c.DiscordURL); err != nil || u.Scheme != "https" || u.Host == "" {
			errs = append(errs, errors.New("DISCORD_WEBHOOK_URL must be an https:// webhook URL"))
		}
	}
	if c.LogFormat != "text" && c.LogFormat != "json" {
		errs = append(errs, fmt.Errorf("LOG_FORMAT %q: use text or json", c.LogFormat))
	}

	if host := get("SMTP_HOST", ""); host != "" {
		m := &MailConfig{
			Host:     host,
			Username: get("SMTP_USERNAME", ""),
			Password: getenv("SMTP_PASSWORD"), // not trimmed: it's a secret
			From:     get("MAIL_FROM", ""),
		}
		if m.Port, err = strconv.Atoi(get("SMTP_PORT", "587")); err != nil || m.Port <= 0 {
			errs = append(errs, fmt.Errorf("SMTP_PORT %q is not a port", getenv("SMTP_PORT")))
		}
		for _, to := range strings.Split(get("MAIL_TO", ""), ",") {
			if to = strings.TrimSpace(to); to != "" {
				m.To = append(m.To, to)
			}
		}
		if m.From == "" {
			errs = append(errs, errors.New("MAIL_FROM is required when SMTP_HOST is set"))
		}
		if len(m.To) == 0 {
			errs = append(errs, errors.New("MAIL_TO is required when SMTP_HOST is set"))
		}
		if m.Username != "" && m.Password == "" {
			errs = append(errs, errors.New("SMTP_PASSWORD is required when SMTP_USERNAME is set"))
		}
		c.Mail = m
	} else {
		for _, key := range []string{"SMTP_USERNAME", "SMTP_PASSWORD", "MAIL_FROM", "MAIL_TO"} {
			if getenv(key) != "" {
				errs = append(errs, fmt.Errorf("%s is set but SMTP_HOST is not, so no email would be sent", key))
			}
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return c, nil
}
