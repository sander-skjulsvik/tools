// Package captureone reads and rewrites Capture One catalogs (*.cocatalogdb).
//
// A catalog is a Core Data SQLite store, so tables carry a Z prefix, Z_PK
// primary keys and a Z_ENT entity discriminator. See the README for the schema
// this package assumes.
package captureone

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// DefaultRoots maps the Windows roots a catalog stores in ZPATHLOCATION.ZWINROOT
// onto the places they are mounted on this machine.
var DefaultRoots = map[string]string{
	`\\TRUENAS\photos`: "/mnt/truenas/photos",
	// Z: is the same TrueNAS share mapped as a drive letter; newer catalogs
	// store it that way.
	`Z:\`: "/mnt/truenas/photos",
	`P:\`: "/mnt/p",
	`C:\`: "/mnt/c",
}

// Options configure how a catalog's stored paths are resolved.
type Options struct {
	// Dir is where the catalog *directory* is mounted on this machine. Paths
	// stored as catalog-relative resolve against it. Defaults to the directory
	// holding the database file, which is wrong when working on a copy.
	Dir string

	// WinDir is that same directory as Windows spells it. It is only used to
	// report paths back the way Capture One would show them.
	WinDir string

	// Roots overrides DefaultRoots.
	Roots map[string]string

	// ReadOnly opens the database such that any write fails.
	ReadOnly bool
}

// Catalog is an open catalog database.
type Catalog struct {
	db   *sql.DB
	path string
	opts Options
}

// Open opens the catalog at path. Close it when done.
func Open(path string, opts Options) (*Catalog, error) {
	if opts.Dir == "" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		opts.Dir = filepath.Dir(abs)
	}
	if opts.WinDir == "" {
		opts.WinDir = opts.Dir
	}
	if opts.Roots == nil {
		opts.Roots = DefaultRoots
	}

	dsn := path
	if opts.ReadOnly {
		dsn = "file:" + path + "?mode=ro"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	return &Catalog{db: db, path: path, opts: opts}, nil
}

// Close releases the database handle.
func (c *Catalog) Close() error { return c.db.Close() }

// DB exposes the underlying handle for queries this package does not cover.
func (c *Catalog) DB() *sql.DB { return c.db }

// ErrJournalPresent reports a catalog that was not shut down cleanly.
var ErrJournalPresent = errors.New("a -journal file exists next to the catalog: " +
	"close Capture One and let it finish before writing, or work on a copy")

// CheckWritable fails when the catalog is mid-transaction from Capture One's
// point of view. Writing to it in that state is how a catalog gets corrupted.
func (c *Catalog) CheckWritable() error {
	if _, err := os.Stat(c.path + "-journal"); err == nil {
		return ErrJournalPresent
	}
	return nil
}

// mountFor maps a stored Windows root onto a local directory. An unknown root
// is returned unchanged, which will simply fail to exist.
func (c *Catalog) mountFor(winRoot string) string {
	if local, ok := c.opts.Roots[winRoot]; ok {
		return local
	}
	return winRoot
}
