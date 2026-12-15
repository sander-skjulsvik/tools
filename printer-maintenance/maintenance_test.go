package main

import (
	"bytes"
	"context"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robfig/cron/v3"
	"github.com/sander-skjulsvik/tools/printer-maintenance/ipp"
)

// fakePrinter answers the IPP operations the runner uses.
type fakePrinter struct {
	mu        sync.Mutex
	formats   []string
	jobStates []int // job-state returned by successive Get-Job-Attributes
	levels    []int
	reasons   []string

	jobAttrs ipp.Attrs // the Print-Job request's attributes
	document []byte
	canceled bool
	jobPolls int
}

func newFakePrinter() *fakePrinter {
	return &fakePrinter{
		formats:   []string{"application/octet-stream", "image/pwg-raster", "image/urf", "image/jpeg"},
		jobStates: []int{ipp.JobProcessing, ipp.JobCompleted},
		levels:    []int{70, 60, 20, 90, 50, 80},
		reasons:   []string{"none"},
	}
}

func (f *fakePrinter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	req, err := ipp.Decode(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	resp := &ipp.Message{Version: 0x0200, RequestID: req.RequestID}
	resp.Add(ipp.TagOperationGroup, ipp.TagCharset, "attributes-charset", "utf-8")
	resp.Add(ipp.TagOperationGroup, ipp.TagNaturalLanguage, "attributes-natural-language", "en")
	switch req.Code {
	case ipp.OpGetPrinterAttributes:
		g := ipp.TagPrinterGroup
		resp.Add(g, ipp.TagText, "printer-make-and-model", "EPSON ET-8550 Series")
		resp.AddInt(g, ipp.TagEnum, "printer-state", ipp.PrinterIdle)
		resp.Add(g, ipp.TagKeyword, "printer-state-reasons", f.reasons...)
		resp.Add(g, ipp.TagMimeMediaType, "document-format-supported", f.formats...)
		resp.Add(g, ipp.TagName, "marker-names", "Black", "Photo Black", "Cyan", "Magenta", "Yellow", "Gray")
		resp.AddInt(g, ipp.TagInteger, "marker-levels", f.levels...)
	case ipp.OpPrintJob:
		f.jobAttrs = req.Attrs()
		f.document = req.Data
		resp.AddInt(ipp.TagJobGroup, ipp.TagInteger, "job-id", 42)
		resp.AddInt(ipp.TagJobGroup, ipp.TagEnum, "job-state", ipp.JobPending)
	case ipp.OpGetJobAttributes:
		state := f.jobStates[min(f.jobPolls, len(f.jobStates)-1)]
		f.jobPolls++
		resp.AddInt(ipp.TagJobGroup, ipp.TagEnum, "job-state", state)
		reason := "job-printing"
		if state == ipp.JobCompleted {
			reason = "job-completed-successfully"
		}
		resp.Add(ipp.TagJobGroup, ipp.TagKeyword, "job-state-reasons", reason)
	case ipp.OpCancelJob:
		f.canceled = true
	default:
		resp.Code = 0x0501 // server-error-operation-not-supported
	}
	w.Header().Set("Content-Type", "application/ipp")
	_, _ = w.Write(resp.Encode())
}

func newTestRunner(t *testing.T, f *fakePrinter, jobTimeout time.Duration) *Runner {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	client, err := ipp.NewClient("ipp://"+u.Host+"/ipp/print", "test", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Paper: papers["a4"], Quality: 4, InkLowPercent: 25, JobTimeout: jobTimeout}
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	return &Runner{Config: cfg, Client: client, Now: func() time.Time { return now }, PollInterval: time.Millisecond}
}

func TestRunPrintsAndReports(t *testing.T) {
	f := newFakePrinter()
	rep, err := newTestRunner(t, f, time.Second).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Printed || rep.JobID != 42 || rep.JobState != "completed" {
		t.Errorf("report = %+v", rep)
	}
	if rep.Printer != "EPSON ET-8550 Series" {
		t.Errorf("printer = %q", rep.Printer)
	}
	if low := rep.LowInks(); !slices.Equal(low, []string{"Cyan"}) {
		t.Errorf("low inks = %v", low)
	}

	if got := f.jobAttrs.String("document-format"); got != "image/jpeg" {
		t.Errorf("document-format = %q", got)
	}
	if got := f.jobAttrs.String("media"); got != "iso_a4_210x297mm" {
		t.Errorf("media = %q", got)
	}
	if q, _ := f.jobAttrs.Int("print-quality"); q != 4 {
		t.Errorf("print-quality = %d", q)
	}
	img, err := jpeg.Decode(bytes.NewReader(f.document))
	if err != nil {
		t.Fatalf("document isn't a JPEG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 2480 || b.Dy() != 3508 {
		t.Errorf("page is %dx%d", b.Dx(), b.Dy())
	}

	if s := rep.Subject(); s != "[EPSON ET-8550 Series] LOW INK: Cyan" {
		t.Errorf("subject = %q", s)
	}
	if text := (&Report{Printer: "P", Formats: []string{"image/pwg-raster"}}).Text(); !strings.Contains(text, "Accepts JPEG:     NO") {
		t.Errorf("status text without JPEG:\n%s", text)
	}
	if text := rep.Text(); !strings.Contains(text, "printed (job 42)") || !strings.Contains(text, "Cyan                    20%  <-- LOW") {
		t.Errorf("text:\n%s", text)
	}
}

func TestRunRefusesPrinterWithoutJPEG(t *testing.T) {
	f := newFakePrinter()
	f.formats = []string{"application/octet-stream", "image/pwg-raster"}
	rep, err := newTestRunner(t, f, time.Second).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "image/jpeg") {
		t.Fatalf("err = %v", err)
	}
	if f.document != nil {
		t.Error("a job was sent anyway")
	}
	if rep.Printed || rep.Error == "" || !strings.HasPrefix(rep.Subject(), "[EPSON ET-8550 Series] PRINT FAILED") {
		t.Errorf("report = %+v, subject %q", rep, rep.Subject())
	}
}

func TestRunCancelsStuckJob(t *testing.T) {
	f := newFakePrinter()
	f.jobStates = []int{ipp.JobProcessing}
	f.reasons = []string{"media-empty-error"}
	rep, err := newTestRunner(t, f, 50*time.Millisecond).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "canceled it") {
		t.Fatalf("err = %v", err)
	}
	if !f.canceled {
		t.Error("the stuck job wasn't canceled")
	}
	if rep.Printed || rep.JobState != "processing" {
		t.Errorf("report = %+v", rep)
	}
	if !slices.Equal(rep.StateReasons, []string{"media-empty-error"}) {
		t.Errorf("state reasons = %v", rep.StateReasons)
	}
}

func TestRunReportsAbortedJob(t *testing.T) {
	f := newFakePrinter()
	f.jobStates = []int{ipp.JobAborted}
	_, err := newTestRunner(t, f, time.Second).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ended aborted") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunPrinterUnreachable(t *testing.T) {
	r := newTestRunner(t, newFakePrinter(), time.Second)
	client, _ := ipp.NewClient("ipp://127.0.0.1:1/ipp/print", "test", &http.Client{Timeout: time.Second})
	r.Client = client
	rep, err := r.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "printer's status") {
		t.Fatalf("err = %v", err)
	}
	if rep.Printer != "Printer" && rep.Printer != "" {
		t.Errorf("printer = %q", rep.Printer)
	}
}

func TestLoadConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	c, err := loadConfig(env(map[string]string{"PRINTER_URI": "ipp://192.168.1.20/ipp/print"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Paper.Name != "A4" || c.Quality != 4 || c.InkLowPercent != 25 || c.JobTimeout != 5*time.Minute || c.Schedule != "0 9 * * 1" || c.Mail != nil {
		t.Errorf("defaults = %+v", c)
	}

	c, err = loadConfig(env(map[string]string{
		"PRINTER_URI": "ipp://192.168.1.20/ipp/print", "SMTP_HOST": "smtp.example.org",
		"SMTP_USERNAME": "me@example.org", "SMTP_PASSWORD": "secret",
		"MAIL_FROM": "me@example.org", "MAIL_TO": "me@example.org, friend@example.org",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Mail == nil || c.Mail.Port != 587 || !slices.Equal(c.Mail.To, []string{"me@example.org", "friend@example.org"}) {
		t.Errorf("mail = %+v", c.Mail)
	}

	pin := "00:07:0E:15:1C:23:2A:31:38:3F:46:4D:54:5B:62:69:70:77:7E:85:8C:93:9A:A1:A8:AF:B6:BD:C4:CB:D2:D9"
	c, err = loadConfig(env(map[string]string{"PRINTER_URI": "ipps://192.168.1.20/ipp/print", "PRINTER_TLS_SHA256": strings.ToLower(pin)}))
	if err != nil || len(c.PrinterCert) != 32 {
		t.Errorf("ipps with pin: %+v, %v", c, err)
	}

	for name, m := range map[string]map[string]string{
		"no printer":        {},
		"ipps without pin":  {"PRINTER_URI": "ipps://p/"},
		"bad pin":           {"PRINTER_URI": "ipps://p/", "PRINTER_TLS_SHA256": "AB:CD"},
		"pin on plain ipp":  {"PRINTER_URI": "ipp://p/", "PRINTER_TLS_SHA256": pin},
		"http scheme":       {"PRINTER_URI": "http://p/ipp/print"},
		"bad paper":         {"PRINTER_URI": "ipp://p/", "PAPER_SIZE": "A3"},
		"bad quality":       {"PRINTER_URI": "ipp://p/", "PRINT_QUALITY": "best"},
		"bad threshold":     {"PRINTER_URI": "ipp://p/", "INK_LOW_PERCENT": "120"},
		"mail without to":   {"PRINTER_URI": "ipp://p/", "SMTP_HOST": "smtp.example.org", "MAIL_FROM": "me@example.org"},
		"user without pass": {"PRINTER_URI": "ipp://p/", "SMTP_HOST": "smtp.example.org", "MAIL_FROM": "a@example.org", "MAIL_TO": "a@example.org", "SMTP_USERNAME": "a"},
		"to without host":   {"PRINTER_URI": "ipp://p/", "MAIL_TO": "me@example.org"},
	} {
		if _, err := loadConfig(env(m)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestMissedRun(t *testing.T) {
	sched, err := cron.ParseStandard("0 9 * * 1") // Mondays 09:00
	if err != nil {
		t.Fatal(err)
	}
	monday := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	cases := []struct {
		name      string
		last, now time.Time
		want      bool
	}{
		{"never ran", time.Time{}, monday.Add(48 * time.Hour), false},
		{"ran this week", monday, monday.Add(48 * time.Hour), false},
		{"off last Monday", monday.Add(-8 * 24 * time.Hour), monday.Add(time.Hour), true},
		{"due right now", monday.Add(-7 * 24 * time.Hour), monday, true},
	}
	for _, c := range cases {
		if got := missedRun(sched, c.last, c.now); got != c.want {
			t.Errorf("%s: missedRun = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLastRunRoundTrip(t *testing.T) {
	path := t.TempDir() + "/last-run"
	if last, err := readLastRun(path); err != nil || !last.IsZero() {
		t.Fatalf("missing file: %v, %v", last, err)
	}
	want := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	if err := writeLastRun(path, want); err != nil {
		t.Fatal(err)
	}
	if got, err := readLastRun(path); err != nil || !got.Equal(want) {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestBuildMessage(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	msg, err := buildMessage("me@example.org", []string{"me@example.org", "friend@example.org"},
		"[ET-8550] OK", "Ink   Level\n<tag> & 20%\n", now)
	if err != nil {
		t.Fatal(err)
	}
	s := string(msg)
	for _, want := range []string{
		"To: me@example.org, friend@example.org\r\n",
		"Subject: [ET-8550] OK\r\n",
		"Content-Type: multipart/alternative; boundary=",
		"text/plain; charset=utf-8",
		"&lt;tag&gt; &amp; 20%",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("message lacks %q:\n%s", want, s)
		}
	}
	if _, err := buildMessage("me@example.org\r\nBcc: x@example.org", []string{"a@example.org"}, "s", "b", now); err == nil {
		t.Error("header injection through the address wasn't refused")
	}
}
