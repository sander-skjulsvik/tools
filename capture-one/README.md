# Capture One catalog tools

Reading and rewriting a Capture One catalog (`*.cocatalogdb`) directly.

Derived by inspecting `\\TRUENAS\photos\CaptureOne\MainCaputreOneCatalog\MainCaputreOneCatalog.cocatalogdb`
(Capture One 16.5.0.2494 Pro Win, 90 234 images). Everything below was verified
against that catalog and the files on disk — see "How this was verified".

```
lib/       everything that knows about the schema
main.go    argument parsing, output, exit codes — nothing else
```

## Commands

```bash
go build -o capture-one .

# Check the catalog still matches the schema this tool assumes. Run this first,
# and after every Capture One upgrade.
./capture-one validate -catalog CAT.cocatalogdb

# Export every image and its metadata, paths resolved
./capture-one export -catalog CAT.cocatalogdb -format csv  -out export.csv
./capture-one export -catalog CAT.cocatalogdb -format json -out export.json

# Regenerate XMP sidecars for digiKam (dry run unless -apply)
./capture-one xmp -catalog CAT.cocatalogdb -apply

# List images the catalog points at that are no longer on disk
./capture-one missing -catalog CAT.cocatalogdb

# Move a folder of images and repoint the catalog at them (dry run unless -apply)
./capture-one move -catalog CAT.cocatalogdb \
    -from 'Originals\2022\10\9\0' \
    -to-root '\\TRUENAS\photos' -to-path 'sorted\2022-10' \
    -to-dir /mnt/truenas/photos/sorted/2022-10
```

When working on a *copy* of the database, pass `-catalog-dir` so catalog-relative
paths still resolve against the real catalog directory; `-win-catalog-dir` only
affects how paths are reported back.

`validate` exits non-zero if any check fails, so it drops straight into a
pre-flight script.

## Using it as a library

```go
cat, err := captureone.Open(path, captureone.Options{Dir: catalogDir, ReadOnly: true})
defer cat.Close()

records, err := cat.Records()   // images joined to variants and metadata
moves, err := cat.PlanMove(from, dest)
err = cat.ApplyMove(moves, dest)
report, err := cat.Validate()
```

`Catalog.DB()` exposes the `*sql.DB` for anything this package does not cover.

---

## Schema

It is a **Core Data** store — hence the `Z` prefixes, `Z_PK` primary keys and
`Z_ENT` entity discriminators. `ZENTITIES` maps `Z_ENT` numbers to names
(`12 = Image`, `15 = Variant`, `38 = PathLocation`, `2 = AlbumCollection`, …),
which is the key to reading the rest.

### The core chain

```
ZPATHLOCATION ──< ZIMAGE ──< ZVARIANT ──< ZVARIANTLAYER ──< ZVARIANTMETADATA
   (folders)      (files)   (an edit of    (3 per variant)   (rating, keywords,
                             a file)                          labels, IPTC)
```

- **`ZIMAGE`** — one row per file on disk. Filename, camera/EXIF fields, GPS,
  dimensions, hashes, `ZISTRASHED`, `ZISINSIDECATALOG`.
- **`ZVARIANT`** — one row per *editable version*. Almost always 1:1 with an
  image (in this catalog 90 209 images have one variant, 25 have 2–4).
- **`ZVARIANTLAYER`** — the adjustment stack, ~250 columns of sliders. Exactly
  three rows per variant, distinguished by `Z_ENT`:

  | `Z_ENT` | Entity | Pointed at by | Meaning |
  |---|---|---|---|
  | 18 | `VariantDefaultLayer` | `ZVARIANT.ZDEFAULTLAYER` | baseline from the file / XMP |
  | 17 | `VariantAdjustmentLayer` | `ZVARIANT.ZADJUSTMENTLAYER` | your edits |
  | 20 | `VariantCombinedLayer` | `ZVARIANT.ZCOMBINEDSETTINGS` | **the effective result** |

  (`Z_ENT 23`, `LocalAdjustmentsLayer`, appears for the few images with local
  adjustment masks.)
- **`ZVARIANTMETADATA`** — rating, colour tag, keywords, IPTC, joined via
  `ZVARIANTMETADATA.ZLAYER = ZVARIANTLAYER.Z_PK`.

**To read what Capture One actually shows, always go through the combined layer:**

```sql
SELECT i.ZIMAGEFILENAME, m.ZBASIC_RATING, m.ZCOLOR_TAG_INDEX, m.ZCONTENT_KEYWORDS
FROM ZIMAGE i
JOIN ZVARIANT         v ON v.ZIMAGE = i.Z_PK
JOIN ZVARIANTMETADATA m ON m.ZLAYER = v.ZCOMBINEDSETTINGS;
```

Joining the default or adjustment layer instead gives a partial answer — in this
catalog the combined layer has 16 620 keyworded rows where the adjustment layer
has 3 529.

### Where the files are

`ZIMAGE.ZIMAGELOCATION` → `ZPATHLOCATION.Z_PK`. The folder is stored once and
shared by every image in it (553 rows for 90 k images).

| `ZISRELATIVE` | Resolution |
|---|---|
| `1` | `<catalog directory>` + `ZRELATIVEPATH` — a file stored *inside* the catalog |
| `0` | `ZWINROOT` + `ZRELATIVEPATH` — a *referenced* file elsewhere |

`ZRELATIVEPATH` uses backslashes and never includes the filename; append
`ZIMAGE.ZIMAGEFILENAME`. `ZWINROOT` is a Windows root as typed —
`\\TRUENAS\photos`, `P:\`, `C:\` — so mapping it to a Linux mount point is on
you (`captureone.DefaultRoots`, overridable via `Options.Roots`). `ZMACROOT`,
`ZVOLUME` and `ZWINATTRIBUTE` are empty throughout this catalog.

### `ZSIDECARPATH` is not a path to the file

This one matters, and it is the thing most likely to bite you.

`ZIMAGE.ZSIDECARPATH` looks like a path (`2022/10/9/61/DSCF1013.JPG`, forward
slashes) and for 89 662 of 89 724 internal images it equals `ZRELATIVEPATH` minus
the leading `Originals\`. But it is **a stable identity key, not a location**. It
indexes the parallel trees:

```
Adjustments/LAM/<sidecarpath dir>/<filename>.comask   local adjustment masks
Adjustments/{ICC,LCC}/…                               profiles / lens casts
Cache/Previews/<sidecarpath dir>/…                    previews
Cache/Thumbnails/<zero-padded ZVARIANT.Z_PK>.cot      thumbnails
```

Proof that it is an identity and not a location: the 62 images where the two
disagree are all files that were *moved* — `ZRELATIVEPATH` followed them to the
new folder while `ZSIDECARPATH` stayed on the old value. Referenced images show
it more plainly still: files sitting in `\\TRUENAS\photos\to be inported` carry
`ZSIDECARPATH = 2024/3/4/506/_DSF5855.JPG`, a directory they have never been in.

**So: when you move a file, update `ZIMAGELOCATION` and leave `ZSIDECARPATH`
alone.** Rewriting it orphans that image's masks and previews. `ApplyMove` does
exactly this.

Thumbnails are keyed by **variant** PK, not image PK, so they need no attention
on a move at all.

### Collections

`ZCOLLECTION` is a tree via `ZPARENT`, with **`-1` as the root sentinel, not
`NULL`** (a recursive CTE starting at `ZPARENT IS NULL` returns nothing).
`Z_ENT` says what kind: `2` album, `3`/`36` folder, `5` smart, `7` project,
`8` virtual folder, `11` trash, `40` all-images.

Membership lives in two tables and you generally need both:

- `ZVARIANTINCOLLECTION` (21 116 rows) — the normal case
- `ZIMAGEINCOLLECTION` (29 960 rows) — the auto-generated "Recent Imports" albums

Smart collections store their rules as XML in `ZSMARTCRITERIA` /
`ZSEARCHCRITERIA` and have no membership rows — you would have to evaluate them
yourself. Folder collections (`Z_ENT = 36`) have a NULL `ZNAME`; their name comes
from `ZFOLDERLOCATION` → `ZPATHLOCATION`.

### Field encodings

| Field | Encoding |
|---|---|
| All dates (`ZEXP_DATE`, `ZIMPORTDATE`, `ZDATECREATED`, …) | **Unix epoch seconds**, *not* the Core Data 2001 epoch |
| `ZGPSLATITUDE` / `ZGPSLONGITUDE` | two shapes, see below |
| `ZCONTENT_KEYWORDS` | `"marta\|\|0,oslo\|\|1"` — comma-separated `name\|\|order` |
| `ZBASIC_RATING` | 0–5; NULL and 0 both mean unrated |
| `ZEXP_SHUTTERSPEED` | seconds as a float (0.02 = 1/50) |
| `ZCOLOR_TAG_INDEX` | see below |

**GPS has two formats in the same catalog**, and it is easy to miss the second:

- `59,56.7543N` — degrees, decimal minutes (18 101 values)
- `63,25,42N` — degrees, minutes, **seconds** (16 values, from some phone imports)

A parser that handles only the first silently drops the second. `ParseGPS`
handles both.

Colour tags — 1–4 and 6–7 confirmed against the XMP sidecars Capture One wrote
itself; **5 is inferred** from Capture One's tag order, because all 20 images
tagged 5 in this catalog have sidecars predating the tag and carry no label:

| 0 | 1 | 2 | 3 | 4 | 5 | 6 | 7 |
|---|---|---|---|---|---|---|---|
| none | Red | Orange | Yellow | Green | *Blue (inferred)* | Pink | Purple |

### Tables you can ignore

`ZCAPTUREPILOT`, `ZENABLEDOUTPUTRECIPE`, `ZSELECTEDVARIANTS`,
`ZCOMPAREVARIANTS`, `ZPROCESSHISTORY`, `ZDOCUMENTSETTING` — UI state, tethering
config and export history. `ZSIDECAR` is empty here. `ZKEYWORD` is the keyword
*library* (a nested set, `ZLEFT`/`ZRIGHT`) and is **not** how keywords attach to
photos; that is the `ZCONTENT_KEYWORDS` string on the metadata row.

---

## Surviving a Capture One upgrade

`validate` exists because everything above is reverse-engineered, and a Capture
One update is free to move any of it. It checks, against a real catalog:

- every table and column this package reads or writes still exists
- the `Z_ENT` numbers hardcoded here still name the entities they used to
- every variant still points at a `Z_ENT = 20` combined layer
- the combined layer is still the richest source of metadata
- collection roots still use `ZPARENT = -1` rather than NULL
- `ZISRELATIVE` and `ZWINROOT` still agree
- `ZSIDECARPATH` still mirrors the relative path for unmoved files
- capture dates are still plausible as Unix epoch seconds
- GPS values and keyword strings still parse
- colour tags are still within 0–7, ratings within 0–5

```
$ ./capture-one validate -catalog MainCaputreOneCatalog.cocatalogdb
catalog written by: 16.5.0.2494 Pro Win

PASS  tables exist                all 9 required tables present
PASS  Z_ENT numbering             all 8 hardcoded entity numbers still match
PASS  combined layer              all 90266 variants point at a Z_ENT=20 combined layer
...
13 passed, 0 warnings, 0 failed
```

`FAIL` means this package will produce wrong results against that catalog.
`WARN` means an assumption that is statistical rather than structural no longer
holds — worth a look, not necessarily broken.

**When you add code that leans on a new detail of the schema, add a check for it
in `lib/validate.go`.** That is the whole point of the file.

---

## Getting to digiKam

Capture One already writes XMP sidecars next to the originals containing
`xmp:Rating`, `xmp:Label`, `dc:subject` and `lightroom:hierarchicalSubject` —
exactly what digiKam reads. Point digiKam at the folders, enable sidecar
reading, and ratings/labels/keywords come across.

The catch: **those sidecars go stale.** In this catalog every image tagged Blue
has a sidecar written before the tag, with no `<xmp:Label>` at all. The database
is authoritative; the sidecars are a snapshot from whenever Capture One last
synced. So regenerate them from the database:

```bash
# dry run into a scratch tree first, then look at a few sidecars
./capture-one xmp -catalog CAT.cocatalogdb -out /tmp/xmp-test
./capture-one xmp -catalog CAT.cocatalogdb -out /tmp/xmp-test -apply

# then for real, beside the photos
./capture-one xmp -catalog CAT.cocatalogdb -drop-labels Orange,Pink -apply
```

This writes rating, colour label, keywords, title, description and albums. It
only writes next to files that exist, skips trashed images, and only for the
first variant — further variants have no file of their own to sit beside.

| Flag | Default | |
|---|---|---|
| `-naming` | `ext` | `ext` writes `DSCF0001.RAF.xmp`; `base` writes `DSCF0001.xmp`, as Capture One does. With `base` a RAF and the JPEG shot with it share one sidecar — 44 238 images in the main catalog — so `base` leaves every such image out rather than let one overwrite the other |
| `-albums` | `c1-album` | albums and projects become `c1-album\|<path>` in `lightroom:hierarchicalSubject` (not `dc:subject`, where they would show up as loose top-level tags). The per-import albums under *Recent Imports* / *Recent Captures* are left out. `""` writes no albums |
| `-drop-labels` | none | colour labels to leave out. darktable has five colours, so Orange and Pink have nowhere to go |
| `-out DIR` | beside the image | write into DIR followed by the image's local path instead |
| `-overwrite` | off | existing sidecars are left alone and counted otherwise. A `.RAF.xmp` may be darktable's own, holding its edit history |
| `-root WIN=LOCAL` | | map a Windows root on top of `DefaultRoots`, e.g. `-root 'E:\=/mnt/e'` |

With `-naming ext`, Capture One's own `DSCF0001.xmp` files are still lying next
to the photos, and digiKam reads `DSCF0001.xmp` *before* `DSCF0001.RAF.xmp`.
Move them aside before pointing digiKam at the folders.

What does **not** survive the trip: smart albums (no membership rows, only
rules) and adjustments. Adjustments are Capture One's own slider values in
`ZVARIANTLAYER` and mean nothing to digiKam; if you want the edited look you
have to render out processed files.

---

## Writing to the catalog safely

1. **Capture One must be closed, and the catalog must have shut down cleanly.**
   A `*.cocatalogdb-journal` file next to the database means it did not. Writing
   then is how you corrupt it. `CheckWritable` refuses, and `ApplyMove` calls it.
2. **Back up first.** `cp` the `.cocatalogdb`; it is self-contained.
3. **Do all related writes in one transaction.**
4. **Do not renumber `Z_PK`s**, and do not delete `ZPATHLOCATION` rows that
   other images still reference.
5. Set `Z_ENT` correctly on any row you insert — Core Data uses it to decide
   which class to instantiate, and a wrong value confuses Capture One rather
   than erroring. `ZPATHLOCATION` rows need `Z_ENT = 38`.
6. `PRAGMA integrity_check` afterwards, then open it in Capture One and look.

A move needs exactly three things: a `ZPATHLOCATION` row for the destination
(reused if one matches), `ZIMAGE.ZIMAGELOCATION` repointed at it (plus
`ZISINSIDECATALOG`), and the file moved along with its `.xmp`.

---

## How this was verified

- Path resolution: all 400 sampled catalog-internal images resolved to files
  that exist. The 337 sampled misses were all *referenced* images, and the
  folders were confirmed by hand to no longer contain those files — genuine
  broken links in the catalog, not a flaw in the rule.
- Colour tags and ratings: read back out of Capture One's own XMP sidecars.
- `ZSIDECARPATH` semantics: from the 62 moved-file discrepancies and the
  referenced images in `to be inported`.
- The export: cross-checked cell by cell against an independent implementation
  over all 90 266 rows × 25 columns. The only disagreements were the 16
  degrees/minutes/seconds coordinates, which this one decodes and the other
  dropped.
- `validate`: exercised against a deliberately damaged copy — a renamed column,
  a renumbered entity, roots switched to NULL parents and dates shifted to the
  Core Data epoch. All four were caught, and the run exited non-zero.
- `move`: exercised end-to-end on a copy of the real catalog with 178 dummy
  files — dry run, then `-apply`, then confirmed the new `ZPATHLOCATION` row,
  178 repointed images, `ZSIDECARPATH` untouched, files plus sidecars moved,
  `integrity_check` clean, and `validate` still passing on the rewritten
  catalog.
- Not verified: writing to the *live* catalog and reopening it in Capture One.
  Do that once on a copy before trusting it with the real thing.
