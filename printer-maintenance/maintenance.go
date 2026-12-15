package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sander-skjulsvik/tools/printer-maintenance/ipp"
)

// The printer attributes read before and after printing.
var statusAttributes = []string{
	"printer-make-and-model",
	"printer-state",
	"printer-state-reasons",
	"document-format-supported",
	"marker-names",
	"marker-levels",
	"marker-colors",
	"marker-types",
}

var jobStates = map[int]string{
	ipp.JobPending: "pending", ipp.JobHeld: "held", ipp.JobProcessing: "processing",
	ipp.JobStopped: "stopped", ipp.JobCanceled: "canceled", ipp.JobAborted: "aborted",
	ipp.JobCompleted: "completed",
}

var printerStates = map[int]string{
	ipp.PrinterIdle: "idle", ipp.PrinterProcessing: "processing", ipp.PrinterStopped: "stopped",
}

// Runner prints the maintenance page and reads the printer's status.
type Runner struct {
	Config       *Config
	Client       *ipp.Client
	Now          func() time.Time
	PollInterval time.Duration // how often to ask for the job's state
}

// Run prints the page, waits for the job to finish and reads the ink levels.
// The report is filled in as far as the run got, also when it returns an
// error, so a failure can still be reported.
func (r *Runner) Run(ctx context.Context) (*Report, error) {
	rep, err := r.run(ctx)
	if rep.Printer == "" {
		rep.Printer = "Printer"
	}
	return rep, err
}

func (r *Runner) run(ctx context.Context) (*Report, error) {
	rep := &Report{Time: r.Now(), InkLowPercent: r.Config.InkLowPercent, Printer: r.Config.PrinterLabel, Printing: true}
	fail := func(err error) (*Report, error) {
		rep.Error = err.Error()
		return rep, err
	}

	before, err := r.Client.GetPrinterAttributes(ctx, statusAttributes...)
	if err != nil {
		return fail(fmt.Errorf("reading the printer's status: %w", err))
	}
	rep.fillStatus(before)
	if !slices.Contains(before.Strings("document-format-supported"), "image/jpeg") {
		return fail(fmt.Errorf("printer doesn't accept image/jpeg; it accepts %s",
			strings.Join(before.Strings("document-format-supported"), ", ")))
	}

	img, err := renderPage(r.Config.Paper, rep.Printer, rep.Time)
	if err != nil {
		return fail(err)
	}
	doc, err := encodeJPEG(img)
	if err != nil {
		return fail(err)
	}

	jobID, err := r.printJob(ctx, doc)
	if err != nil {
		return fail(fmt.Errorf("print job refused: %w", err))
	}
	rep.JobID = jobID

	state, reasons, err := r.waitForJob(ctx, jobID)
	rep.JobState = jobStates[state]
	if err != nil {
		return fail(err)
	}
	if state != ipp.JobCompleted || slices.Contains(reasons, "job-completed-with-errors") {
		return fail(fmt.Errorf("job %d ended %s (%s)", jobID, jobStates[state], strings.Join(reasons, ", ")))
	}
	rep.Printed = true

	after, err := r.Client.GetPrinterAttributes(ctx, statusAttributes...)
	if err != nil {
		return fail(fmt.Errorf("page printed, but reading the ink levels afterwards failed: %w", err))
	}
	rep.fillStatus(after)
	return rep, nil
}

// Status only reads the printer's status.
func (r *Runner) Status(ctx context.Context) (*Report, error) {
	rep := &Report{Time: r.Now(), InkLowPercent: r.Config.InkLowPercent, Printer: r.Config.PrinterLabel}
	attrs, err := r.Client.GetPrinterAttributes(ctx, statusAttributes...)
	if err != nil {
		err = fmt.Errorf("reading the printer's status: %w", err)
		rep.Error = err.Error()
		if rep.Printer == "" {
			rep.Printer = "Printer"
		}
		return rep, err
	}
	rep.fillStatus(attrs)
	return rep, nil
}

func (r *Runner) printJob(ctx context.Context, doc []byte) (int, error) {
	req := r.Client.NewRequest(ipp.OpPrintJob)
	req.Add(ipp.TagOperationGroup, ipp.TagName, "job-name", "Nozzle maintenance "+r.Now().Format("2006-01-02"))
	req.Add(ipp.TagOperationGroup, ipp.TagMimeMediaType, "document-format", "image/jpeg")
	req.Add(ipp.TagJobGroup, ipp.TagKeyword, "media", r.Config.Paper.MediaKeyword)
	req.Add(ipp.TagJobGroup, ipp.TagKeyword, "print-color-mode", "color")
	req.Add(ipp.TagJobGroup, ipp.TagKeyword, "print-scaling", "fit")
	req.AddInt(ipp.TagJobGroup, ipp.TagEnum, "print-quality", r.Config.Quality)
	req.Data = doc
	attrs, err := r.Client.Do(ctx, req)
	if err != nil {
		return 0, err
	}
	id, ok := attrs.Int("job-id")
	if !ok {
		return 0, errors.New("printer accepted the job but returned no job-id")
	}
	return id, nil
}

// waitForJob polls the job until it ends. If it hasn't ended within the job
// timeout it is canceled, so a page stuck behind an empty tray doesn't pile
// up with next week's.
func (r *Runner) waitForJob(ctx context.Context, jobID int) (int, []string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.Config.JobTimeout)
	defer cancel()
	state, reasons := 0, []string(nil)
	for {
		attrs, err := r.Client.GetJobAttributes(ctx, jobID, "job-state", "job-state-reasons")
		if err == nil {
			state, _ = attrs.Int("job-state")
			reasons = attrs.Strings("job-state-reasons")
			if state >= ipp.JobCanceled {
				return state, reasons, nil
			}
		} else if ctx.Err() == nil {
			return state, reasons, fmt.Errorf("following job %d: %w", jobID, err)
		}
		select {
		case <-ctx.Done():
			// A fresh context: the job's one has run out.
			cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer ccancel()
			cancelErr := r.Client.CancelJob(cctx, jobID)
			err := fmt.Errorf("job %d still %s after %s (%s); canceled it",
				jobID, jobStates[state], r.Config.JobTimeout, strings.Join(reasons, ", "))
			if cancelErr != nil {
				err = fmt.Errorf("job %d still %s after %s (%s), and canceling it failed: %w",
					jobID, jobStates[state], r.Config.JobTimeout, strings.Join(reasons, ", "), cancelErr)
			}
			return state, reasons, err
		case <-time.After(r.PollInterval):
		}
	}
}
