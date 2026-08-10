// Command capture-one reads and rewrites Capture One catalogs.
//
// All catalog knowledge lives in the lib package; this file is only argument
// parsing, output and exit codes.
//
//	capture-one validate -catalog CAT.cocatalogdb
//	capture-one export   -catalog CAT.cocatalogdb -format csv -out export.csv
//	capture-one xmp      -catalog CAT.cocatalogdb -apply
//	capture-one missing  -catalog CAT.cocatalogdb
//	capture-one move     -catalog CAT.cocatalogdb -from 'Originals\2022\10\9\0' \
//	                     -to-root '\\TRUENAS\photos' -to-path 'sorted\2022-10' \
//	                     -to-dir /mnt/truenas/photos/sorted/2022-10 -apply
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"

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
	readOnly bool
}

func (f *catalogFlags) register(fs *flag.FlagSet, readOnly bool) {
	f.readOnly = readOnly
	fs.StringVar(&f.path, "catalog", "", "path to the .cocatalogdb file (required)")
	fs.StringVar(&f.dir, "catalog-dir", "",
		"where the catalog directory is mounted locally (default: the directory "+
			"holding -catalog; set this when working on a copy of the database)")
	fs.StringVar(&f.winDir, "win-catalog-dir", "",
		"the catalog directory as Windows spells it, for reporting paths")
}

func (f *catalogFlags) open(fs *flag.FlagSet) (*captureone.Catalog, error) {
	if f.path == "" {
		fs.Usage()
		return nil, fmt.Errorf("-catalog is required")
	}
	return captureone.Open(f.path, captureone.Options{
		Dir: f.dir, WinDir: f.winDir, ReadOnly: f.readOnly,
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

	var written, skipped int
	for _, r := range records {
		if !r.WantsXMP() {
			skipped++
			continue
		}
		if *apply {
			if err := r.WriteXMP(); err != nil {
				return err
			}
		}
		written++
	}
	verb := "would write"
	if *apply {
		verb = "wrote"
	}
	fmt.Printf("%s %d sidecars, skipped %d\n", verb, written, skipped)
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
