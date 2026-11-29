package captureone

import (
	"strconv"
	"strings"
)

// rootParent is the sentinel Capture One uses for a collection with no parent.
// It is -1, not NULL, so a recursive walk that stops at NULL never terminates
// at the top and yields nothing.
const rootParent = -1

// Z_ENT numbers for the collection kinds AlbumPaths tells apart.
const (
	entAlbum         = 2
	entProject       = 7
	entVirtualFolder = 8
)

// Collection is one node of the catalog's collection tree.
type Collection struct {
	PK     int64
	Parent int64
	Name   string
	// Entity is Z_ENT: 2 album, 3/36 folder, 5 smart, 7 project,
	// 8 virtual folder, 11 trash, 40 all-images.
	Entity int64
}

// Collections returns every collection row.
func (c *Catalog) Collections() ([]Collection, error) {
	rows, err := c.db.Query(
		`SELECT Z_PK, COALESCE(ZPARENT,?), COALESCE(ZNAME,''), Z_ENT FROM ZCOLLECTION`,
		rootParent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Collection
	for rows.Next() {
		var col Collection
		if err := rows.Scan(&col.PK, &col.Parent, &col.Name, &col.Entity); err != nil {
			return nil, err
		}
		out = append(out, col)
	}
	return out, rows.Err()
}

// CollectionPaths maps each collection to its full path, e.g.
// "[Collection]/2022 pride".
func (c *Catalog) CollectionPaths() (map[int64]string, error) {
	cols, err := c.Collections()
	if err != nil {
		return nil, err
	}
	byPK := make(map[int64]Collection, len(cols))
	for _, col := range cols {
		byPK[col.PK] = col
	}

	paths := make(map[int64]string, len(cols))
	for _, col := range cols {
		var parts []string
		// Folder collections have no name of their own; they are identified by
		// their ZFOLDERLOCATION instead, so they show up as an entity marker.
		for cur, guard := col, 0; guard < 64; guard++ {
			name := cur.Name
			if name == "" {
				name = "<" + strconv.FormatInt(cur.Entity, 10) +
					":" + strconv.FormatInt(cur.PK, 10) + ">"
			}
			parts = append(parts, name)
			next, ok := byPK[cur.Parent]
			if !ok || cur.Parent == rootParent {
				break
			}
			cur = next
		}
		for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
			parts[i], parts[j] = parts[j], parts[i]
		}
		paths[col.PK] = strings.Join(parts, "/")
	}
	return paths, nil
}

// autoCollections are the virtual folders Capture One fills by itself. The
// albums under them are one per import ("Monday, May 12, 2025 09:52:40"), and
// their names stay in English even when the album names are localised.
var autoCollections = map[string]bool{"Recent Imports": true, "Recent Captures": true}

// AlbumPaths maps each album and project the user made to its path, with the
// segments joined by "|" (the separator lightroom:hierarchicalSubject uses)
// and the "[Collection]" root left out: "Trips|2024 dec lodz".
//
// Left out: the root, folders, smart albums (no membership rows), trash, and
// every album under Recent Imports or Recent Captures.
func (c *Catalog) AlbumPaths() (map[int64]string, error) {
	cols, err := c.Collections()
	if err != nil {
		return nil, err
	}
	byPK := make(map[int64]Collection, len(cols))
	for _, col := range cols {
		byPK[col.PK] = col
	}

	paths := map[int64]string{}
	for _, col := range cols {
		if col.Entity != entAlbum && col.Entity != entProject {
			continue
		}
		if col.Parent == rootParent {
			continue // the "[Collection]" root itself
		}
		var parts []string
		auto := false
		for cur, guard := col, 0; guard < 64; guard++ {
			if cur.Parent == rootParent {
				break // reached the root; its name is not part of the path
			}
			if cur.Entity == entVirtualFolder && autoCollections[cur.Name] {
				auto = true
				break
			}
			parts = append(parts, cur.Name)
			next, ok := byPK[cur.Parent]
			if !ok {
				break
			}
			cur = next
		}
		if auto || len(parts) == 0 {
			continue
		}
		for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
			parts[i], parts[j] = parts[j], parts[i]
		}
		paths[col.PK] = strings.Join(parts, "|")
	}
	return paths, nil
}
