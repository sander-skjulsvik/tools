package captureone

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// SidecarNaming says what a sidecar is called next to its image.
type SidecarNaming int

const (
	// NamingExt names it after the whole file name: DSCF0001.RAF.xmp. Each file
	// gets its own sidecar, so a RAF and the JPEG shot with it stay apart.
	// darktable reads and writes this form; digiKam reads it when there is no
	// DSCF0001.xmp.
	NamingExt SidecarNaming = iota
	// NamingBase replaces the extension: DSCF0001.xmp, the form Capture One
	// and Lightroom write. A RAF+JPEG pair shares the one name, so whichever
	// is written last wins.
	NamingBase
)

// XMPOptions control what a sidecar contains and where it goes.
type XMPOptions struct {
	Naming SidecarNaming
	// AlbumPrefix, when set, adds each of the record's Albums as a
	// hierarchical keyword under it: "c1-album|2024 Spill expo". XMP has no
	// notion of albums, so this is the only way membership survives.
	AlbumPrefix string
	// OutDir, when set, puts the sidecar at OutDir followed by the image's
	// local path instead of beside the image, so a run can be inspected
	// without touching the photo folders.
	OutDir string
	// DropLabels are colour labels to leave out, e.g. "Orange" and "Pink",
	// which darktable has no equivalent for.
	DropLabels map[string]bool
}

// ErrSidecarExists is returned by WriteXMP when the sidecar is already there
// and overwriting was not asked for.
var ErrSidecarExists = errors.New("sidecar already exists")

// XMP renders the record as an XMP sidecar carrying the fields digiKam reads:
// rating, colour label, keywords, title and description, plus albums as
// hierarchical keywords when o.AlbumPrefix is set.
//
// The layout matches what Capture One writes for the same image, so a
// regenerated sidecar is a drop-in replacement for a stale one.
func (r Record) XMP(o XMPOptions) string {
	var b strings.Builder
	b.WriteString(`<x:xmpmeta xmlns:x="adobe:ns:meta/" x:xmptk="captureone">` + "\n")
	b.WriteString(" <rdf:RDF xmlns:rdf=\"http://www.w3.org/1999/02/22-rdf-syntax-ns#\">\n")
	b.WriteString("  <rdf:Description rdf:about=\"\"\n")
	b.WriteString("    xmlns:xmp=\"http://ns.adobe.com/xap/1.0/\"\n")
	b.WriteString("    xmlns:dc=\"http://purl.org/dc/elements/1.1/\"\n")
	b.WriteString("    xmlns:lightroom=\"http://ns.adobe.com/lightroom/1.0/\">\n")

	fmt.Fprintf(&b, "   <xmp:Rating>%d</xmp:Rating>\n", r.Rating)
	if r.ColorLabel != "" && !o.DropLabels[r.ColorLabel] {
		fmt.Fprintf(&b, "   <xmp:Label>%s</xmp:Label>\n", escape(r.ColorLabel))
	}
	writeAlt(&b, "dc:title", r.Title)
	writeAlt(&b, "dc:description", r.Description)
	// Albums go only into the hierarchical list. In dc:subject they would turn
	// up as loose top-level tags in tools that read both.
	hier := append([]string{}, r.Keywords...)
	if o.AlbumPrefix != "" {
		for _, a := range r.Albums {
			hier = append(hier, o.AlbumPrefix+"|"+a)
		}
	}
	if len(r.Keywords) > 0 {
		writeBag(&b, "dc:subject", r.Keywords)
	}
	if len(hier) > 0 {
		writeBag(&b, "lightroom:hierarchicalSubject", hier)
	}

	b.WriteString(" </rdf:Description>\n </rdf:RDF>\n</x:xmpmeta>\n")
	return b.String()
}

// SidecarPath is where WriteXMP puts the record's sidecar.
func (r Record) SidecarPath(o XMPOptions) string {
	p := r.Path + ".xmp"
	if o.Naming == NamingBase {
		p = sidecarFor(r.Path)
	}
	if o.OutDir != "" {
		p = filepath.Join(o.OutDir, p)
	}
	return p
}

// WriteXMP writes the record's sidecar. It refuses to replace an existing
// file unless overwrite is set: a DSCF0001.RAF.xmp may be darktable's own,
// holding its edit history, and replacing it would lose those edits.
func (r Record) WriteXMP(o XMPOptions, overwrite bool) error {
	if r.Path == "" {
		return fmt.Errorf("image %d has no resolvable path", r.ImagePK)
	}
	path := r.SidecarPath(o)
	if o.OutDir != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if !overwrite {
		flags |= os.O_EXCL
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s: %w", path, ErrSidecarExists)
	}
	if err != nil {
		return err
	}
	if _, err := f.WriteString(r.XMP(o)); err != nil {
		f.Close()
		return err
	}
	return f.Close()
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
