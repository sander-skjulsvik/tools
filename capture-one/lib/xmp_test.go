package captureone

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSidecarPath(t *testing.T) {
	raf := Record{Path: "/p/DSCF0001.RAF"}
	jpg := Record{Path: "/p/DSCF0001.JPG"}

	ext := XMPOptions{Naming: NamingExt}
	if got := raf.SidecarPath(ext); got != "/p/DSCF0001.RAF.xmp" {
		t.Errorf("ext naming: got %s", got)
	}
	if raf.SidecarPath(ext) == jpg.SidecarPath(ext) {
		t.Error("ext naming: a RAF and its JPEG must not share a sidecar")
	}

	base := XMPOptions{Naming: NamingBase}
	if got := raf.SidecarPath(base); got != "/p/DSCF0001.xmp" {
		t.Errorf("base naming: got %s", got)
	}
	if raf.SidecarPath(base) != jpg.SidecarPath(base) {
		t.Error("base naming: a RAF+JPEG pair is expected to share DSCF0001.xmp")
	}

	out := XMPOptions{Naming: NamingExt, OutDir: "/tmp/x"}
	if got := raf.SidecarPath(out); got != "/tmp/x/p/DSCF0001.RAF.xmp" {
		t.Errorf("out dir: got %s", got)
	}
}

func TestXMPAlbums(t *testing.T) {
	r := Record{Rating: 3, Keywords: []string{"oslo"}, Albums: []string{"Trips|2024 dec lodz"}}

	with := r.XMP(XMPOptions{AlbumPrefix: "c1-album"})
	subject := section(with, "dc:subject")
	hier := section(with, "lightroom:hierarchicalSubject")
	if !strings.Contains(hier, "<rdf:li>c1-album|Trips|2024 dec lodz</rdf:li>") {
		t.Errorf("album missing from hierarchicalSubject:\n%s", with)
	}
	if strings.Contains(subject, "lodz") {
		t.Errorf("album leaked into dc:subject:\n%s", with)
	}
	if !strings.Contains(subject, "oslo") || !strings.Contains(hier, "oslo") {
		t.Errorf("keyword missing:\n%s", with)
	}

	without := r.XMP(XMPOptions{})
	if strings.Contains(without, "lodz") {
		t.Errorf("albums written without a prefix:\n%s", without)
	}
}

// section returns the text of one element of a rendered sidecar.
func section(xmp, tag string) string {
	start := strings.Index(xmp, "<"+tag+">")
	end := strings.Index(xmp, "</"+tag+">")
	if start < 0 || end < start {
		return ""
	}
	return xmp[start:end]
}

func TestWriteXMPKeepsExisting(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "DSCF0001.RAF")
	os.WriteFile(img, nil, 0o644)
	sidecar := img + ".xmp"
	os.WriteFile(sidecar, []byte("darktable history"), 0o644)

	r := Record{Path: img, Rating: 4}
	err := r.WriteXMP(XMPOptions{}, false)
	if !errors.Is(err, ErrSidecarExists) {
		t.Fatalf("want ErrSidecarExists, got %v", err)
	}
	if b, _ := os.ReadFile(sidecar); string(b) != "darktable history" {
		t.Fatal("existing sidecar was changed")
	}
	if err := r.WriteXMP(XMPOptions{}, true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(sidecar); !strings.Contains(string(b), "<xmp:Rating>4</xmp:Rating>") {
		t.Fatalf("overwrite did not write the sidecar: %s", b)
	}
}

func TestAlbumPaths(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// The shape of a real catalog: a root project, Capture One's own virtual
	// folders with one album per import, and albums the user made, one of
	// them inside a group.
	for _, q := range []string{
		`CREATE TABLE ZCOLLECTION (Z_PK INTEGER, ZPARENT INTEGER, ZNAME TEXT, Z_ENT INTEGER)`,
		`INSERT INTO ZCOLLECTION VALUES
			(1, -1, '[Collection]', 7),
			(3, 1, 'Recent Captures', 8),
			(4, 1, 'Recent Imports', 8),
			(7, 4, 'Monday, May 12, 2025 09:52:40', 2),
			(633, 1, 'Banksy', 2),
			(800, 1, 'Trips', 8),
			(801, 800, '2024 dec lodz', 2),
			(900, 1, NULL, 36),
			(901, 1, 'Smart', 5)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	c := &Catalog{db: db}
	got, err := c.AlbumPaths()
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]string{633: "Banksy", 801: "Trips|2024 dec lodz"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("AlbumPaths = %v, want %v", got, want)
	}
}

func TestXMPDropLabels(t *testing.T) {
	drop := XMPOptions{DropLabels: map[string]bool{"Pink": true, "Orange": true}}
	if got := (Record{ColorLabel: "Pink"}).XMP(drop); strings.Contains(got, "<xmp:Label>") {
		t.Errorf("dropped label was written:\n%s", got)
	}
	if got := (Record{ColorLabel: "Purple"}).XMP(drop); !strings.Contains(got, "<xmp:Label>Purple</xmp:Label>") {
		t.Errorf("kept label missing:\n%s", got)
	}
}
