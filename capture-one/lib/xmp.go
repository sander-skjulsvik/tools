package captureone

import (
	"encoding/xml"
	"fmt"
	"os"
	"strings"
)

// XMP renders the record as an XMP sidecar carrying the fields digiKam reads:
// rating, colour label, keywords, title and description.
//
// The layout matches what Capture One writes for the same image, so a
// regenerated sidecar is a drop-in replacement for a stale one.
func (r Record) XMP() string {
	var b strings.Builder
	b.WriteString(`<x:xmpmeta xmlns:x="adobe:ns:meta/" x:xmptk="captureone">` + "\n")
	b.WriteString(" <rdf:RDF xmlns:rdf=\"http://www.w3.org/1999/02/22-rdf-syntax-ns#\">\n")
	b.WriteString("  <rdf:Description rdf:about=\"\"\n")
	b.WriteString("    xmlns:xmp=\"http://ns.adobe.com/xap/1.0/\"\n")
	b.WriteString("    xmlns:dc=\"http://purl.org/dc/elements/1.1/\"\n")
	b.WriteString("    xmlns:lightroom=\"http://ns.adobe.com/lightroom/1.0/\">\n")

	fmt.Fprintf(&b, "   <xmp:Rating>%d</xmp:Rating>\n", r.Rating)
	if r.ColorLabel != "" {
		fmt.Fprintf(&b, "   <xmp:Label>%s</xmp:Label>\n", escape(r.ColorLabel))
	}
	writeAlt(&b, "dc:title", r.Title)
	writeAlt(&b, "dc:description", r.Description)
	if len(r.Keywords) > 0 {
		writeBag(&b, "dc:subject", r.Keywords)
		writeBag(&b, "lightroom:hierarchicalSubject", r.Keywords)
	}

	b.WriteString(" </rdf:Description>\n </rdf:RDF>\n</x:xmpmeta>\n")
	return b.String()
}

// WriteXMP writes the record's sidecar next to its file.
func (r Record) WriteXMP() error {
	if r.Path == "" {
		return fmt.Errorf("image %d has no resolvable path", r.ImagePK)
	}
	return os.WriteFile(sidecarFor(r.Path), []byte(r.XMP()), 0o644)
}

// WantsXMP reports whether a sidecar should be written for this record: the
// file has to exist, and only the first variant owns the sidecar, since further
// variants have no file of their own to sit beside.
func (r Record) WantsXMP() bool {
	return !r.Trashed && r.VariantIndex == 0 && r.Path != "" && fileExists(r.Path)
}

func writeAlt(b *strings.Builder, tag, value string) {
	if value == "" {
		return
	}
	fmt.Fprintf(b, "   <%s>\n    <rdf:Alt>\n"+
		"     <rdf:li xml:lang=\"x-default\">%s</rdf:li>\n"+
		"    </rdf:Alt>\n   </%s>\n", tag, escape(value), tag)
}

func writeBag(b *strings.Builder, tag string, values []string) {
	fmt.Fprintf(b, "   <%s>\n    <rdf:Bag>\n", tag)
	for _, v := range values {
		fmt.Fprintf(b, "     <rdf:li>%s</rdf:li>\n", escape(v))
	}
	fmt.Fprintf(b, "    </rdf:Bag>\n   </%s>\n", tag)
}

func escape(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}
