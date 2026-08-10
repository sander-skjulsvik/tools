package captureone

import (
	"strconv"
	"strings"
)

// rootParent is the sentinel Capture One uses for a collection with no parent.
// It is -1, not NULL, so a recursive walk that stops at NULL never terminates
// at the top and yields nothing.
const rootParent = -1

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
