package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sander-skjulsvik/tools/printer-maintenance/ipp"
)

// Report is the outcome of one run: whether the page printed, the printer's
// state and its ink levels.
type Report struct {
	Time          time.Time `json:"time"`
	Printer       string    `json:"printer"`
	Printing      bool      `json:"printing"` // a print was attempted (run), not only a status check
	Printed       bool      `json:"printed"`
	Error         string    `json:"error,omitempty"`
	JobID         int       `json:"job_id,omitempty"`
	JobState      string    `json:"job_state,omitempty"`
	PrinterState  string    `json:"printer_state,omitempty"`
	StateReasons  []string  `json:"state_reasons,omitempty"`
	Inks          []Ink     `json:"inks,omitempty"`
	Formats       []string  `json:"formats,omitempty"` // document formats the printer accepts
	InkLowPercent int       `json:"ink_low_percent"`
}

// Ink is one marker (ink tank) as the printer reports it. Level is a
// percentage, or negative when the printer doesn't know (RFC 3805: -2
// unknown, -3 some ink left).
type Ink struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
	Type  string `json:"type,omitempty"`
	Level int    `json:"level"`
	Low   bool   `json:"low"`
}

func (r *Report) fillStatus(a ipp.Attrs) {
	if r.Printer == "" {
		r.Printer = a.String("printer-make-and-model")
	}
	if r.Printer == "" {
		r.Printer = "Printer"
	}
	if s, ok := a.Int("printer-state"); ok {
		r.PrinterState = printerStates[s]
	}
	r.StateReasons = nil
	for _, reason := range a.Strings("printer-state-reasons") {
		if reason != "none" && reason != "" {
			r.StateReasons = append(r.StateReasons, reason)
		}
	}
	r.Formats = a.Strings("document-format-supported")
	names, levels := a.Strings("marker-names"), a.Ints("marker-levels")
	colors, types := a.Strings("marker-colors"), a.Strings("marker-types")
	r.Inks = nil
	for i, name := range names {
		ink := Ink{Name: name, Level: -2}
		if i < len(levels) {
			ink.Level = levels[i]
		}
		if i < len(colors) {
			ink.Color = colors[i]
		}
		if i < len(types) {
			ink.Type = types[i]
		}
		ink.Low = ink.Level >= 0 && ink.Level <= r.InkLowPercent
		r.Inks = append(r.Inks, ink)
	}
}

// LowInks lists the names of the inks at or below the threshold.
func (r *Report) LowInks() []string {
	var out []string
	for _, ink := range r.Inks {
		if ink.Low {
			out = append(out, ink.Name)
		}
	}
	return out
}

// Severity is "error" when the run failed, "warning" when it worked but
// something needs attention (low ink, a printer alert), else "ok".
func (r *Report) Severity() string {
	switch {
	case r.Error != "":
		return "error"
	case len(r.LowInks()) > 0 || len(r.StateReasons) > 0:
		return "warning"
	}
	return "ok"
}

// Subject is the notification title: OK, or what needs attention.
func (r *Report) Subject() string {
	var tags []string
	switch {
	case r.Error != "" && r.Printing:
		tags = append(tags, "PRINT FAILED")
	case r.Error != "":
		tags = append(tags, "STATUS FAILED")
	}
	if low := r.LowInks(); len(low) > 0 {
		tags = append(tags, "LOW INK: "+strings.Join(low, ", "))
	}
	if len(r.StateReasons) > 0 {
		tags = append(tags, strings.Join(r.StateReasons, ", "))
	}
	if len(tags) == 0 {
		tags = []string{"OK"}
	}
	return fmt.Sprintf("[%s] %s", r.Printer, strings.Join(tags, " | "))
}

// Text renders the report as a fixed-width table.
func (r *Report) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s status - %s\n\n", r.Printer, r.Time.Format("2006-01-02 15:04"))
	switch {
	case r.Printed:
		fmt.Fprintf(&b, "Maintenance page: printed (job %d)\n", r.JobID)
	case r.Error != "" && r.Printing:
		fmt.Fprintf(&b, "Maintenance page: FAILED - %s\n", r.Error)
	case r.Error != "":
		fmt.Fprintf(&b, "Status check: FAILED - %s\n", r.Error)
	default:
		b.WriteString("Maintenance page: not printed (status only)\n")
		if len(r.Formats) > 0 {
			ok := "yes"
			if !slices.Contains(r.Formats, "image/jpeg") {
				ok = "NO, so `run` can't print"
			}
			fmt.Fprintf(&b, "Accepts JPEG:     %s (%s)\n", ok, strings.Join(r.Formats, ", "))
		}
	}
	if r.PrinterState != "" {
		fmt.Fprintf(&b, "Printer state:    %s\n", r.PrinterState)
	}
	if len(r.StateReasons) > 0 {
		fmt.Fprintf(&b, "Printer alerts:   %s\n", strings.Join(r.StateReasons, ", "))
	} else {
		b.WriteString("Printer alerts:   none\n")
	}
	b.WriteString("\n")
	if len(r.Inks) == 0 {
		b.WriteString("No ink levels reported.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "%-20s %6s\n", "Ink", "Level")
	b.WriteString(strings.Repeat("-", 27) + "\n")
	for _, ink := range r.Inks {
		level := "?"
		if ink.Level >= 0 {
			level = fmt.Sprintf("%d%%", ink.Level)
		}
		flag := ""
		if ink.Low {
			flag = "  <-- LOW"
		}
		fmt.Fprintf(&b, "%-20s %6s%s\n", ink.Name, level, flag)
	}
	if low := r.LowInks(); len(low) > 0 {
		fmt.Fprintf(&b, "\nLow ink (<= %d%%): %s\n", r.InkLowPercent, strings.Join(low, ", "))
	}
	return b.String()
}
