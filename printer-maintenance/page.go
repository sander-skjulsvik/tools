package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const dpi = 300

// Paper is a paper size: its IPP media keyword and its size at 300 DPI.
type Paper struct {
	Name          string
	MediaKeyword  string
	Width, Height int
}

var papers = map[string]Paper{
	"a4":     {"A4", "iso_a4_210x297mm", 2480, 3508},
	"letter": {"Letter", "na_letter_8.5x11in", 2550, 3300},
}

func paperByName(name string) (Paper, error) {
	p, ok := papers[strings.ToLower(name)]
	if !ok {
		return Paper{}, fmt.Errorf("unknown paper size %q (use A4 or Letter)", name)
	}
	return p, nil
}

type swatch struct {
	name string
	c    color.RGBA
}

// The primaries fire the cyan, magenta, yellow and black channels directly;
// the mixes put two channels on the paper at once. Neutral greys further down
// are what the printer lays down with its grey (and photo black) ink.
var swatches = []swatch{
	{"Cyan", color.RGBA{0, 174, 239, 255}},
	{"Magenta", color.RGBA{236, 0, 140, 255}},
	{"Yellow", color.RGBA{255, 241, 0, 255}},
	{"Black", color.RGBA{0, 0, 0, 255}},
	{"Red", color.RGBA{237, 28, 36, 255}},
	{"Green", color.RGBA{0, 166, 81, 255}},
	{"Blue", color.RGBA{46, 49, 145, 255}},
}

// renderPage draws the maintenance page: for every colour a band of thin
// vertical lines across the page (a white streak across a band shows a
// blocked nozzle), a grey ramp and a row of small swatches. Lines and small
// patches move a little of every ink without solid fills.
func renderPage(p Paper, title string, now time.Time) (*image.RGBA, error) {
	img := image.NewRGBA(image.Rect(0, 0, p.Width, p.Height))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)

	face := func(size float64) (font.Face, error) {
		f, err := opentype.Parse(goregular.TTF)
		if err != nil {
			return nil, err
		}
		return opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: dpi, Hinting: font.HintingFull})
	}
	titleFace, err := face(14)
	if err != nil {
		return nil, err
	}
	labelFace, err := face(8)
	if err != nil {
		return nil, err
	}
	text := func(f font.Face, c color.Color, x, y int, s string) {
		d := &font.Drawer{Dst: img, Src: image.NewUniform(c), Face: f, Dot: fixed.P(x, y)}
		d.DrawString(s)
	}
	fill := func(r image.Rectangle, c color.Color) {
		draw.Draw(img, r, image.NewUniform(c), image.Point{}, draw.Src)
	}

	margin := dpi / 2
	left, right := margin, p.Width-margin
	y := margin + 60
	text(titleFace, color.Black, left, y, title+" nozzle maintenance")
	y += 60
	text(labelFace, color.Gray{80}, left, y, "Printed "+now.Format("2006-01-02 15:04")+". A white streak across a band means a blocked nozzle: run a head cleaning.")
	y += 70

	const bandHeight, lineWidth, lineGap = 110, 2, 6
	for _, s := range swatches {
		text(labelFace, s.c, left, y, s.name)
		y += 20
		for x := left; x+lineWidth <= right; x += lineGap {
			fill(image.Rect(x, y, x+lineWidth, y+bandHeight), s.c)
		}
		y += bandHeight + 60
	}

	text(labelFace, color.Black, left, y, "Grey ramp (grey and photo black inks)")
	y += 20
	width := right - left
	for i := 0; i < width; i++ {
		v := uint8(255 * (width - i) / width)
		fill(image.Rect(left+i, y, left+i+1, y+90), color.Gray{v})
	}
	y += 90 + 60

	text(labelFace, color.Black, left, y, "Swatches")
	y += 20
	const side, gap = 110, 20
	x := left
	for _, s := range swatches {
		fill(image.Rect(x, y, x+side, y+side), s.c)
		x += side + gap
	}
	if y+side > p.Height-margin {
		return nil, fmt.Errorf("page layout overflows %s paper", p.Name)
	}
	return img, nil
}

// encodeJPEG encodes the page at a quality high enough to keep the thin
// lines sharp.
func encodeJPEG(img image.Image) ([]byte, error) {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 92}); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
