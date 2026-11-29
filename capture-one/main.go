// Command capture-one reads and rewrites Capture One catalogs.
//
// All catalog knowledge lives in the lib package; this file is only argument
// parsing, output and exit codes.
//
//	capture-one validate -catalog CAT.cocatalogdb
//	capture-one export   -catalog CAT.cocatalogdb -format csv -out export.csv
//	capture-one xmp      -catalog CAT.cocatalogdb [-out DIR] -apply
//	capture-one missing  -catalog CAT.cocatalogdb
//	capture-one move     -catalog CAT.cocatalogdb -from 'Originals\2022\10\9\0' \
//	                     -to-root '\\TRUENAS\photos' -to-path 'sorted\2022-10' \
//	                     -to-dir /mnt/truenas/photos/sorted/2022-10 -apply
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	captureone "github.com/sander-skjulsvik/tools/capture-one/lib"
)

const usage = `capture-one <command> [flags]

commands:
  validate  check the catalog against the schema this tool assumes
  export    write every image and its metadata as CSV or JSON
  xmp       regenerate XMP sidecars from the catalog, for digiKam et al
  missing   list images the catalog points at that are not on disk
  move      relocate a folder of images and repoint the catalog at them

run "capture-one <command> -h" for a command's flags
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]

	var err error
	switch cmd {
	case "validate":
		err = runValidate(args)
	case "export":
		err = runExport(args)
	case "xmp":
		err = runXMP(args)
	case "missing":
		err = runMissing(args)
	case "move":
		err = runMove(args)
	case "-h", "--help", "help":
		fmt.Print(usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// catalogFlags are shared by every command.
type catalogFlags struct {
	path     string
	dir      string
	winDir   string
	roots    rootFlag
	readOnly bool
}

// rootFlag collects -root 'WINROOT=LOCALDIR' pairs, added on top of
// captureone.DefaultRoots.
type rootFlag map[string]string

func (r rootFlag) String() string { return fmt.Sprint(map[string]string(r)) }

func (r rootFlag) Set(v string) error {
	win, local, ok := strings.Cut(v, "=")
	if !ok || win == "" || local == "" {
		return fmt.Errorf(`want WINROOT=LOCALDIR, e.g. 'Z:\=/mnt/z', got %q`, v)
	}
	r[win] = local
	return nil
}

func (f *catalogFlags) register(fs *flag.FlagSet, readOnly bool) {
	f.readOnly = readOnly
	fs.StringVar(&f.path, "catalog", "", "path to the .cocatalogdb file (required)")
	fs.StringVar(&f.dir, "catalog-dir", "",
		"where the catalog directory is mounted locally (default: the directory "+
			"holding -catalog; set this when working on a copy of the database)")
	fs.StringVar(&f.winDir, "win-catalog-dir", "",
		"the catalog directory as Windows spells it, for reporting paths")
	f.roots = rootFlag{}
	fs.Var(f.roots, "root",
		`map a Windows root onto a local directory, 'Z:\=/mnt/z'; repeatable, `+
			"and added to the built-in ones")
}

func (f *catalogFlags) open(fs *flag.FlagSet) (*captureone.Catalog, error) {
	if f.path == "" {
		fs.Usage()
		return nil, fmt.Errorf("-catalog is required")
	}
	var roots map[string]string
	if len(f.roots) > 0 {
		roots = map[string]string{}
		for k, v := range captureone.DefaultRoots {
			roots[k] = v
		}
		for k, v := range f.roots {
			roots[k] = v
		}
	}
	return captureone.Open(f.path, captureone.Options{
		Dir: f.dir, WinDir: f.winDir, Roots: roots, ReadOnly: f.readOnly,
	})
}

func runValidate(args []string) error {
	fs := flag.NewFlagSet("validate", flag.ExitOnError)
	var cf catalogFlags
	cf.register(fs, true)
	quiet := fs.Bool("quiet", false, "only report checks that did not pass")
	fs.Parse(args)

	cat, err := cf.open(fs)
	if err != nil {
		return err
	}
	defer cat.Close()

	rep, err := cat.Validate()
	if err != nil {
		return err
	}

	if rep.CatalogVersion != "" {
		fmt.Printf("catalog written by: %s\n\n", rep.CatalogVersion)
	}
	for _, c := range rep.Checks {
		if *quiet && c.Status == captureone.Pass {
			continue
		}
		fmt.Printf("%-4s  %-26s  %s\n", c.Status, c.Name, c.Detail)
	}

	pass, warn, fail := rep.Counts()
	fmt.Printf("\n%d passed, %d warnings, %d failed\n", pass, warn, fail)
	if rep.Failed() {
		return fmt.Errorf("the catalog no longer matches the assumed schema; " +
			"check lib/validate.go against the README before trusting any output")
	}
	return nil
}

func runExport(args []string) error {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	var cf catalogFlags
	cf.register(fs, true)
	format := fs.String("format", "csv", "csv or json")
	out := fs.String("out", "", "output file (default: stdout)")
	fs.Parse(args)

	if *format != "csv" && *format != "json" {
		return fmt.Errorf("-format must be csv or json, got %q", *format)
	}
	cat, err := cf.open(fs)
	if err != nil {
		return err
	}
	defer cat.Close()

	records, err := cat.Records()
	if err != nil {
		return err
	}

	w, closeOut, err := output(*out)
	if err != nil {
		return err
	}
	defer closeOut()

	if *format == "json" {
		err = captureone.WriteJSON(w, records)
	} else {
		err = captureone.WriteCSV(w, records)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "%d records\n", len(records))
	return nil
}

func runXMP(args []string) error {
	fs := flag.NewFlagSet("xmp", flag.ExitOnError)
	var cf catalogFlags
	cf.register(fs, true)
	apply := fs.Bool("apply", false, "actually write the sidecars (default: dry run)")
	naming := fs.String("naming", "ext",
		`sidecar name: "ext" for DSCF0001.RAF.xmp (one per file, so a RAF and its JPEG `+
			`stay apart), "base" for DSCF0001.xmp (what Capture One writes)`)
	albums := fs.String("albums", "c1-album",
		`write albums and projects as hierarchical keywords under this prefix; "" to leave them out`)
	outDir := fs.String("out", "",
		"write sidecars under this directory, mirroring each image's local path, "+
			"instead of beside the images")
	dropLabels := fs.String("drop-labels", "",
		`comma-separated colour labels to leave out, e.g. "Orange,Pink"`)
	overwrite := fs.Bool("overwrite", false,
		"replace sidecars that already exist (default: leave them and report them)")
	fs.Parse(args)

	opts := captureone.XMPOptions{AlbumPrefix: *albums, OutDir: *outDir}
	known := map[string]bool{}
	for _, l := range captureone.ColorTags {
		known[l] = l != ""
	}
	for _, l := range strings.Split(*dropLabels, ",") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		if !known[l] {
			return fmt.Errorf("-drop-labels: unknown colour label %q", l)
		}
		if opts.DropLabels == nil {
			opts.DropLabels = map[string]bool{}
		}
		opts.DropLabels[l] = true
	}
	switch *naming {
	case "ext":
		opts.Naming = captureone.NamingExt
	case "base":
		opts.Naming = captureone.NamingBase
	default:
		return fmt.Errorf(`-naming must be "ext" or "base", not %q`, *naming)
	}

	cat, err := cf.open(fs)
	if err != nil {
		return err
	}
	defer cat.Close()

	records, err := cat.Records()
	if err != nil {
		return err
	}

	// Two records aiming at one sidecar would silently overwrite each other.
	// With -naming base that is every RAF+JPEG pair; write neither of them.
	var want []captureone.Record
	claims := map[string]int{}
	skipped := 0
	for _, r := range records {
		if !r.WantsXMP() {
			skipped++
			continue
		}
		want = append(want, r)
		claims[r.SidecarPath(opts)]++
	}

	var written, collided, existing, withAlbums int
	var examples []string
	note := func(s string) {
		if len(examples) < 5 {
			examples = append(examples, s)
		}
	}
	for _, r := range want {
		path := r.SidecarPath(opts)
		if claims[path] > 1 {
			collided++
			note("shared by several images: " + path)
			continue
		}
		if !*apply {
			if _, err := os.Stat(path); err == nil && !*overwrite {
				existing++
				note("already exists: " + path)
				continue
			}
		} else if err := r.WriteXMP(opts, *overwrite); err != nil {
			if errors.Is(err, captureone.ErrSidecarExists) {
				existing++
				note("already exists: " + path)
				continue
			}
			return err
		}
		written++
		if opts.AlbumPrefix != "" && len(r.Albums) > 0 {
			withAlbums++
		}
	}

	verb := "would write"
	if *apply {
		verb = "wrote"
	}
	fmt.Printf("%s %d sidecars (%d with albums), skipped %d (trashed, missing or "+
		"not the first variant)\n", verb, written, withAlbums, skipped)
	if collided > 0 {
		fmt.Printf("left out %d whose sidecar name another image shares; use -naming ext\n", collided)
	}
	if existing > 0 {
		fmt.Printf("left %d existing sidecars alone; -overwrite replaces them\n", existing)
	}
	for _, e := range examples {
		fmt.Println("  " + e)
	}
	return nil
}

func runMissing(args []string) error {
	fs := flag.NewFlagSet("missing", flag.ExitOnError)
	var cf catalogFlags
	cf.register(fs, true)
	fs.Parse(args)

	cat, err := cf.open(fs)
	if err != nil {
		return err
	}
	defer cat.Close()

	records, err := cat.Records()
	if err != nil {
		return err
	}

	w := bufio.NewWriter(os.Stdout)
	defer w.Flush()

	var bad int
	for _, r := range records {
		if r.Path == "" || !exists(r.Path) {
			bad++
			fmt.Fprintf(w, "%d\t%s\n", r.ImagePK, r.WindowsPath)
		}
	}
	w.Flush()
	fmt.Fprintf(os.Stderr, "%d of %d unreachable\n", bad, len(records))
	return nil
}

func runMove(args []string) error {
	fs := flag.NewFlagSet("move", flag.ExitOnError)
	var cf catalogFlags
	cf.register(fs, false)
	from := fs.String("from", "",
		`move images whose ZPATHLOCATION.ZRELATIVEPATH equals this (required)`)
	toRoot := fs.String("to-root", "",
		`destination ZWINROOT, e.g. \\TRUENAS\photos; empty means inside the catalog`)
	toPath := fs.String("to-path", "", `destination ZRELATIVEPATH, e.g. sorted\2022-10 (required)`)
	toDir := fs.String("to-dir", "", "where the destination folder is mounted locally (required)")
	apply := fs.Bool("apply", false, "actually move files and write the catalog")
	fs.Parse(args)

	if *from == "" || *toPath == "" || *toDir == "" {
		fs.Usage()
		return fmt.Errorf("-from, -to-path and -to-dir are all required")
	}
	cat, err := cf.open(fs)
	if err != nil {
		return err
	}
	defer cat.Close()

	dest := captureone.Dest{WinRoot: *toRoot, RelPath: *toPath, Dir: *toDir}
	moves, err := cat.PlanMove(*from, dest)
	if err != nil {
		return err
	}

	fmt.Printf("%d images: %s  ->  %s\n", len(moves), *from, dest)
	for i, m := range moves {
		switch {
		case i < 5 || i == len(moves)-1:
			fmt.Printf("  %s -> %s\n", m.Src, m.Dst)
		case i == 5:
			fmt.Printf("  ... %d more\n", len(moves)-6)
		}
	}

	if !*apply {
		fmt.Println("\ndry run — nothing changed. Re-run with -apply.")
		return nil
	}
	if err := cat.ApplyMove(moves, dest); err != nil {
		return err
	}
	fmt.Printf("moved %d files and updated the catalog\n", len(moves))
	return nil
}

// output opens a destination file, or stdout when path is empty.
func output(path string) (*bufio.Writer, func(), error) {
	if path == "" {
		w := bufio.NewWriter(os.Stdout)
		return w, func() { w.Flush() }, nil
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, nil, err
	}
	w := bufio.NewWriter(f)
	return w, func() { w.Flush(); f.Close() }, nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
