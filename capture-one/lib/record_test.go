package captureone

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestParseGPS(t *testing.T) {
	tests := []struct {
		in   string
		want float64
		ok   bool
	}{
		// degrees and decimal minutes, the common shape
		{"59,56.7543N", 59 + 56.7543/60, true},
		{"10,43.525E", 10 + 43.525/60, true},
		// southern and western hemispheres are negative
		{"33,52.5S", -(33 + 52.5/60), true},
		{"118,14.6W", -(118 + 14.6/60), true},
		// degrees, minutes, seconds, as some phone imports use
		{"63,25,42N", 63 + 25.0/60 + 42.0/3600, true},
		{"10,44,16E", 10 + 44.0/60 + 16.0/3600, true},
		// not coordinates
		{"", 0, false},
		{"59.9459", 0, false},
		{"59,56.7543", 0, false},
		{"north", 0, false},
	}
	for _, tt := range tests {
		got, ok := ParseGPS(tt.in)
		if ok != tt.ok {
			t.Errorf("ParseGPS(%q) ok = %v, want %v", tt.in, ok, tt.ok)
			continue
		}
		if ok && math.Abs(got-tt.want) > 1e-9 {
			t.Errorf("ParseGPS(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestParseKeywords(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"marta||0", []string{"marta"}},
		{"Sander Bergan||0,Johan Sverdrup||1", []string{"Sander Bergan", "Johan Sverdrup"}},
		// the trailing index decides the order, not the position in the string
		{"second||1,first||0", []string{"first", "second"}},
		// a keyword containing the separator characters still round-trips
		{"top hat||0,steampunk||1", []string{"top hat", "steampunk"}},
		// missing indices fall back to positional order
		{"alpha,beta", []string{"alpha", "beta"}},
	}
	for _, tt := range tests {
		if got := ParseKeywords(tt.in); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("ParseKeywords(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestJoinWin(t *testing.T) {
	tests := []struct {
		parts []string
		want  string
	}{
		{[]string{`\\TRUENAS\photos`, `sorted\2022`, "a.jpg"}, `\\TRUENAS\photos\sorted\2022\a.jpg`},
		{[]string{`P:\`, "photos-projects", "b.jpg"}, `P:\photos-projects\b.jpg`},
		{[]string{`\\TRUENAS\photos`, "", "c.jpg"}, `\\TRUENAS\photos\c.jpg`},
	}
	for _, tt := range tests {
		if got := joinWin(tt.parts...); got != tt.want {
			t.Errorf("joinWin(%q) = %q, want %q", tt.parts, got, tt.want)
		}
	}
}

func TestRecordXMP(t *testing.T) {
	r := Record{Rating: 5, ColorLabel: "Purple", Keywords: []string{"marta"}}
	got := r.XMP(XMPOptions{})
	for _, want := range []string{
		"<xmp:Rating>5</xmp:Rating>",
		"<xmp:Label>Purple</xmp:Label>",
		"<dc:subject>",
		"<rdf:li>marta</rdf:li>",
		"<lightroom:hierarchicalSubject>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("XMP() missing %q\ngot:\n%s", want, got)
		}
	}

	// An unrated, unlabelled image still gets a rating, but no empty elements.
	plain := Record{}.XMP(XMPOptions{})
	if !strings.Contains(plain, "<xmp:Rating>0</xmp:Rating>") {
		t.Error("XMP() should always carry a rating")
	}
	for _, unwanted := range []string{"<xmp:Label>", "<dc:subject>", "<dc:title>"} {
		if strings.Contains(plain, unwanted) {
			t.Errorf("XMP() emitted empty %s", unwanted)
		}
	}

	// Values that would otherwise break the XML must be escaped.
	esc := Record{Keywords: []string{`a & b <c>`}}.XMP(XMPOptions{})
	if strings.Contains(esc, "a & b <c>") {
		t.Errorf("XMP() did not escape keyword text:\n%s", esc)
	}
}

func TestDestString(t *testing.T) {
	if got := (Dest{WinRoot: `\\TRUENAS\photos`, RelPath: `sorted\2022`}).String(); got !=
		`\\TRUENAS\photos\sorted\2022` {
		t.Errorf("Dest.String() = %q", got)
	}
	if !(Dest{RelPath: `Originals\2022`}).Inside() {
		t.Error("an empty WinRoot means the destination is inside the catalog")
	}
}
