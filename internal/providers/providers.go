// Package providers defines channel provider abstractions and email
// implementations. It is stdlib-only (net/smtp, sync, fmt, strings, context).
package providers

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	mimepkg "mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// EmailMessage is a channel-agnostic email to send.
type EmailMessage struct {
	From    string
	To      string
	Subject string
	Text    string
	HTML    string
	// ReplyTo, when non-empty, sets the Reply-To header (a bare address). The
	// email two-way loop uses it to carry a tokenized reply mailbox
	// (reply+<token>@<inbound-domain>) so a recipient's reply routes back to
	// the originating conversation.
	ReplyTo string
	// Headers carries optional RFC 5322 headers such as In-Reply-To,
	// References, and List-Id. Reserved envelope headers and control
	// characters are filtered by SanitizeHeaders before wire serialization.
	Headers map[string]string
	// Attachments are files sent with the message. Empty for an email that
	// carries none, which is built exactly as before attachments existed.
	Attachments []Attachment
}

// Attachment is a file sent with an email. Content is the raw bytes; each
// provider encodes them for its own wire.
type Attachment struct {
	Filename    string
	ContentType string
	Content     []byte
}

// Result is the provider's send outcome (provider message id, etc.).
type Result struct {
	ProviderMessageID string
}

// EmailProvider sends an email and reports the result.
type EmailProvider interface {
	Send(ctx context.Context, msg EmailMessage) (Result, error)
}

// Capture is an in-memory EmailProvider for tests/e2e: it records every sent
// message (thread-safe) and returns a synthetic id.
type Capture struct {
	mu   sync.Mutex
	sent []EmailMessage
	seq  atomic.Uint64
}

// NewCapture returns an empty Capture.
func NewCapture() *Capture {
	return &Capture{}
}

// Send records msg and returns a synthetic provider message id.
func (c *Capture) Send(_ context.Context, msg EmailMessage) (Result, error) {
	c.mu.Lock()
	c.sent = append(c.sent, msg)
	c.mu.Unlock()
	id := c.seq.Add(1)
	return Result{ProviderMessageID: fmt.Sprintf("capture-%d", id)}, nil
}

// Sent returns a copy of the recorded messages.
func (c *Capture) Sent() []EmailMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]EmailMessage, len(c.sent))
	copy(out, c.sent)
	return out
}

// SMTP is a net/smtp EmailProvider. Config from explicit fields.
type SMTP struct {
	Addr     string // host:port
	Username string
	Password string
	Host     string
}

// smtpTimeout bounds a whole SMTP exchange when the caller's context has no
// deadline, matching the sendmail provider. A var so tests can shorten it.
var smtpTimeout = 30 * time.Second

// Send builds an RFC5322 message and dispatches it over SMTP with PlainAuth.
// It does what smtp.SendMail does (STARTTLS when offered, AUTH when offered)
// but on a connection bounded by ctx: smtp.SendMail sets no deadline, so a
// server that stops answering would hold the task forever.
func (s *SMTP) Send(ctx context.Context, msg EmailMessage) (Result, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, smtpTimeout)
		defer cancel()
	}
	mime, messageID := BuildMIME(msg)
	if err := s.send(ctx, msg.From, msg.To, mime); err != nil {
		return Result{}, fmt.Errorf("smtp send: %w", err)
	}
	return Result{ProviderMessageID: messageID}, nil
}

func (s *SMTP) send(ctx context.Context, from, to string, mime []byte) error {
	host, _, err := net.SplitHostPort(s.Addr)
	if err != nil {
		return err
	}
	conn, err := DialSMTP(ctx, s.Addr, host)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	// Closing the conn unblocks any read or write when ctx is cancelled early.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return err
		}
	}
	if ok, _ := c.Extension("AUTH"); ok {
		if err := c.Auth(smtp.PlainAuth("", s.Username, s.Password, s.Host)); err != nil {
			return err
		}
	}
	// The envelope takes bare addresses. A From like "Shop <a@b>" is valid in
	// the header but a server refuses it in MAIL FROM (501 5.5.4).
	if err := c.Mail(envelopeAddress(from)); err != nil {
		return err
	}
	if err := c.Rcpt(envelopeAddress(to)); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(mime); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// BuildMIME constructs an RFC 5322 message with CRLF line endings and returns
// it with the Message-ID it minted. When HTML is present the Content-Type is
// text/html and the HTML body is used; otherwise it is text/plain with the
// Text body.
//
// The message carries its own Date and Message-ID rather than leaving them to
// the MTA: a pipe to `sendmail -ti` gets them added by the MTA, but an SMTP
// relay may not, and the reply loop wants a Message-ID it can thread against.
//
// The body is quoted-printable, which is what Fossil's alerts.c does for the
// same reason: 8-bit text and lines over 998 octets do not survive every MTA
// and every pipe, while quoted-printable is safe in all of them and readable
// by anything.
func BuildMIME(msg EmailMessage) (mime []byte, messageID string) {
	messageID = newMessageID(msg.From)

	var b strings.Builder
	writeHeader := func(k, v string) {
		b.WriteString(k)
		b.WriteString(": ")
		b.WriteString(v)
		b.WriteString("\r\n")
	}
	writeHeader("From", msg.From)
	writeHeader("To", msg.To)
	if msg.ReplyTo != "" {
		writeHeader("Reply-To", msg.ReplyTo)
	}
	writeHeader("Subject", msg.Subject)
	writeHeader("Date", time.Now().UTC().Format(time.RFC1123Z))
	writeHeader("Message-ID", "<"+messageID+">")
	if headers := SanitizeHeaders(msg.Headers); len(headers) > 0 {
		keys := make([]string, 0, len(headers))
		for k := range headers {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			writeHeader(k, headers[k])
		}
	}
	writeHeader("MIME-Version", "1.0")

	if len(msg.Attachments) == 0 {
		writeBodyPart(&b, msg, writeHeader)
		return []byte(b.String()), messageID
	}

	// With attachments the message is multipart/mixed: the body (one part, or
	// a multipart/alternative) first, then one base64 part per file.
	boundary := newBoundary()
	writeHeader("Content-Type", "multipart/mixed; boundary=\""+boundary+"\"")
	b.WriteString("\r\n--" + boundary + "\r\n")
	writeBodyPart(&b, msg, writeHeader)
	for _, a := range msg.Attachments {
		b.WriteString("\r\n--" + boundary + "\r\n")
		ctype := a.ContentType
		if ctype == "" {
			ctype = "application/octet-stream"
		}
		writeHeader("Content-Type", mimepkg.FormatMediaType(ctype, map[string]string{"name": a.Filename}))
		writeHeader("Content-Transfer-Encoding", "base64")
		writeHeader("Content-Disposition", mimepkg.FormatMediaType("attachment", map[string]string{"filename": a.Filename}))
		b.WriteString("\r\n")
		writeBase64(&b, a.Content)
	}
	b.WriteString("\r\n--" + boundary + "--\r\n")
	return []byte(b.String()), messageID
}

// writeBodyPart writes the message's content headers, a blank line and the
// body: a multipart/alternative when both bodies are set, else one
// quoted-printable part.
func writeBodyPart(b *strings.Builder, msg EmailMessage, writeHeader func(k, v string)) {
	if msg.Text != "" && msg.HTML != "" {
		// Both bodies: multipart/alternative, text first and HTML last, since
		// RFC 2046 section 5.1.4 has the last part as the preferred one
		// (#369). A client that will not render HTML shows the text part.
		boundary := newBoundary()
		writeHeader("Content-Type", "multipart/alternative; boundary=\""+boundary+"\"")
		b.WriteString("\r\n")
		for _, part := range []struct{ ctype, body string }{
			{"text/plain; charset=\"utf-8\"", msg.Text},
			{"text/html; charset=\"utf-8\"", msg.HTML},
		} {
			b.WriteString("--" + boundary + "\r\n")
			writeHeader("Content-Type", part.ctype)
			writeHeader("Content-Transfer-Encoding", "quoted-printable")
			b.WriteString("\r\n")
			writeQuotedPrintable(b, part.body)
			b.WriteString("\r\n")
		}
		b.WriteString("--" + boundary + "--\r\n")
		return
	}

	contentType := "text/plain; charset=\"utf-8\""
	body := msg.Text
	if msg.HTML != "" {
		contentType = "text/html; charset=\"utf-8\""
		body = msg.HTML
	}
	writeHeader("Content-Type", contentType)
	writeHeader("Content-Transfer-Encoding", "quoted-printable")
	b.WriteString("\r\n")
	writeQuotedPrintable(b, body)
}

// writeBase64 writes content base64-encoded in 76-character lines, CRLF
// separated, with no trailing line break.
func writeBase64(b *strings.Builder, content []byte) {
	enc := base64.StdEncoding.EncodeToString(content)
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc)
}

// writeQuotedPrintable encodes body onto b. quotedprintable.Writer emits CRLF
// line endings and soft-wraps at 76.
func writeQuotedPrintable(b *strings.Builder, body string) {
	qp := quotedprintable.NewWriter(b)
	_, _ = qp.Write([]byte(body))
	_ = qp.Close()
}

// newBoundary returns a random multipart boundary. Quoted-printable output
// never contains "--" followed by 32 hex digits and "_n", so the boundary
// cannot collide with a body line.
func newBoundary() string {
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	return "_n" + hex.EncodeToString(buf[:])
}

// newMessageID mints a globally unique Message-ID local part @ the sender's
// domain, per RFC 5322 §3.6.4. The domain is taken from From ("Name <a@b>" or
// "a@b"); a From with no domain falls back to a fixed label so the id is still
// well-formed.
func newMessageID(from string) string {
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	domain := "notify.invalid"
	addr := from
	if i := strings.LastIndexByte(addr, '<'); i >= 0 {
		if j := strings.IndexByte(addr[i:], '>'); j >= 0 {
			addr = addr[i+1 : i+j]
		}
	}
	if at := strings.LastIndexByte(addr, '@'); at >= 0 && at < len(addr)-1 {
		domain = strings.TrimSpace(addr[at+1:])
	}
	return hex.EncodeToString(buf[:]) + "@" + domain
}

// envelopeAddress returns the bare address of an RFC 5322 mailbox, for the
// SMTP envelope: "Shop <a@b.example>" becomes "a@b.example". A value that
// does not parse is returned trimmed, so the server reports what is wrong
// with it.
func envelopeAddress(mailbox string) string {
	if a, err := mail.ParseAddress(mailbox); err == nil {
		return a.Address
	}
	return strings.TrimSpace(mailbox)
}

var reservedEmailHeaders = map[string]bool{
	"from":                      true,
	"to":                        true,
	"cc":                        true,
	"bcc":                       true,
	"subject":                   true,
	"date":                      true,
	"message-id":                true,
	"reply-to":                  true,
	"mime-version":              true,
	"content-type":              true,
	"content-transfer-encoding": true,
	"content-disposition":       true,
	"sender":                    true,
	"return-path":               true,
}

// SanitizeHeaders filters optional outbound email headers (such as
// In-Reply-To, References, and List-Id) before provider serialization.
// It rejects reserved envelope/MIME headers, invalid RFC 5322 field names,
// and empty values, and strips CR/LF and ASCII control bytes from values
// so untrusted template payloads cannot inject extra MIME headers.
// Returns nil when no valid headers remain so wire payloads omit the field.
func SanitizeHeaders(raw map[string]string) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make(map[string]string, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, k := range keys {
		name := strings.TrimSpace(k)
		if !validHeaderName(name) {
			continue
		}
		low := strings.ToLower(name)
		if reservedEmailHeaders[low] || seen[low] {
			continue
		}
		val := cleanHeaderValue(raw[k])
		if val == "" {
			continue
		}
		seen[low] = true
		out[name] = val
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// validHeaderName checks RFC 5322 §3.6.8 ftext: 1+ printable US-ASCII bytes
// excluding ':'.
func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c < 33 || c > 126 || c == ':' {
			return false
		}
	}
	return true
}

// cleanHeaderValue folds CR/LF/TAB to spaces, drops other ASCII control
// characters, and collapses surrounding whitespace.
func cleanHeaderValue(v string) string {
	var b strings.Builder
	b.Grow(len(v))
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c == '\r' || c == '\n' || c == '\t':
			b.WriteByte(' ')
		case c < 0x20 || c == 0x7f:
			// drop ASCII control bytes
		default:
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(b.String())
}
