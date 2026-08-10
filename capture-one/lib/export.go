package captureone

import (
	"encoding/csv"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"time"
)

// CSVHeader names the columns WriteCSV emits, in order.
var CSVHeader = []string{
	"image_pk", "variant_pk", "filename", "path", "windows_path",
	"inside_catalog", "trashed", "capture_date", "camera_make", "camera_model",
	"lens", "iso", "aperture", "shutter_speed", "focal_length", "width",
	"height", "gps_lat", "gps_lon", "rating", "color_label", "keywords",
	"title", "description", "collections",
}

// WriteCSV writes records as CSV with a header row.
func WriteCSV(w io.Writer, records []Record) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(CSVHeader); err != nil {
		return err
	}
	for _, r := range records {
		if err := cw.Write([]string{
			strconv.FormatInt(r.ImagePK, 10),
			strconv.FormatInt(r.VariantPK, 10),
			r.Filename,
			r.Path,
			r.WindowsPath,
			strconv.FormatBool(r.InsideCatalog),
			strconv.FormatBool(r.Trashed),
			formatTime(r.CaptureDate),
			r.CameraMake,
			r.CameraModel,
			r.Lens,
			formatInt(r.ISO),
			formatFloat(r.Aperture),
			formatFloat(r.ShutterSpeed),
			formatFloat(r.FocalLength),
			formatInt(r.Width),
			formatInt(r.Height),
			formatGPS(r.GPSLat, r.HasGPS),
			formatGPS(r.GPSLon, r.HasGPS),
			strconv.FormatInt(r.Rating, 10),
			r.ColorLabel,
			strings.Join(r.Keywords, "; "),
			r.Title,
			r.Description,
			strings.Join(r.Collections, "; "),
		}); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// jsonRecord shapes a Record for JSON, dropping Go zero values that mean
// "absent" so consumers do not mistake them for real readings.
type jsonRecord struct {
	ImagePK       int64    `json:"image_pk"`
	ImageUUID     string   `json:"image_uuid,omitempty"`
	VariantPK     int64    `json:"variant_pk"`
	VariantUUID   string   `json:"variant_uuid,omitempty"`
	VariantIndex  int64    `json:"variant_index"`
	Filename      string   `json:"filename"`
	DisplayName   string   `json:"display_name,omitempty"`
	Path          string   `json:"path,omitempty"`
	WindowsPath   string   `json:"windows_path,omitempty"`
	InsideCatalog bool     `json:"inside_catalog"`
	Trashed       bool     `json:"trashed"`
	CaptureDate   string   `json:"capture_date,omitempty"`
	ImportDate    string   `json:"import_date,omitempty"`
	CameraMake    string   `json:"camera_make,omitempty"`
	CameraModel   string   `json:"camera_model,omitempty"`
	Lens          string   `json:"lens,omitempty"`
	ISO           int64    `json:"iso,omitempty"`
	Aperture      float64  `json:"aperture,omitempty"`
	ShutterSpeed  float64  `json:"shutter_speed,omitempty"`
	FocalLength   float64  `json:"focal_length,omitempty"`
	Width         int64    `json:"width,omitempty"`
	Height        int64    `json:"height,omitempty"`
	FileSize      int64    `json:"file_size,omitempty"`
	GPSLat        *float64 `json:"gps_lat,omitempty"`
	GPSLon        *float64 `json:"gps_lon,omitempty"`
	QuickHash     string   `json:"quick_hash,omitempty"`
	Rating        int64    `json:"rating"`
	ColorLabel    string   `json:"color_label,omitempty"`
	Keywords      []string `json:"keywords,omitempty"`
	Title         string   `json:"title,omitempty"`
	Description   string   `json:"description,omitempty"`
	Headline      string   `json:"headline,omitempty"`
	Creator       string   `json:"creator,omitempty"`
	Copyright     string   `json:"copyright,omitempty"`
	City          string   `json:"city,omitempty"`
	Country       string   `json:"country,omitempty"`
	Location      string   `json:"location,omitempty"`
	Collections   []string `json:"collections,omitempty"`
}

// WriteJSON writes records as a JSON array.
func WriteJSON(w io.Writer, records []Record) error {
	out := make([]jsonRecord, 0, len(records))
	for _, r := range records {
		j := jsonRecord{
			ImagePK: r.ImagePK, ImageUUID: r.ImageUUID,
			VariantPK: r.VariantPK, VariantUUID: r.VariantUUID,
			VariantIndex: r.VariantIndex,
			Filename:     r.Filename, DisplayName: r.DisplayName,
			Path: r.Path, WindowsPath: r.WindowsPath,
			InsideCatalog: r.InsideCatalog, Trashed: r.Trashed,
			CaptureDate: formatTime(r.CaptureDate), ImportDate: formatTime(r.ImportDate),
			CameraMake: r.CameraMake, CameraModel: r.CameraModel, Lens: r.Lens,
			ISO: r.ISO, Aperture: r.Aperture, ShutterSpeed: r.ShutterSpeed,
			FocalLength: r.FocalLength, Width: r.Width, Height: r.Height,
			FileSize: r.FileSize, QuickHash: r.QuickHash,
			Rating: r.Rating, ColorLabel: r.ColorLabel, Keywords: r.Keywords,
			Title: r.Title, Description: r.Description, Headline: r.Headline,
			Creator: r.Creator, Copyright: r.Copyright,
			City: r.City, Country: r.Country, Location: r.Location,
			Collections: r.Collections,
		}
		if r.HasGPS {
			lat, lon := r.GPSLat, r.GPSLon
			j.GPSLat, j.GPSLon = &lat, &lon
		}
		out = append(out, j)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", " ")
	return enc.Encode(out)
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}

func formatInt(v int64) string {
	if v == 0 {
		return ""
	}
	return strconv.FormatInt(v, 10)
}

func formatFloat(v float64) string {
	if v == 0 {
		return ""
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func formatGPS(v float64, ok bool) string {
	if !ok {
		return ""
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}
