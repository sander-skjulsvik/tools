// Package ipp is a minimal IPP/2.0 client (RFC 8010, RFC 8011): enough to ask
// a printer for its attributes, send it a document, follow the job and cancel
// it. It talks to the printer directly over HTTP or HTTPS (ipps://, with the
// printer's self-signed certificate pinned), so no CUPS is needed.
package ipp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Operation ids (RFC 8011 section 5.4.15).
const (
	OpPrintJob              uint16 = 0x0002
	OpCancelJob             uint16 = 0x0008
	OpGetJobAttributes      uint16 = 0x0009
	OpGetPrinterAttributes  uint16 = 0x000B
	statusSuccessfulMaximum uint16 = 0x00FF
)

// Delimiter tags start an attribute group.
const (
	TagOperationGroup   byte = 0x01
	TagJobGroup         byte = 0x02
	TagEndOfAttributes  byte = 0x03
	TagPrinterGroup     byte = 0x04
	TagUnsupportedGroup byte = 0x05
)

// Value tags.
const (
	TagInteger         byte = 0x21
	TagBoolean         byte = 0x22
	TagEnum            byte = 0x23
	TagBegCollection   byte = 0x34
	TagEndCollection   byte = 0x37
	TagText            byte = 0x41
	TagName            byte = 0x42
	TagKeyword         byte = 0x44
	TagURI             byte = 0x45
	TagCharset         byte = 0x47
	TagNaturalLanguage byte = 0x48
	TagMimeMediaType   byte = 0x49
	TagMemberAttrName  byte = 0x4A
)

// Job states (RFC 8011 section 5.3.7).
const (
	JobPending    = 3
	JobHeld       = 4
	JobProcessing = 5
	JobStopped    = 6
	JobCanceled   = 7
	JobAborted    = 8
	JobCompleted  = 9
)

// Printer states (RFC 8011 section 5.4.11).
const (
	PrinterIdle       = 3
	PrinterProcessing = 4
	PrinterStopped    = 5
)

// Value is one attribute value with its tag. Raw holds the encoded bytes.
type Value struct {
	Tag byte
	Raw []byte
}

// Int decodes an integer or enum value.
func (v Value) Int() (int, bool) {
	if (v.Tag != TagInteger && v.Tag != TagEnum) || len(v.Raw) != 4 {
		return 0, false
	}
	return int(int32(binary.BigEndian.Uint32(v.Raw))), true
}

func (v Value) String() string { return string(v.Raw) }

// Attribute is a named attribute with one or more values.
type Attribute struct {
	Name   string
	Values []Value
}

// Group is an attribute group, such as the operation or job attributes.
type Group struct {
	Tag        byte
	Attributes []Attribute
}

// Message is an IPP request or response. Code is the operation id in a
// request and the status code in a response.
type Message struct {
	Version   uint16
	Code      uint16
	RequestID uint32
	Groups    []Group
	Data      []byte // document data after the attributes (requests only)
}

// Attrs maps attribute names to values across every group except the
// operation group's charset and language. Top-level attributes only; members
// of collections are skipped.
type Attrs map[string][]Value

// Ints returns every integer or enum value of an attribute.
func (a Attrs) Ints(name string) []int {
	var out []int
	for _, v := range a[name] {
		if n, ok := v.Int(); ok {
			out = append(out, n)
		}
	}
	return out
}

// Int returns the first integer or enum value of an attribute.
func (a Attrs) Int(name string) (int, bool) {
	ints := a.Ints(name)
	if len(ints) == 0 {
		return 0, false
	}
	return ints[0], true
}

// Strings returns every value of an attribute as text.
func (a Attrs) Strings(name string) []string {
	var out []string
	for _, v := range a[name] {
		out = append(out, v.String())
	}
	return out
}

// String returns the first value of an attribute as text, or "".
func (a Attrs) String(name string) string {
	s := a.Strings(name)
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

// Attrs flattens the message's groups into one map.
func (m *Message) Attrs() Attrs {
	out := Attrs{}
	for _, g := range m.Groups {
		for _, a := range g.Attributes {
			out[a.Name] = append(out[a.Name], a.Values...)
		}
	}
	return out
}

// NewRequest starts a request with the operation attributes every request
// must carry first: attributes-charset, attributes-natural-language and the
// printer-uri.
func NewRequest(op uint16, requestID uint32, printerURI string) *Message {
	m := &Message{Version: 0x0200, Code: op, RequestID: requestID}
	m.Groups = []Group{{Tag: TagOperationGroup}}
	m.Add(TagOperationGroup, TagCharset, "attributes-charset", "utf-8")
	m.Add(TagOperationGroup, TagNaturalLanguage, "attributes-natural-language", "en")
	m.Add(TagOperationGroup, TagURI, "printer-uri", printerURI)
	return m
}

// Add appends a text-like attribute with one or more values to a group,
// creating the group if the message doesn't have it yet.
func (m *Message) Add(group, tag byte, name string, values ...string) {
	vals := make([]Value, len(values))
	for i, s := range values {
		vals[i] = Value{Tag: tag, Raw: []byte(s)}
	}
	m.addValues(group, name, vals)
}

// AddInt appends an integer or enum attribute with one or more values to a
// group.
func (m *Message) AddInt(group, tag byte, name string, values ...int) {
	vals := make([]Value, len(values))
	for i, n := range values {
		raw := make([]byte, 4)
		binary.BigEndian.PutUint32(raw, uint32(int32(n)))
		vals[i] = Value{Tag: tag, Raw: raw}
	}
	m.addValues(group, name, vals)
}

func (m *Message) addValues(group byte, name string, vals []Value) {
	for i := range m.Groups {
		if m.Groups[i].Tag == group {
			m.Groups[i].Attributes = append(m.Groups[i].Attributes, Attribute{Name: name, Values: vals})
			return
		}
	}
	m.Groups = append(m.Groups, Group{Tag: group, Attributes: []Attribute{{Name: name, Values: vals}}})
}

// Encode serialises the message, followed by its document data.
func (m *Message) Encode() []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, m.Version)
	_ = binary.Write(&b, binary.BigEndian, m.Code)
	_ = binary.Write(&b, binary.BigEndian, m.RequestID)
	for _, g := range m.Groups {
		b.WriteByte(g.Tag)
		for _, a := range g.Attributes {
			for i, v := range a.Values {
				name := a.Name
				if i > 0 {
					name = "" // additional value of the same attribute
				}
				b.WriteByte(v.Tag)
				_ = binary.Write(&b, binary.BigEndian, uint16(len(name)))
				b.WriteString(name)
				_ = binary.Write(&b, binary.BigEndian, uint16(len(v.Raw)))
				b.Write(v.Raw)
			}
		}
	}
	b.WriteByte(TagEndOfAttributes)
	b.Write(m.Data)
	return b.Bytes()
}

var errTruncated = errors.New("ipp: message truncated")

// Decode parses a request or response. Collections are skipped as a whole:
// none of the attributes this package reads are collections.
func Decode(data []byte) (*Message, error) {
	if len(data) < 9 {
		return nil, errTruncated
	}
	m := &Message{
		Version:   binary.BigEndian.Uint16(data[0:2]),
		Code:      binary.BigEndian.Uint16(data[2:4]),
		RequestID: binary.BigEndian.Uint32(data[4:8]),
	}
	i := 8
	var group *Group
	var attr *Attribute
	depth := 0 // collection nesting
	for {
		if i >= len(data) {
			return nil, errTruncated
		}
		tag := data[i]
		i++
		if tag == TagEndOfAttributes {
			m.Data = data[i:]
			return m, nil
		}
		if tag <= 0x0F { // delimiter: a new group
			if depth != 0 {
				return nil, fmt.Errorf("ipp: group tag 0x%02x inside a collection", tag)
			}
			m.Groups = append(m.Groups, Group{Tag: tag})
			group = &m.Groups[len(m.Groups)-1]
			attr = nil
			continue
		}
		if group == nil {
			return nil, fmt.Errorf("ipp: value tag 0x%02x before any group", tag)
		}
		if i+2 > len(data) {
			return nil, errTruncated
		}
		nameLen := int(binary.BigEndian.Uint16(data[i:]))
		i += 2
		if i+nameLen+2 > len(data) {
			return nil, errTruncated
		}
		name := string(data[i : i+nameLen])
		i += nameLen
		valueLen := int(binary.BigEndian.Uint16(data[i:]))
		i += 2
		if i+valueLen > len(data) {
			return nil, errTruncated
		}
		raw := data[i : i+valueLen]
		i += valueLen

		switch tag {
		case TagBegCollection:
			depth++
			if depth == 1 && name != "" { // keep the attribute name, drop the members
				group.Attributes = append(group.Attributes, Attribute{Name: name})
				attr = &group.Attributes[len(group.Attributes)-1]
			}
			continue
		case TagEndCollection:
			if depth == 0 {
				return nil, errors.New("ipp: end of collection without a start")
			}
			depth--
			continue
		}
		if depth > 0 {
			continue // a member of a collection
		}
		v := Value{Tag: tag, Raw: append([]byte(nil), raw...)}
		if nameLen == 0 {
			if attr == nil {
				return nil, errors.New("ipp: additional value without an attribute")
			}
			attr.Values = append(attr.Values, v)
			continue
		}
		group.Attributes = append(group.Attributes, Attribute{Name: name, Values: []Value{v}})
		attr = &group.Attributes[len(group.Attributes)-1]
	}
}

// Client sends IPP requests to one printer.
type Client struct {
	PrinterURI string // ipp://host[:port]/path or ipps://...
	UserName   string // requesting-user-name
	HTTP       *http.Client

	httpURL   string
	requestID uint32
}

// HTTPURL maps an ipp:// or ipps:// printer URI to the http:// or https:// URL
// it is served at. The port defaults to 631 for both, as on most printers.
func HTTPURL(printerURI string) (string, error) {
	u, err := url.Parse(printerURI)
	if err != nil {
		return "", fmt.Errorf("printer URI %q: %w", printerURI, err)
	}
	scheme := map[string]string{"ipp": "http", "ipps": "https"}[u.Scheme]
	if scheme == "" {
		return "", fmt.Errorf("printer URI %q: use ipp:// or ipps://", printerURI)
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("printer URI %q has no host", printerURI)
	}
	host := u.Host
	if u.Port() == "" {
		host += ":631"
	}
	path := u.Path
	if path == "" {
		path = "/ipp/print"
	}
	return (&url.URL{Scheme: scheme, Host: host, Path: path}).String(), nil
}

// NewClient checks the printer URI. For ipps://, httpClient decides which
// certificates to trust; see PinnedTLSConfig.
func NewClient(printerURI, userName string, httpClient *http.Client) (*Client, error) {
	httpURL, err := HTTPURL(printerURI)
	if err != nil {
		return nil, err
	}
	return &Client{PrinterURI: printerURI, UserName: userName, HTTP: httpClient, httpURL: httpURL}, nil
}

// Fingerprint is the SHA-256 of a certificate, written as colon-separated
// upper-case hex, the way openssl and browsers show it.
func Fingerprint(cert []byte) string {
	sum := sha256.Sum256(cert)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

// ParseFingerprint accepts a SHA-256 fingerprint with or without colons, in
// either case.
func ParseFingerprint(s string) ([]byte, error) {
	b, err := hex.DecodeString(strings.ReplaceAll(strings.TrimSpace(s), ":", ""))
	if err != nil || len(b) != sha256.Size {
		return nil, errors.New("want a SHA-256 fingerprint: 64 hex digits, colons allowed")
	}
	return b, nil
}

// PinnedTLSConfig trusts exactly one certificate: the printer's own, by its
// SHA-256 fingerprint. Printers serve self-signed certificates no CA can
// vouch for, so pinning is what stands between this and blind trust. A
// mismatch names the certificate that was offered, so a printer that made
// itself a new one (after a reset, say) can be pinned again.
func PinnedTLSConfig(want []byte) *tls.Config {
	return &tls.Config{
		// The chain and name checks are replaced by the pin below.
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("printer sent no certificate")
			}
			got := sha256.Sum256(rawCerts[0])
			if !bytes.Equal(got[:], want) {
				return fmt.Errorf("printer certificate %s doesn't match the pinned fingerprint", Fingerprint(rawCerts[0]))
			}
			return nil
		},
	}
}

// FetchFingerprint connects to an ipps:// printer without trusting it and
// returns its certificate's fingerprint and subject, to be checked and pinned.
func FetchFingerprint(ctx context.Context, printerURI string) (fingerprint, subject string, err error) {
	httpURL, err := HTTPURL(printerURI)
	if err != nil {
		return "", "", err
	}
	u, _ := url.Parse(httpURL)
	if u.Scheme != "https" {
		return "", "", errors.New("only ipps:// printers have a certificate")
	}
	d := &tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}} // read only, nothing is sent
	conn, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return "", "", err
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", "", errors.New("printer sent no certificate")
	}
	return Fingerprint(certs[0].Raw), certs[0].Subject.String(), nil
}

// StatusError is returned when the printer answers with an error status.
type StatusError struct {
	Op      uint16
	Status  uint16
	Message string
}

func (e *StatusError) Error() string {
	s := fmt.Sprintf("ipp: operation 0x%04x failed with status 0x%04x", e.Op, e.Status)
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// NewRequest starts a request to this client's printer, with
// requesting-user-name set.
func (c *Client) NewRequest(op uint16) *Message {
	c.requestID++
	m := NewRequest(op, c.requestID, c.PrinterURI)
	m.Add(TagOperationGroup, TagName, "requesting-user-name", c.UserName)
	return m
}

// Do sends a request and returns the response attributes. A non-successful
// IPP status is returned as a *StatusError.
func (c *Client) Do(ctx context.Context, req *Message) (Attrs, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.httpURL, bytes.NewReader(req.Encode()))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/ipp")
	resp, err := c.HTTP.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUpgradeRequired {
		return nil, fmt.Errorf("ipp: %s requires encryption (HTTP 426): use ipps:// instead of ipp://", c.httpURL)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ipp: HTTP %s from %s", resp.Status, c.httpURL)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/ipp") {
		return nil, fmt.Errorf("ipp: unexpected content type %q from %s", ct, c.httpURL)
	}
	msg, err := Decode(body)
	if err != nil {
		return nil, err
	}
	attrs := msg.Attrs()
	if msg.Code > statusSuccessfulMaximum {
		return attrs, &StatusError{Op: req.Code, Status: msg.Code, Message: attrs.String("status-message")}
	}
	return attrs, nil
}

// GetPrinterAttributes asks for the named printer attributes.
func (c *Client) GetPrinterAttributes(ctx context.Context, names ...string) (Attrs, error) {
	req := c.NewRequest(OpGetPrinterAttributes)
	req.Add(TagOperationGroup, TagKeyword, "requested-attributes", names...)
	return c.Do(ctx, req)
}

// GetJobAttributes asks for the named attributes of a job.
func (c *Client) GetJobAttributes(ctx context.Context, jobID int, names ...string) (Attrs, error) {
	req := c.NewRequest(OpGetJobAttributes)
	req.AddInt(TagOperationGroup, TagInteger, "job-id", jobID)
	req.Add(TagOperationGroup, TagKeyword, "requested-attributes", names...)
	return c.Do(ctx, req)
}

// CancelJob cancels a job.
func (c *Client) CancelJob(ctx context.Context, jobID int) error {
	req := c.NewRequest(OpCancelJob)
	req.AddInt(TagOperationGroup, TagInteger, "job-id", jobID)
	_, err := c.Do(ctx, req)
	return err
}
