package ipp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	req := NewRequest(OpGetPrinterAttributes, 7, "ipp://printer.example.org/ipp/print")
	req.Add(TagOperationGroup, TagKeyword, "requested-attributes", "marker-names", "marker-levels")
	req.AddInt(TagJobGroup, TagEnum, "print-quality", 4)
	req.Data = []byte("document")

	got, err := Decode(req.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if got.Code != OpGetPrinterAttributes || got.RequestID != 7 || got.Version != 0x0200 {
		t.Errorf("header = %#04x %d %#04x", got.Code, got.RequestID, got.Version)
	}
	a := got.Attrs()
	if s := a.Strings("requested-attributes"); !slices.Equal(s, []string{"marker-names", "marker-levels"}) {
		t.Errorf("requested-attributes = %q", s)
	}
	if n, ok := a.Int("print-quality"); !ok || n != 4 {
		t.Errorf("print-quality = %d, %v", n, ok)
	}
	if a.String("printer-uri") != "ipp://printer.example.org/ipp/print" {
		t.Errorf("printer-uri = %q", a.String("printer-uri"))
	}
	if string(got.Data) != "document" {
		t.Errorf("data = %q", got.Data)
	}
	if len(got.Groups) != 2 || got.Groups[1].Tag != TagJobGroup {
		t.Errorf("groups = %+v", got.Groups)
	}
}

// raw builds one encoded attribute value by hand.
func raw(tag byte, name string, value []byte) []byte {
	var b bytes.Buffer
	b.WriteByte(tag)
	_ = binary.Write(&b, binary.BigEndian, uint16(len(name)))
	b.WriteString(name)
	_ = binary.Write(&b, binary.BigEndian, uint16(len(value)))
	b.Write(value)
	return b.Bytes()
}

func TestDecodeSkipsCollections(t *testing.T) {
	var b bytes.Buffer
	b.Write([]byte{0x02, 0x00, 0x00, 0x00, 0, 0, 0, 1}) // successful-ok, request 1
	b.WriteByte(TagPrinterGroup)
	// media-col-ready: two collections, the second nested.
	b.Write(raw(TagBegCollection, "media-col-ready", nil))
	b.Write(raw(TagMemberAttrName, "", []byte("media-type")))
	b.Write(raw(TagKeyword, "", []byte("stationery")))
	b.Write(raw(TagEndCollection, "", nil))
	b.Write(raw(TagBegCollection, "", nil))
	b.Write(raw(TagMemberAttrName, "", []byte("media-size")))
	b.Write(raw(TagBegCollection, "", nil))
	b.Write(raw(TagMemberAttrName, "", []byte("x-dimension")))
	b.Write(raw(TagInteger, "", []byte{0, 0, 0x52, 0x08}))
	b.Write(raw(TagEndCollection, "", nil))
	b.Write(raw(TagEndCollection, "", nil))
	// marker-levels after the collection, with an additional value.
	b.Write(raw(TagInteger, "marker-levels", []byte{0, 0, 0, 80}))
	b.Write(raw(TagInteger, "", []byte{0xFF, 0xFF, 0xFF, 0xFE})) // -2: unknown
	b.WriteByte(TagEndOfAttributes)

	m, err := Decode(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	a := m.Attrs()
	if got := a.Ints("marker-levels"); !slices.Equal(got, []int{80, -2}) {
		t.Errorf("marker-levels = %v", got)
	}
	if _, ok := a["x-dimension"]; ok {
		t.Error("a collection member leaked out as a top-level attribute")
	}
	if _, ok := a["media-col-ready"]; !ok {
		t.Error("media-col-ready missing")
	}
}

func TestDecodeRejectsTruncated(t *testing.T) {
	req := NewRequest(OpGetPrinterAttributes, 1, "ipp://printer.example.org/ipp/print").Encode()
	for _, n := range []int{0, 8, 12, len(req) - 1} {
		if _, err := Decode(req[:n]); err == nil {
			t.Errorf("Decode of %d of %d bytes: no error", n, len(req))
		}
	}
}

func TestNewClient(t *testing.T) {
	for uri, want := range map[string]string{
		"ipp://192.168.1.20/ipp/print":    "http://192.168.1.20:631/ipp/print",
		"ipp://printer.example.org:8631/": "http://printer.example.org:8631/",
		"ipp://printer.example.org":       "http://printer.example.org:631/ipp/print",
		"ipp://[2001:db8::20]/ipp/print":  "http://[2001:db8::20]:631/ipp/print",
	} {
		c, err := NewClient(uri, "test", nil)
		if err != nil {
			t.Errorf("%s: %v", uri, err)
			continue
		}
		if c.httpURL != want {
			t.Errorf("%s -> %s, want %s", uri, c.httpURL, want)
		}
	}
	if c, err := NewClient("ipps://printer.example.org/ipp/print", "test", nil); err != nil || c.httpURL != "https://printer.example.org:631/ipp/print" {
		t.Errorf("ipps:// -> %v, %v", c, err)
	}
	for _, uri := range []string{"http://printer.example.org/", "ipp:///ipp/print"} {
		if _, err := NewClient(uri, "test", nil); err == nil {
			t.Errorf("%s: no error", uri)
		}
	}
}

func TestPinnedTLS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := &Message{Version: 0x0200, RequestID: 1}
		resp.Add(TagOperationGroup, TagCharset, "attributes-charset", "utf-8")
		resp.Add(TagPrinterGroup, TagText, "printer-make-and-model", "Test Printer")
		w.Header().Set("Content-Type", "application/ipp")
		_, _ = w.Write(resp.Encode())
	}))
	defer srv.Close()
	uri := "ipps://" + strings.TrimPrefix(srv.URL, "https://") + "/ipp/print"
	right := sha256.Sum256(srv.Certificate().Raw)
	wrong := sha256.Sum256([]byte("another certificate"))

	client := func(pin []byte) *Client {
		c, err := NewClient(uri, "test", &http.Client{Transport: &http.Transport{TLSClientConfig: PinnedTLSConfig(pin)}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	attrs, err := client(right[:]).GetPrinterAttributes(context.Background(), "printer-make-and-model")
	if err != nil || attrs.String("printer-make-and-model") != "Test Printer" {
		t.Fatalf("pinned certificate refused: %v", err)
	}
	_, err = client(wrong[:]).GetPrinterAttributes(context.Background(), "printer-make-and-model")
	if err == nil || !strings.Contains(err.Error(), Fingerprint(srv.Certificate().Raw)) {
		t.Errorf("wrong pin: err = %v, want the offered fingerprint named", err)
	}

	fp, _, err := FetchFingerprint(context.Background(), uri)
	if err != nil || fp != Fingerprint(srv.Certificate().Raw) {
		t.Errorf("FetchFingerprint = %s, %v", fp, err)
	}
	if b, err := ParseFingerprint(strings.ToLower(strings.ReplaceAll(fp, ":", ""))); err != nil || !bytes.Equal(b, right[:]) {
		t.Errorf("ParseFingerprint without colons: %x, %v", b, err)
	}
	if _, err := ParseFingerprint("AB:CD"); err == nil {
		t.Error("short fingerprint accepted")
	}
}

func TestUpgradeRequiredHint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUpgradeRequired)
	}))
	defer srv.Close()
	c, err := NewClient("ipp://"+strings.TrimPrefix(srv.URL, "http://")+"/ipp/print", "test", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.GetPrinterAttributes(context.Background(), "printer-state")
	if err == nil || !strings.Contains(err.Error(), "use ipps://") {
		t.Errorf("err = %v", err)
	}
}
