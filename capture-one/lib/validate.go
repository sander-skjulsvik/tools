package captureone

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Validate checks a catalog against every assumption this package makes about
// the schema, so a Capture One upgrade that moves the furniture is caught
// deliberately instead of by silently exporting wrong data.
//
// Each assumption is one Check. Add a Check here whenever you add code that
// depends on a new detail of the schema.

// Status is how a single assumption fared.
type Status int

const (
	Pass Status = iota
	// Warn is for assumptions that are statistical rather than structural: the
	// tooling still works, but the catalog no longer looks the way it did.
	Warn
	// Fail means this package will produce wrong results against this catalog.
	Fail
)

func (s Status) String() string {
	switch s {
	case Pass:
		return "PASS"
	case Warn:
		return "WARN"
	default:
		return "FAIL"
	}
}

// Check is the outcome of one assumption.
type Check struct {
	Name   string
	Status Status
	Detail string
}

// Report is the result of a full validation run.
type Report struct {
	CatalogVersion string
	Checks         []Check
}

// Failed reports whether any check failed outright.
func (r Report) Failed() bool {
	for _, c := range r.Checks {
		if c.Status == Fail {
			return true
		}
	}
	return false
}

// Counts summarises the run.
func (r Report) Counts() (pass, warn, fail int) {
	for _, c := range r.Checks {
		switch c.Status {
		case Pass:
			pass++
		case Warn:
			warn++
		default:
			fail++
		}
	}
	return
}

// requiredColumns lists, per table, the columns this package reads or writes.
var requiredColumns = map[string][]string{
	"ZIMAGE": {
		"Z_PK", "ZIMAGEUUID", "ZIMAGEFILENAME", "ZDISPLAYNAME", "ZIMAGELOCATION",
		"ZISINSIDECATALOG", "ZISTRASHED", "ZSIDECARPATH", "ZEXP_DATE", "ZIMPORTDATE",
		"ZCAMERA_MAKE", "ZCAMERA_MODEL", "ZCAMERA_LENS", "ZISO", "ZEXP_APERTURE",
		"ZEXP_SHUTTERSPEED", "ZEXP_FOCALLENGTH", "ZWIDTH", "ZHEIGHT", "ZFILE_SIZE",
		"ZGPSLATITUDE", "ZGPSLONGITUDE", "ZRAWFILEQUICKHASH",
	},
	"ZVARIANT": {
		"Z_PK", "ZIMAGE", "ZINDEX", "ZVARIANTUUID",
		"ZCOMBINEDSETTINGS", "ZADJUSTMENTLAYER", "ZDEFAULTLAYER",
	},
	"ZVARIANTLAYER": {"Z_PK", "Z_ENT", "ZVARIANT"},
	"ZVARIANTMETADATA": {
		"Z_PK", "ZLAYER", "ZBASIC_RATING", "ZCOLOR_TAG_INDEX", "ZCONTENT_KEYWORDS",
		"ZSTATUS_TITLE", "ZCONTENT_DESCRIPTION", "ZCONTENT_HEADLINE",
		"ZCONTACT_CREATOR", "ZSTATUS_COPYRIGHTNOTICE",
		"ZIMAGE_CITY", "ZIMAGE_COUNTRY", "ZIMAGE_LOCATION",
	},
	"ZPATHLOCATION": {
		"Z_PK", "Z_ENT", "ZWINROOT", "ZMACROOT", "ZRELATIVEPATH",
		"ZISRELATIVE", "ZVOLUME", "ZWINATTRIBUTE",
	},
	"ZCOLLECTION":          {"Z_PK", "Z_ENT", "ZNAME", "ZPARENT", "ZFOLDERLOCATION"},
	"ZVARIANTINCOLLECTION": {"ZVARIANT", "ZCOLLECTION"},
	"ZIMAGEINCOLLECTION":   {"ZIMAGE", "ZCOLLECTION"},
	"ZENTITIES":            {"Z_ENT", "ZNAME"},
}

// expectedEntities are the Z_ENT values this package hardcodes, and the names
// ZENTITIES must still give them.
var expectedEntities = map[int64]string{
	entPathLocation:  "PathLocation",
	12:               "Image",
	15:               "Variant",
	17:               "VariantAdjustmentLayer",
	18:               "VariantDefaultLayer",
	20:               "VariantCombinedLayer",
	entAlbum:         "AlbumCollection",
	entProject:       "ProjectCollection",
	entVirtualFolder: "VirtualFolderCollection",
	11:               "TrashCollection",
}

// Validate runs every check against the catalog.
func (c *Catalog) Validate() (Report, error) {
	var rep Report
	rep.CatalogVersion = c.catalogVersion()

	add := func(name string, status Status, format string, args ...any) {
		rep.Checks = append(rep.Checks,
			Check{name, status, fmt.Sprintf(format, args...)})
	}

	// --- structure -----------------------------------------------------------
	tables, err := c.tableNames()
	if err != nil {
		return rep, err
	}
	var missingTables []string
	for table := range requiredColumns {
		if !tables[table] {
			missingTables = append(missingTables, table)
		}
	}
	sort.Strings(missingTables)
	if len(missingTables) > 0 {
		add("tables exist", Fail, "missing: %s", strings.Join(missingTables, ", "))
		// Column checks below would just repeat the same news.
		return rep, nil
	}
	add("tables exist", Pass, "all %d required tables present", len(requiredColumns))

	var missingCols []string
	for table, want := range requiredColumns {
		have, err := c.columnNames(table)
		if err != nil {
			return rep, err
		}
		for _, col := range want {
			if !have[col] {
				missingCols = append(missingCols, table+"."+col)
			}
		}
	}
	sort.Strings(missingCols)
	if len(missingCols) > 0 {
		add("columns exist", Fail, "missing: %s", strings.Join(missingCols, ", "))
	} else {
		add("columns exist", Pass, "every column this package touches is present")
	}

	// --- entity numbering ----------------------------------------------------
	var wrongEntities []string
	for ent, want := range expectedEntities {
		var got string
		err := c.db.QueryRow(`SELECT ZNAME FROM ZENTITIES WHERE Z_ENT = ?`, ent).Scan(&got)
		if err != nil {
			wrongEntities = append(wrongEntities, fmt.Sprintf("%d absent (want %s)", ent, want))
		} else if got != want {
			wrongEntities = append(wrongEntities, fmt.Sprintf("%d is %s, want %s", ent, got, want))
		}
	}
	sort.Strings(wrongEntities)
	if len(wrongEntities) > 0 {
		add("Z_ENT numbering", Fail, "%s", strings.Join(wrongEntities, "; "))
	} else {
		add("Z_ENT numbering", Pass, "all %d hardcoded entity numbers still match", len(expectedEntities))
	}

	// --- the layer model -----------------------------------------------------
	var variants, combined int64
	c.db.QueryRow(`SELECT count(*) FROM ZVARIANT`).Scan(&variants)
	c.db.QueryRow(`SELECT count(*) FROM ZVARIANT v JOIN ZVARIANTLAYER l
	               ON l.Z_PK = v.ZCOMBINEDSETTINGS AND l.Z_ENT = 20`).Scan(&combined)
	switch {
	case variants == 0:
		add("combined layer", Warn, "catalog has no variants")
	case combined == variants:
		add("combined layer", Pass,
			"all %d variants point at a Z_ENT=20 combined layer", variants)
	default:
		add("combined layer", Fail,
			"only %d of %d variants point at a Z_ENT=20 layer; metadata joins would drop rows",
			combined, variants)
	}

	// The combined layer must remain the richest source of metadata, otherwise
	// exports silently lose ratings and keywords.
	combinedKW := c.countKeyworded("v.ZCOMBINEDSETTINGS")
	adjustKW := c.countKeyworded("v.ZADJUSTMENTLAYER")
	switch {
	case combinedKW == 0 && adjustKW == 0:
		// Both empty proves nothing — either the catalog has no keywords at
		// all, or the column this compares moved out from under us.
		add("combined layer is richest", Warn,
			"no keywords on either layer, so the layer roles could not be compared")
	case combinedKW >= adjustKW:
		add("combined layer is richest", Pass,
			"combined has %d keyworded rows vs %d on the adjustment layer", combinedKW, adjustKW)
	default:
		add("combined layer is richest", Warn,
			"adjustment layer has more keyworded rows (%d) than combined (%d); "+
				"the layer roles may have changed", adjustKW, combinedKW)
	}

	// --- collection tree -----------------------------------------------------
	var rootCount, nullParents int64
	c.db.QueryRow(`SELECT count(*) FROM ZCOLLECTION WHERE ZPARENT = ?`, rootParent).Scan(&rootCount)
	c.db.QueryRow(`SELECT count(*) FROM ZCOLLECTION WHERE ZPARENT IS NULL`).Scan(&nullParents)
	switch {
	case rootCount > 0:
		add("collection root sentinel", Pass,
			"%d root collections use ZPARENT = %d", rootCount, rootParent)
	case nullParents > 0:
		add("collection root sentinel", Fail,
			"roots now use ZPARENT IS NULL (%d rows), not %d; the tree walk needs updating",
			nullParents, rootParent)
	default:
		add("collection root sentinel", Warn, "no root collection found at all")
	}

	// --- path model ----------------------------------------------------------
	var relWithRoot, absWithoutRoot int64
	c.db.QueryRow(`SELECT count(*) FROM ZPATHLOCATION
	               WHERE ZISRELATIVE = 1 AND COALESCE(ZWINROOT,'') != ''`).Scan(&relWithRoot)
	c.db.QueryRow(`SELECT count(*) FROM ZPATHLOCATION
	               WHERE ZISRELATIVE = 0 AND COALESCE(ZWINROOT,'') = ''`).Scan(&absWithoutRoot)
	if relWithRoot == 0 && absWithoutRoot == 0 {
		add("path model", Pass, "ZISRELATIVE and ZWINROOT agree throughout")
	} else {
		add("path model", Fail,
			"%d relative rows carry a ZWINROOT and %d absolute rows lack one",
			relWithRoot, absWithoutRoot)
	}

	// ZSIDECARPATH is an identity key, not a location: it mirrors the relative
	// path for images that never moved, and keeps the old value for those that
	// did. A catalog where it always matches is fine; one where it rarely
	// matches means the column now means something else.
	var sidecarTotal, sidecarMatch int64
	c.db.QueryRow(`
		SELECT count(*),
		       sum(CASE WHEN i.ZSIDECARPATH =
		           replace(substr(p.ZRELATIVEPATH, 11), '\', '/') || '/' || i.ZIMAGEFILENAME
		           THEN 1 ELSE 0 END)
		FROM ZIMAGE i JOIN ZPATHLOCATION p ON p.Z_PK = i.ZIMAGELOCATION
		WHERE i.ZISINSIDECATALOG = 1 AND p.ZRELATIVEPATH LIKE 'Originals\%'
	`).Scan(&sidecarTotal, &sidecarMatch)
	if sidecarTotal == 0 {
		add("ZSIDECARPATH shape", Warn, "no catalog-internal images to check")
	} else if pct := 100 * float64(sidecarMatch) / float64(sidecarTotal); pct >= 90 {
		add("ZSIDECARPATH shape", Pass,
			"%.1f%% mirror their relative path (the rest are moved files, as expected)", pct)
	} else {
		add("ZSIDECARPATH shape", Warn,
			"only %.1f%% mirror their relative path; check it is still the "+
				"Adjustments/Cache key before relying on move behaviour", pct)
	}

	// --- field encodings -----------------------------------------------------
	// Dates are Unix epoch seconds. Core Data's own 2001 epoch would put every
	// capture date decades in the past, so a range check catches a switch.
	var dated, plausible int64
	lo := float64(time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC).Unix())
	hi := float64(time.Now().AddDate(1, 0, 0).Unix())
	c.db.QueryRow(`SELECT count(*), sum(CASE WHEN ZEXP_DATE BETWEEN ? AND ? THEN 1 ELSE 0 END)
	               FROM ZIMAGE WHERE ZEXP_DATE IS NOT NULL AND ZEXP_DATE != 0`,
		lo, hi).Scan(&dated, &plausible)
	if dated == 0 {
		add("dates are Unix epoch", Warn, "no capture dates to check")
	} else if pct := 100 * float64(plausible) / float64(dated); pct >= 99 {
		add("dates are Unix epoch", Pass, "%.1f%% of %d capture dates fall in a sane range", pct, dated)
	} else {
		add("dates are Unix epoch", Fail,
			"only %.1f%% of capture dates are plausible as Unix epoch seconds; "+
				"the epoch may have changed", pct)
	}

	rep.Checks = append(rep.Checks,
		c.sampleCheck("GPS format",
			`SELECT ZGPSLATITUDE FROM ZIMAGE
			 WHERE COALESCE(ZGPSLATITUDE,'') != '' LIMIT 500`,
			func(s string) bool { _, ok := ParseGPS(s); return ok },
			"degrees, decimal minutes and a hemisphere"),
		c.sampleCheck("keyword format",
			`SELECT ZCONTENT_KEYWORDS FROM ZVARIANTMETADATA
			 WHERE COALESCE(ZCONTENT_KEYWORDS,'') != '' LIMIT 500`,
			func(s string) bool { return strings.Contains(s, "||") },
			`comma separated "name||order"`))

	var tagTotal, tagKnown int64
	c.db.QueryRow(`SELECT count(*), sum(CASE WHEN ZCOLOR_TAG_INDEX BETWEEN 0 AND 7 THEN 1 ELSE 0 END)
	               FROM ZVARIANTMETADATA WHERE ZCOLOR_TAG_INDEX IS NOT NULL`).Scan(&tagTotal, &tagKnown)
	if tagTotal == 0 || tagKnown == tagTotal {
		add("colour tag range", Pass, "all %d colour tags are within the known 0-7", tagTotal)
	} else {
		add("colour tag range", Warn,
			"%d of %d colour tags fall outside 0-7; new colours would export unlabelled",
			tagTotal-tagKnown, tagTotal)
	}

	var ratingBad int64
	c.db.QueryRow(`SELECT count(*) FROM ZVARIANTMETADATA
	               WHERE ZBASIC_RATING IS NOT NULL AND ZBASIC_RATING NOT BETWEEN 0 AND 5`).Scan(&ratingBad)
	if ratingBad == 0 {
		add("rating range", Pass, "ratings are within 0-5")
	} else {
		add("rating range", Warn, "%d ratings fall outside 0-5", ratingBad)
	}

	return rep, nil
}

// sampleCheck tests a predicate against up to a few hundred real values.
func (c *Catalog) sampleCheck(name, query string, ok func(string) bool, want string) Check {
	rows, err := c.db.Query(query)
	if err != nil {
		return Check{name, Fail, fmt.Sprintf("query failed: %v", err)}
	}
	defer rows.Close()

	var total, good int
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			continue
		}
		total++
		if ok(s) {
			good++
		}
	}
	if total == 0 {
		return Check{name, Warn, "no values to check (expected " + want + ")"}
	}
	pct := 100 * float64(good) / float64(total)
	if pct >= 99 {
		return Check{name, Pass,
			fmt.Sprintf("%.0f%% of %d sampled values parse as %s", pct, total, want)}
	}
	return Check{name, Fail,
		fmt.Sprintf("only %.0f%% of %d sampled values parse as %s", pct, total, want)}
}

func (c *Catalog) catalogVersion() string {
	var v string
	// ZVERSIONINFO accumulates a row per Capture One version that opened the
	// catalog; the last one is the version that wrote it. ZFORMAT is the
	// readable build string, e.g. "16.5.0.2494 Pro Win".
	c.db.QueryRow(`SELECT ZFORMAT FROM ZVERSIONINFO ORDER BY Z_PK DESC LIMIT 1`).Scan(&v)
	return v
}

func (c *Catalog) countKeyworded(layerCol string) int64 {
	var n int64
	c.db.QueryRow(`SELECT count(*) FROM ZVARIANT v
	               JOIN ZVARIANTMETADATA m ON m.ZLAYER = ` + layerCol + `
	               WHERE COALESCE(m.ZCONTENT_KEYWORDS,'') != ''`).Scan(&n)
	return n
}

func (c *Catalog) tableNames() (map[string]bool, error) {
	rows, err := c.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}

func (c *Catalog) columnNames(table string) (map[string]bool, error) {
	rows, err := c.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}
