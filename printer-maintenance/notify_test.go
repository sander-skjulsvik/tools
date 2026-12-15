package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testReport() *Report {
	return &Report{
		Time: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC), Printer: "ET-8550", Printing: true,
		Printed: true, JobID: 42, InkLowPercent: 25,
		Inks: []Ink{{Name: "Cyan", Level: 20, Low: true}, {Name: "Yellow", Level: 80}},
	}
}

func TestSendDiscord(t *testing.T) {
	var got discordMessage
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/webhooks/1/token" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &got); err != nil {
			t.Error(err)
		}
		if !strings.Contains(string(b), `"allowed_mentions":{"parse":[]}`) {
			t.Errorf("mentions not disabled: %s", b)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	if err := sendDiscord(context.Background(), srv.Client(), srv.URL+"/api/webhooks/1/token", testReport()); err != nil {
		t.Fatal(err)
	}
	if len(got.Embeds) != 1 {
		t.Fatalf("embeds = %+v", got.Embeds)
	}
	e := got.Embeds[0]
	if e.Title != "[ET-8550] LOW INK: Cyan" || e.Color != discordColors["warning"] {
		t.Errorf("title %q, colour %#x", e.Title, e.Color)
	}
	if !strings.HasPrefix(e.Description, "```\n") || !strings.Contains(e.Description, "Cyan") {
		t.Errorf("description = %q", e.Description)
	}
	if e.Timestamp != "2026-12-14T09:00:00Z" {
		t.Errorf("timestamp = %q", e.Timestamp)
	}
}

func TestSendDiscordErrorsHideToken(t *testing.T) {
	const token = "s3cr3t-webhook-token"
	// Nothing listens here, so the request itself fails.
	err := sendDiscord(context.Background(), &http.Client{Timeout: time.Second},
		"https://127.0.0.1:1/api/webhooks/1/"+token, testReport())
	if err == nil || strings.Contains(err.Error(), token) {
		t.Errorf("err = %v", err)
	}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message": "Unknown Webhook"}`, http.StatusNotFound)
	}))
	defer srv.Close()
	err = sendDiscord(context.Background(), srv.Client(), srv.URL+"/api/webhooks/1/"+token, testReport())
	if err == nil || strings.Contains(err.Error(), token) || !strings.Contains(err.Error(), "Unknown Webhook") {
		t.Errorf("err = %v", err)
	}
}

func TestDiscordConfig(t *testing.T) {
	const token = "s3cr3t-webhook-token"
	env := map[string]string{"PRINTER_URI": "ipp://192.168.1.20/ipp/print", "DISCORD_WEBHOOK_URL": "http://discord.example.org/api/webhooks/1/" + token}
	_, err := loadConfig(func(k string) string { return env[k] })
	if err == nil || strings.Contains(err.Error(), token) {
		t.Errorf("plain http accepted, or the token is in the error: %v", err)
	}
	env["DISCORD_WEBHOOK_URL"] = "https://discord.example.org/api/webhooks/1/" + token
	if c, err := loadConfig(func(k string) string { return env[k] }); err != nil || c.DiscordURL == "" {
		t.Errorf("config = %+v, %v", c, err)
	}
	env["NOTIFY_ON"] = "sometimes"
	if _, err := loadConfig(func(k string) string { return env[k] }); err == nil {
		t.Error("NOTIFY_ON=sometimes accepted")
	}
}

// discordCounter is a webhook that counts the posts it gets.
func discordCounter(t *testing.T) (*httptest.Server, *atomic.Int32) {
	var n atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	orig := discordClient
	discordClient = srv.Client() // trusts the test server's certificate
	t.Cleanup(func() { discordClient = orig })
	return srv, &n
}

func TestReportNotifyOn(t *testing.T) {
	srv, posts := discordCounter(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ok := &Report{Time: time.Now(), Printer: "ET-8550", Printing: true, Printed: true, InkLowPercent: 25}

	cfg := &Config{NotifyOn: "problems", DiscordURL: srv.URL + "/hook"}
	if err := report(context.Background(), cfg, log, ok, nil); err != nil || posts.Load() != 0 {
		t.Errorf("problems, all fine: err %v, %d posts", err, posts.Load())
	}
	failed := &Report{Time: time.Now(), Printer: "ET-8550", Printing: true}
	runErr := errors.New("printer unreachable")
	if err := report(context.Background(), cfg, log, failed, runErr); !errors.Is(err, runErr) || posts.Load() != 1 {
		t.Errorf("problems, failed run: err %v, %d posts", err, posts.Load())
	}
	if failed.Error != "printer unreachable" || failed.Severity() != "error" {
		t.Errorf("failed report = %+v", failed)
	}

	cfg.NotifyOn = "always"
	if err := report(context.Background(), cfg, log, ok, nil); err != nil || posts.Load() != 2 {
		t.Errorf("always: err %v, %d posts", err, posts.Load())
	}
}

func TestStatusFailureSubject(t *testing.T) {
	rep := &Report{Printer: "ET-8550", Error: "printer unreachable: connection refused"}
	if s := rep.Subject(); s != "[ET-8550] STATUS FAILED" {
		t.Errorf("subject = %q", s)
	}
	if !strings.Contains(rep.Text(), "Status check: FAILED - printer unreachable") {
		t.Errorf("text:\n%s", rep.Text())
	}
}

func TestLogInkLevels(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	rep := testReport()
	rep.Inks = append(rep.Inks, Ink{Name: "Gray", Level: -2})
	logInkLevels(context.Background(), log, rep)

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want one line per known ink, got:\n%s", buf.String())
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"level": "INFO", "msg": "ink level", "printer": "ET-8550", "ink": "Cyan", "percent": 20.0, "low": true}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v (line %s)", k, got[k], v, lines[0])
		}
	}
}
