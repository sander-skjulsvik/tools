package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/sander-skjulsvik/tools/printer-maintenance/ipp"
)

// Report is the outcome of one run: whether the page printed, the printer's
// state and its ink levels.
type Report struct {
	Time          time.Time `json:"time"`
	Printer       string    `json:"printer"`
	Printed       bool      `json:"printed"`
	PrintError    string    `json:"print_error,omitempty"`
	JobID         int       `json:"job_id,omitempty"`
	JobState      string    `json:"job_state,omitempty"`
	PrinterState  string    `json:"printer_state,omitempty"`
	StateReasons  []string  `json:"state_reasons,omitempty"`
	Inks          []Ink     `json:"inks,omitempty"`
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

// Subject is the email subject: OK, or what needs attention.
func (r *Report) Subject() string {
	var tags []string
	if !r.Printed && r.PrintError != "" {
		tags = append(tags, "PRINT FAILED")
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
	case r.PrintError != "":
		fmt.Fprintf(&b, "Maintenance page: FAILED - %s\n", r.PrintError)
	default:
		b.WriteString("Maintenance page: not printed (status only)\n")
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
