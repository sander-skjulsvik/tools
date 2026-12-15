package main

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"html"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// buildMessage makes a multipart/alternative email: the plain-text report and
// the same text in <pre>, so the table stays aligned in mail clients that use
// a proportional font for plain text.
func buildMessage(from string, to []string, subject, body string, now time.Time) ([]byte, error) {
	for _, addr := range append([]string{from}, to...) {
		if strings.ContainsAny(addr, "\r\n") {
			return nil, fmt.Errorf("email address %q contains a line break", addr)
		}
	}
	var parts bytes.Buffer
	mw := multipart.NewWriter(&parts)
	add := func(contentType, content string) error {
		w, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {contentType + "; charset=utf-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return err
		}
		qw := quotedprintable.NewWriter(w)
		if _, err := qw.Write([]byte(content)); err != nil {
			return err
		}
		return qw.Close()
	}
	if err := add("text/plain", body); err != nil {
		return nil, err
	}
	htmlBody := `<html><body><pre style="font-family: Menlo, Consolas, 'DejaVu Sans Mono', monospace; font-size: 13px;">` +
		html.EscapeString(body) + "</pre></body></html>"
	if err := add("text/html", htmlBody); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	domain := "printer-maintenance.invalid"
	if at := strings.LastIndex(from, "@"); at >= 0 {
		domain = from[at+1:]
	}
	var msg bytes.Buffer
	fmt.Fprintf(&msg, "From: %s\r\n", from)
	fmt.Fprintf(&msg, "To: %s\r\n", strings.Join(to, ", "))
	fmt.Fprintf(&msg, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&msg, "Date: %s\r\n", now.Format(time.RFC1123Z))
	fmt.Fprintf(&msg, "Message-ID: <%s@%s>\r\n", hex.EncodeToString(id), domain)
	msg.WriteString("MIME-Version: 1.0\r\n")
	fmt.Fprintf(&msg, "Content-Type: multipart/alternative; boundary=%s\r\n\r\n", mw.Boundary())
	msg.Write(parts.Bytes())
	return msg.Bytes(), nil
}

// sendMail sends over TLS only: implicit TLS on port 465, STARTTLS on any
// other port. A server without STARTTLS is an error, so the password never
// goes out in clear text.
func sendMail(m *MailConfig, msg []byte) error {
	addr := net.JoinHostPort(m.Host, strconv.Itoa(m.Port))
	tlsConfig := &tls.Config{ServerName: m.Host}
	var c *smtp.Client
	var err error
	if m.Port == 465 {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 30 * time.Second}, "tcp", addr, tlsConfig)
		if err != nil {
			return err
		}
		c, err = smtp.NewClient(conn, m.Host)
		if err != nil {
			conn.Close()
			return err
		}
	} else {
		conn, err := net.DialTimeout("tcp", addr, 30*time.Second)
		if err != nil {
			return err
		}
		c, err = smtp.NewClient(conn, m.Host)
		if err != nil {
			conn.Close()
			return err
		}
		if ok, _ := c.Extension("STARTTLS"); !ok {
			c.Close()
			return fmt.Errorf("%s doesn't offer STARTTLS", addr)
		}
		if err = c.StartTLS(tlsConfig); err != nil {
			c.Close()
			return err
		}
	}
	defer c.Close()
	if m.Username != "" {
		if err = c.Auth(smtp.PlainAuth("", m.Username, m.Password, m.Host)); err != nil {
			return err
		}
	}
	if err = c.Mail(m.From); err != nil {
		return err
	}
	for _, to := range m.To {
		if err = c.Rcpt(to); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err = w.Write(msg); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	return c.Quit()
}
