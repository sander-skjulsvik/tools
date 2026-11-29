package captureone

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// entPathLocation is ZENTITIES' Z_ENT for PathLocation. Core Data uses Z_ENT to
// decide which class a row is; a wrong value confuses Capture One silently
// rather than failing, so any inserted row must carry the right one.
const entPathLocation = 38

// Dest describes where images are being moved to.
type Dest struct {
	// WinRoot is the destination ZWINROOT, e.g. `\\TRUENAS\photos`. Empty means
	// the destination is inside the catalog directory.
	WinRoot string
	// RelPath is the destination ZRELATIVEPATH, backslash separated, without a
	// filename.
	RelPath string
	// Dir is where that folder is mounted on this machine.
	Dir string
}

// Inside reports whether the destination lives inside the catalog directory.
func (d Dest) Inside() bool { return d.WinRoot == "" }

// String renders the destination the way Capture One would spell it.
func (d Dest) String() string { return joinWin(d.WinRoot, d.RelPath) }

// Move is one planned file relocation.
type Move struct {
	ImagePK int64
	Src     string
	Dst     string
}

// PlanMove works out what moving every image currently in the folder `from`
// would entail, and fails if any of it is unsafe. `from` is matched against
// ZPATHLOCATION.ZRELATIVEPATH exactly.
//
// Nothing is changed; pass the result to ApplyMove.
func (c *Catalog) PlanMove(from string, dest Dest) ([]Move, error) {
	if dest.Dir == "" {
		return nil, errors.New("destination directory is required")
	}
	rows, err := c.db.Query(`
		SELECT i.Z_PK, i.ZIMAGEFILENAME,
		       COALESCE(p.ZWINROOT,''), COALESCE(p.ZRELATIVEPATH,''), COALESCE(p.ZISRELATIVE,0)
		FROM ZIMAGE i JOIN ZPATHLOCATION p ON p.Z_PK = i.ZIMAGELOCATION
		WHERE p.ZRELATIVEPATH = ?`, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var moves []Move
	for rows.Next() {
		var (
			pk               int64
			filename         string
			winRoot, relPath string
			isRel            int64
		)
		if err := rows.Scan(&pk, &filename, &winRoot, &relPath, &isRel); err != nil {
			return nil, err
		}
		src, _ := c.resolve(winRoot, relPath, isRel != 0, filename)
		if src == "" {
			return nil, fmt.Errorf("image %d sits under an unmapped root %q", pk, winRoot)
		}
		moves = append(moves, Move{ImagePK: pk, Src: src, Dst: filepath.Join(dest.Dir, filename)})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(moves) == 0 {
		return nil, fmt.Errorf("no images found with ZRELATIVEPATH = %q", from)
	}

	// Check the whole batch before touching any of it, so a conflict aborts
	// while everything is still where it started.
	for _, m := range moves {
		if _, err := os.Stat(m.Src); err != nil {
			return nil, fmt.Errorf("source missing, refusing to continue: %s", m.Src)
		}
		if _, err := os.Stat(m.Dst); err == nil {
			return nil, fmt.Errorf("destination already exists: %s", m.Dst)
		}
	}
	return moves, nil
}

// ApplyMove performs the planned moves and repoints the catalog at them.
//
// It updates ZIMAGE.ZIMAGELOCATION and ZISINSIDECATALOG, and deliberately does
// not touch ZSIDECARPATH: despite looking like a path, that column is the
// stable key into Adjustments/{ICC,LAM,LCC} and Cache/Previews, and Capture One
// itself leaves it alone when a file moves. Rewriting it orphans the image's
// local adjustment masks and previews.
//
// The database work happens in a transaction that is committed only after every
// file has moved, so a failure part way leaves the catalog untouched.
func (c *Catalog) ApplyMove(moves []Move, dest Dest) error {
	if err := c.CheckWritable(); err != nil {
		return err
	}
	tx, err := c.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	locPK, err := findOrCreateLocation(tx, dest)
	if err != nil {
		return err
	}
	for _, m := range moves {
		if _, err := tx.Exec(
			`UPDATE ZIMAGE SET ZIMAGELOCATION = ?, ZISINSIDECATALOG = ? WHERE Z_PK = ?`,
			locPK, b2i(dest.Inside()), m.ImagePK); err != nil {
			return fmt.Errorf("updating image %d: %w", m.ImagePK, err)
		}
	}

	if err := os.MkdirAll(dest.Dir, 0o755); err != nil {
		return err
	}
	for i, m := range moves {
		if err := moveFile(m.Src, m.Dst); err != nil {
			return fmt.Errorf("after moving %d of %d files: %w (the catalog was not "+
				"committed; already-moved files must be put back by hand)", i, len(moves), err)
		}
		// Sidecars are matched by name and not recorded in the database, so
		// they have to be carried along explicitly, in both naming forms:
		// DSCF0001.xmp and DSCF0001.RAF.xmp.
		for _, sc := range [][2]string{
			{sidecarFor(m.Src), sidecarFor(m.Dst)},
			{m.Src + ".xmp", m.Dst + ".xmp"},
		} {
			if fileExists(sc[0]) {
				if err := moveFile(sc[0], sc[1]); err != nil {
					return fmt.Errorf("moving sidecar %s: %w", sc[0], err)
				}
			}
		}
	}
	return tx.Commit()
}

// findOrCreateLocation returns the Z_PK of a ZPATHLOCATION row for dest,
// reusing an existing row when the catalog already describes that folder.
func findOrCreateLocation(tx *sql.Tx, dest Dest) (int64, error) {
	isRel := b2i(dest.Inside())
	var pk int64
	err := tx.QueryRow(`
		SELECT Z_PK FROM ZPATHLOCATION
		WHERE COALESCE(ZWINROOT,'') = ? AND COALESCE(ZRELATIVEPATH,'') = ?
		  AND COALESCE(ZISRELATIVE,0) = ?`, dest.WinRoot, dest.RelPath, isRel).Scan(&pk)
	switch {
	case err == nil:
		return pk, nil
	case !errors.Is(err, sql.ErrNoRows):
		return 0, err
	}
	res, err := tx.Exec(`
		INSERT INTO ZPATHLOCATION
		    (Z_ENT, ZWINROOT, ZMACROOT, ZRELATIVEPATH, ZISRELATIVE, ZVOLUME, ZWINATTRIBUTE)
		VALUES (?, ?, '', ?, ?, '', '')`,
		entPathLocation, dest.WinRoot, dest.RelPath, isRel)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// sidecarFor returns the .xmp path belonging to an image path.
func sidecarFor(path string) string {
	return strings.TrimSuffix(path, filepath.Ext(path)) + ".xmp"
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// moveFile renames, falling back to copy-and-delete across filesystems.
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(dst)
		return err
	}
	in.Close()
	return os.Remove(src)
}
