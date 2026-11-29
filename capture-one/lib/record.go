package captureone

import (
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ColorTags maps ZVARIANTMETADATA.ZCOLOR_TAG_INDEX onto the label Capture One
// writes to XMP. 1-4 and 6-7 were confirmed against sidecars Capture One wrote
// itself; 5 is inferred from its tag order.
var ColorTags = map[int64]string{
	0: "", 1: "Red", 2: "Orange", 3: "Yellow",
	4: "Green", 5: "Blue", 6: "Pink", 7: "Purple",
}

// Record is one image paired with one of its variants, with the metadata that
// Capture One would actually display and the file's location resolved.
type Record struct {
	ImagePK      int64
	ImageUUID    string
	VariantPK    int64
	VariantUUID  string
	VariantIndex int64

	Filename    string
	DisplayName string
	// Path is where the file is on this machine, or "" if its root is not mounted.
	Path string
	// WindowsPath is the file as Capture One would spell it.
	WindowsPath   string
	InsideCatalog bool
	Trashed       bool

	CaptureDate time.Time // zero if unset
	ImportDate  time.Time

	CameraMake   string
	CameraModel  string
	Lens         string
	ISO          int64
	Aperture     float64
	ShutterSpeed float64 // seconds; 0.02 is 1/50
	FocalLength  float64
	Width        int64
	Height       int64
	FileSize     int64

	// GPS in signed decimal degrees. HasGPS is false when the image has none.
	GPSLat, GPSLon float64
	HasGPS         bool

	QuickHash string

	Rating     int64
	ColorLabel string
	Keywords   []string

	Title       string
	Description string
	Headline    string
	Creator     string
	Copyright   string
	City        string
	Country     string
	Location    string

	// Collections are the album paths this record belongs to.
	Collections []string

	// Albums are the albums and projects the user made that this record is
	// in, as "|"-separated paths without the root, e.g. "2024 Spill expo".
	// The import albums Capture One creates by itself are left out; see
	// AlbumPaths.
	Albums []string
}

// recordQuery joins through ZVARIANT.ZCOMBINEDSETTINGS deliberately. The
// combined layer is the effective result; the adjustment and default layers
// each hold only part of the metadata.
const recordQuery = `
SELECT i.Z_PK, i.ZIMAGEUUID, i.ZIMAGEFILENAME, i.ZDISPLAYNAME,
       i.ZISINSIDECATALOG, i.ZISTRASHED, i.ZEXP_DATE, i.ZIMPORTDATE,
       i.ZCAMERA_MAKE, i.ZCAMERA_MODEL, i.ZCAMERA_LENS, i.ZISO,
       i.ZEXP_APERTURE, i.ZEXP_SHUTTERSPEED, i.ZEXP_FOCALLENGTH,
       i.ZWIDTH, i.ZHEIGHT, i.ZFILE_SIZE,
       i.ZGPSLATITUDE, i.ZGPSLONGITUDE, i.ZRAWFILEQUICKHASH,
       p.ZWINROOT, p.ZRELATIVEPATH, p.ZISRELATIVE,
       v.Z_PK, v.ZVARIANTUUID, v.ZINDEX,
       m.ZBASIC_RATING, m.ZCOLOR_TAG_INDEX, m.ZCONTENT_KEYWORDS,
       m.ZSTATUS_TITLE, m.ZCONTENT_DESCRIPTION, m.ZCONTENT_HEADLINE,
       m.ZCONTACT_CREATOR, m.ZSTATUS_COPYRIGHTNOTICE,
       m.ZIMAGE_CITY, m.ZIMAGE_COUNTRY, m.ZIMAGE_LOCATION
FROM ZIMAGE i
LEFT JOIN ZPATHLOCATION    p ON p.Z_PK   = i.ZIMAGELOCATION
LEFT JOIN ZVARIANT         v ON v.ZIMAGE = i.Z_PK
LEFT JOIN ZVARIANTMETADATA m ON m.ZLAYER = v.ZCOMBINEDSETTINGS
ORDER BY i.Z_PK, v.ZINDEX`

// Records returns every image/variant pair in the catalog, including trashed
// ones and those whose files are missing; callers filter as they need.
func (c *Catalog) Records() ([]Record, error) {
	collPaths, err := c.CollectionPaths()
	if err != nil {
		return nil, err
	}
	varColls, imgColls, err := c.membership(collPaths)
	if err != nil {
		return nil, err
	}
	albumPaths, err := c.AlbumPaths()
	if err != nil {
		return nil, err
	}
	varAlbums, imgAlbums, err := c.membership(albumPaths)
	if err != nil {
		return nil, err
	}

	rows, err := c.db.Query(recordQuery)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Record
	for rows.Next() {
		var (
			r                        Record
			inside, trashed, isRel   nullInt
			expDate, impDate         nullFloat
			iso, width, height       nullInt
			fileSize                 nullInt
			aperture, shutter, focal nullFloat
			rating, colorTag         nullInt
			lat, lon                 nullString
			winRoot, relPath         nullString
			imageUUID, displayName   nullString
			filename, variantUUID    nullString
			variantIndex, variantPK  nullInt
			keywords                 nullString
			make_, model, lens       nullString
			quickHash                nullString
			title, desc, headline    nullString
			creator, copyright       nullString
			city, country, location  nullString
		)
		if err := rows.Scan(
			&r.ImagePK, &imageUUID, &filename, &displayName,
			&inside, &trashed, &expDate, &impDate,
			&make_, &model, &lens, &iso,
			&aperture, &shutter, &focal,
			&width, &height, &fileSize,
			&lat, &lon, &quickHash,
			&winRoot, &relPath, &isRel,
			&variantPK, &variantUUID, &variantIndex,
			&rating, &colorTag, &keywords,
			&title, &desc, &headline,
			&creator, &copyright,
			&city, &country, &location,
		); err != nil {
			return nil, err
		}

		r.ImageUUID, r.Filename, r.DisplayName = imageUUID.s, filename.s, displayName.s
		r.VariantPK, r.VariantUUID, r.VariantIndex = variantPK.i, variantUUID.s, variantIndex.i
		r.InsideCatalog, r.Trashed = inside.i != 0, trashed.i != 0
		r.CaptureDate, r.ImportDate = unixTime(expDate), unixTime(impDate)
		r.CameraMake, r.CameraModel, r.Lens = make_.s, model.s, lens.s
		r.ISO, r.Width, r.Height, r.FileSize = iso.i, width.i, height.i, fileSize.i
		r.Aperture, r.ShutterSpeed, r.FocalLength = aperture.f, shutter.f, focal.f
		r.QuickHash = quickHash.s
		r.Rating, r.ColorLabel = rating.i, ColorTags[colorTag.i]
		r.Keywords = ParseKeywords(keywords.s)
		r.Title, r.Description, r.Headline = title.s, desc.s, headline.s
		r.Creator, r.Copyright = creator.s, copyright.s
		r.City, r.Country, r.Location = city.s, country.s, location.s

		latV, okLat := ParseGPS(lat.s)
		lonV, okLon := ParseGPS(lon.s)
		if okLat && okLon {
			r.GPSLat, r.GPSLon, r.HasGPS = latV, lonV, true
		}

		r.Path, r.WindowsPath = c.resolve(winRoot.s, relPath.s, isRel.i != 0, r.Filename)
		r.Collections = mergeCollections(varColls[r.VariantPK], imgColls[r.ImagePK])
		r.Albums = mergeCollections(varAlbums[r.VariantPK], imgAlbums[r.ImagePK])
		out = append(out, r)
	}
	return out, rows.Err()
}

// resolve turns a ZPATHLOCATION row plus a filename into a local path and the
// path as Windows spells it. The local path is "" when the root is not mounted.
func (c *Catalog) resolve(winRoot, relPath string, isRel bool, filename string) (local, win string) {
	rel := strings.ReplaceAll(relPath, `\`, string(filepath.Separator))
	if isRel {
		// Relative to the catalog directory itself.
		return filepath.Join(c.opts.Dir, rel, filename),
			joinWin(c.opts.WinDir, relPath, filename)
	}
	base := c.mountFor(winRoot)
	if base == "" {
		return "", joinWin(winRoot, relPath, filename)
	}
	return filepath.Join(base, rel, filename), joinWin(winRoot, relPath, filename)
}

func joinWin(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.Trim(p, `\`); p != "" {
			kept = append(kept, p)
		}
	}
	joined := strings.Join(kept, `\`)
	// A UNC root must keep its leading double backslash.
	if len(parts) > 0 && strings.HasPrefix(parts[0], `\\`) {
		return `\\` + joined
	}
	return joined
}

// membership collects album membership, naming each collection by paths.
// Collections missing from paths come out as "", which mergeCollections drops.
// Both tables matter: variants carry the normal case, images carry the
// auto-generated "Recent Imports" albums.
func (c *Catalog) membership(paths map[int64]string) (byVariant, byImage map[int64][]string, err error) {
	byVariant = map[int64][]string{}
	byImage = map[int64][]string{}

	for _, t := range []struct {
		query string
		into  map[int64][]string
	}{
		{`SELECT ZVARIANT, ZCOLLECTION FROM ZVARIANTINCOLLECTION`, byVariant},
		{`SELECT ZIMAGE, ZCOLLECTION FROM ZIMAGEINCOLLECTION`, byImage},
	} {
		rows, err := c.db.Query(t.query)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var member, coll int64
			if err := rows.Scan(&member, &coll); err != nil {
				rows.Close()
				return nil, nil, err
			}
			t.into[member] = append(t.into[member], paths[coll])
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, nil, err
		}
		rows.Close()
	}
	return byVariant, byImage, nil
}

func mergeCollections(a, b []string) []string {
	if len(a)+len(b) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(a)+len(b))
	for _, s := range append(append([]string{}, a...), b...) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// Capture One writes coordinates in two shapes, and both occur in the same
// catalog: "59,56.7543N" (degrees and decimal minutes) is the common one, and
// "63,25,42N" (degrees, minutes, seconds) turns up on some phone imports.
var gpsPattern = regexp.MustCompile(
	`^\s*(-?\d+(?:\.\d+)?)\s*,\s*(\d+(?:\.\d+)?)\s*(?:,\s*(\d+(?:\.\d+)?)\s*)?([NSEW])\s*$`)

// ParseGPS decodes either shape into signed decimal degrees.
func ParseGPS(v string) (float64, bool) {
	m := gpsPattern.FindStringSubmatch(v)
	if m == nil {
		return 0, false
	}
	deg, err1 := strconv.ParseFloat(m[1], 64)
	min, err2 := strconv.ParseFloat(m[2], 64)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	dec := abs(deg) + min/60
	if m[3] != "" { // seconds present
		sec, err := strconv.ParseFloat(m[3], 64)
		if err != nil {
			return 0, false
		}
		dec += sec / 3600
	}
	if m[4] == "S" || m[4] == "W" {
		return -dec, true
	}
	return dec, true
}

// ParseKeywords decodes ZCONTENT_KEYWORDS, stored as "marta||0,oslo||1", into
// keywords ordered by the trailing index.
func ParseKeywords(v string) []string {
	if v == "" {
		return nil
	}
	type kw struct {
		order int
		name  string
	}
	parts := strings.Split(v, ",")
	items := make([]kw, 0, len(parts))
	for i, part := range parts {
		name, order := part, i
		if idx := strings.LastIndex(part, "||"); idx >= 0 {
			name = part[:idx]
			if n, err := strconv.Atoi(part[idx+2:]); err == nil {
				order = n
			}
		}
		if name != "" {
			items = append(items, kw{order, name})
		}
	}
	sort.SliceStable(items, func(a, b int) bool { return items[a].order < items[b].order })
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.name
	}
	return out
}

// unixTime converts a stored timestamp. Capture One uses plain Unix epoch
// seconds, not Core Data's 2001 epoch.
func unixTime(v nullFloat) time.Time {
	if !v.valid || v.f == 0 {
		return time.Time{}
	}
	sec, frac := int64(v.f), v.f-float64(int64(v.f))
	return time.Unix(sec, int64(frac*1e9)).UTC()
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}
