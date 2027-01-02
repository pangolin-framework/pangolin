// Package mail provides a provider-neutral transactional email port (Mailer),
// neutral message and SMTP transport contracts (TransportOptions,
// TransportFactory), strict CRLF header-injection defense, attachment/inline
// CID limits, MemoryMailer and NullMailer, and legacy v0.11 net/smtp and
// Renderer compatibility adapters.
package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"maps"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	texttpl "text/template"
	"text/template/parse"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
)

const DefaultMaxAttachmentBytes int64 = 10 << 20 // 10 MiB

var (
	ErrInvalid              = errors.New("MAIL_INVALID")
	ErrHeaderInjection      = errors.New("MAIL_HEADER_INJECTION")
	ErrTooLarge             = errors.New("MAIL_ATTACHMENT_TOO_LARGE")
	ErrTransportUnavailable = errors.New("MAIL_TRANSPORT_UNAVAILABLE")
	ErrSendFailed           = errors.New("MAIL_SEND_FAILED")
)

// Priority specifies outbound email importance.
type Priority string

const (
	PriorityNormal Priority = ""
	PriorityLow    Priority = "low"
	PriorityHigh   Priority = "high"
)

// SecurityMode configures SMTP transport encryption.
type SecurityMode string

const (
	SecurityNone        SecurityMode = "none"
	SecuritySTARTTLS    SecurityMode = "starttls"
	SecurityImplicitTLS SecurityMode = "implicit_tls"
)

// AuthType configures SMTP authentication mechanism.
type AuthType string

const (
	AuthNone        AuthType = "none"
	AuthAuto        AuthType = "auto"
	AuthPlain       AuthType = "plain"
	AuthLogin       AuthType = "login"
	AuthCRAMMD5     AuthType = "cram_md5"
	AuthSCRAMSHA1   AuthType = "scram_sha1"
	AuthSCRAMSHA256 AuthType = "scram_sha256"
	AuthXOAUTH2     AuthType = "xoauth2"
)

// Attachment carries one email file attachment.
type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

// InlineAttachment carries one CID-referenced inline attachment (e.g. embedded logo).
type InlineAttachment struct {
	ContentID   string
	Filename    string
	ContentType string
	Data        []byte
}

// Message represents one outbound email using panGOlin's neutral contract.
type Message struct {
	From              string
	FromName          string
	To                []string
	CC                []string
	BCC               []string
	ReplyTo           string
	Subject           string
	TextBody          string
	HTMLBody          string
	Attachments       []Attachment
	InlineAttachments []InlineAttachment
	Priority          Priority
	Headers           map[string]string
	IdempotencyKey    string
}

// Mailer delivers email messages.
type Mailer interface {
	Send(ctx context.Context, msg Message) error
}

// TransportOptions configures a provider-neutral SMTP transport (for example
// platform/mail/gomail). Password is always redacted by String and LogValue.
type TransportOptions struct {
	Host               string
	Port               int
	Username           string
	Password           string
	Security           SecurityMode
	Auth               AuthType
	HELO               string
	Timeout            time.Duration
	MaxAttachmentBytes int64
	TLSConfig          *tls.Config
	AllowInsecureAuth  bool
	Clock              clock.Clock
}

// Normalize returns a copy of o with safe defaults populated for unset fields.
// Unset Security defaults to SecuritySTARTTLS (fail-closed against plaintext).
func (o TransportOptions) Normalize() TransportOptions {
	o.Host = strings.TrimSpace(o.Host)
	o.HELO = strings.TrimSpace(o.HELO)
	if o.Security == "" {
		o.Security = SecuritySTARTTLS
	}
	if o.Auth == "" {
		if o.Username != "" {
			o.Auth = AuthAuto
		} else {
			o.Auth = AuthNone
		}
	}
	if o.Timeout == 0 {
		o.Timeout = 15 * time.Second
	}
	if o.MaxAttachmentBytes == 0 {
		o.MaxAttachmentBytes = DefaultMaxAttachmentBytes
	}
	return o
}

// Validate checks SMTP transport options, enforcing TLS/auth safety invariants
// and rejecting CRLF/NUL characters.
func (o TransportOptions) Validate() error {
	if hasCRLF(o.Host) || hasCRLF(o.HELO) || hasCRLF(o.Username) {
		return ErrHeaderInjection
	}
	if o.Timeout < 0 {
		return fmt.Errorf("%w: timeout must not be negative", ErrInvalid)
	}
	if o.MaxAttachmentBytes < 0 {
		return fmt.Errorf("%w: max attachment bytes must not be negative", ErrInvalid)
	}
	n := o.Normalize()
	if n.Host == "" || strings.ContainsAny(n.Host, " \t") {
		return fmt.Errorf("%w: valid SMTP host required", ErrInvalid)
	}
	if n.Port < 1 || n.Port > 65535 {
		return fmt.Errorf("%w: SMTP port must be between 1 and 65535", ErrInvalid)
	}
	switch n.Security {
	case SecurityNone, SecuritySTARTTLS, SecurityImplicitTLS:
	default:
		return fmt.Errorf("%w: unsupported SMTP security mode %q", ErrInvalid, n.Security)
	}
	switch n.Auth {
	case AuthNone, AuthAuto, AuthPlain, AuthLogin, AuthCRAMMD5, AuthSCRAMSHA1, AuthSCRAMSHA256, AuthXOAUTH2:
	default:
		return fmt.Errorf("%w: unsupported SMTP auth type %q", ErrInvalid, n.Auth)
	}
	if n.Auth != AuthNone && strings.TrimSpace(n.Username) == "" {
		return fmt.Errorf("%w: SMTP username required for auth %q", ErrInvalid, n.Auth)
	}
	if n.Security == SecurityNone && n.Auth != AuthNone && !n.AllowInsecureAuth {
		return fmt.Errorf("%w: refusing SMTP auth %q over plaintext without AllowInsecureAuth", ErrInvalid, n.Auth)
	}
	return nil
}

// String formats TransportOptions with Password strictly redacted.
func (o TransportOptions) String() string {
	n := o.Normalize()
	pw := ""
	if o.Password != "" {
		pw = "[REDACTED]"
	}
	return fmt.Sprintf("TransportOptions{Host:%q, Port:%d, Security:%q, Auth:%q, Username:%q, Password:%q, Timeout:%s, AllowInsecureAuth:%t}",
		n.Host, n.Port, n.Security, n.Auth, n.Username, pw, n.Timeout, n.AllowInsecureAuth)
}

// LogValue implements slog.LogValuer with Password strictly redacted.
func (o TransportOptions) LogValue() slog.Value {
	n := o.Normalize()
	pw := ""
	if o.Password != "" {
		pw = "[REDACTED]"
	}
	return slog.GroupValue(
		slog.String("host", n.Host),
		slog.Int("port", n.Port),
		slog.String("security", string(n.Security)),
		slog.String("auth", string(n.Auth)),
		slog.String("username", n.Username),
		slog.String("password", pw),
		slog.Duration("timeout", n.Timeout),
		slog.Bool("allow_insecure_auth", n.AllowInsecureAuth),
	)
}

// TransportFactory constructs a Mailer from neutral TransportOptions.
// The production SMTP implementation lives in sub-module platform/mail/gomail.
type TransportFactory interface {
	NewMailer(opts TransportOptions) (Mailer, error)
}

func hasCRLF(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

func validateAddr(addr string) (string, error) {
	t := strings.TrimSpace(addr)
	if t == "" || hasCRLF(addr) {
		return "", ErrHeaderInjection
	}
	parsed, err := mail.ParseAddress(t)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return parsed.Address, nil
}

// Validate checks CRLF injection, valid addresses, recipients, and attachment size caps.
func Validate(msg Message, maxAttachmentBytes int64) error {
	if maxAttachmentBytes <= 0 {
		maxAttachmentBytes = DefaultMaxAttachmentBytes
	}
	if _, err := validateAddr(msg.From); err != nil {
		return err
	}
	if hasCRLF(msg.FromName) {
		return ErrHeaderInjection
	}
	switch msg.Priority {
	case PriorityNormal, PriorityLow, PriorityHigh:
	default:
		return fmt.Errorf("%w: unsupported priority %q", ErrInvalid, msg.Priority)
	}
	if len(msg.To) == 0 && len(msg.CC) == 0 && len(msg.BCC) == 0 {
		return fmt.Errorf("%w: at least one recipient required", ErrInvalid)
	}
	for _, list := range [][]string{msg.To, msg.CC, msg.BCC} {
		for _, a := range list {
			if _, err := validateAddr(a); err != nil {
				return err
			}
		}
	}
	if msg.ReplyTo != "" {
		if _, err := validateAddr(msg.ReplyTo); err != nil {
			return err
		}
	}
	if hasCRLF(msg.Subject) || strings.TrimSpace(msg.Subject) == "" {
		if hasCRLF(msg.Subject) {
			return ErrHeaderInjection
		}
		return fmt.Errorf("%w: subject required", ErrInvalid)
	}
	for k, v := range msg.Headers {
		if strings.TrimSpace(k) == "" || hasCRLF(k) || hasCRLF(v) {
			return ErrHeaderInjection
		}
	}
	if msg.TextBody == "" && msg.HTMLBody == "" {
		return fmt.Errorf("%w: text or html body required", ErrInvalid)
	}
	var total int64
	for _, att := range msg.Attachments {
		if strings.TrimSpace(att.Filename) == "" || hasCRLF(att.Filename) || hasCRLF(att.ContentType) {
			return ErrHeaderInjection
		}
		total += int64(len(att.Data))
		if total > maxAttachmentBytes {
			return ErrTooLarge
		}
	}
	if len(msg.InlineAttachments) > 0 {
		seenCID := make(map[string]struct{}, len(msg.InlineAttachments))
		for _, in := range msg.InlineAttachments {
			if strings.TrimSpace(in.ContentID) == "" || strings.TrimSpace(in.Filename) == "" ||
				hasCRLF(in.ContentID) || hasCRLF(in.Filename) || hasCRLF(in.ContentType) {
				return ErrHeaderInjection
			}
			cid := strings.TrimSpace(in.ContentID)
			if _, dup := seenCID[cid]; dup {
				return fmt.Errorf("%w: duplicate inline content_id %q", ErrInvalid, cid)
			}
			seenCID[cid] = struct{}{}
			total += int64(len(in.Data))
			if total > maxAttachmentBytes {
				return ErrTooLarge
			}
		}
	}
	return nil
}

// BuildMIME encodes msg as a strict RFC 5322 / MIME multipart message.
func BuildMIME(msg Message, maxAttachmentBytes int64) ([]byte, []string, error) {
	if err := Validate(msg, maxAttachmentBytes); err != nil {
		return nil, nil, err
	}
	var envelopeTo []string
	for _, list := range [][]string{msg.To, msg.CC, msg.BCC} {
		for _, a := range list {
			addr, _ := validateAddr(a)
			envelopeTo = append(envelopeTo, addr)
		}
	}
	var buf bytes.Buffer
	writeHdr := func(k, v string) {
		fmt.Fprintf(&buf, "%s: %s\r\n", k, v)
	}
	writeHdr("From", strings.TrimSpace(msg.From))
	if len(msg.To) > 0 {
		writeHdr("To", strings.Join(msg.To, ", "))
	}
	if len(msg.CC) > 0 {
		writeHdr("Cc", strings.Join(msg.CC, ", "))
	}
	if msg.ReplyTo != "" {
		writeHdr("Reply-To", strings.TrimSpace(msg.ReplyTo))
	}
	writeHdr("Subject", msg.Subject)
	writeHdr("MIME-Version", "1.0")
	for k, v := range msg.Headers {
		lk := strings.ToLower(k)
		if lk == "from" || lk == "to" || lk == "cc" || lk == "bcc" || lk == "subject" || lk == "mime-version" || lk == "reply-to" {
			continue
		}
		writeHdr(k, v)
	}
	if len(msg.Attachments) == 0 && msg.HTMLBody == "" {
		writeHdr("Content-Type", `text/plain; charset="UTF-8"`)
		buf.WriteString("\r\n")
		buf.WriteString(msg.TextBody)
		return buf.Bytes(), envelopeTo, nil
	}

	mixed := multipart.NewWriter(&buf)
	if len(msg.Attachments) > 0 {
		writeHdr("Content-Type", `multipart/mixed; boundary="`+mixed.Boundary()+`"`)
		buf.WriteString("\r\n")
		altPart, err := mixed.CreatePart(textproto.MIMEHeader{
			"Content-Type": []string{fmt.Sprintf(`multipart/alternative; boundary="%s_alt"`, mixed.Boundary())},
		})
		if err != nil {
			return nil, nil, err
		}
		if err := writeAlternative(altPart, mixed.Boundary()+"_alt", msg.TextBody, msg.HTMLBody); err != nil {
			return nil, nil, err
		}
		for _, att := range msg.Attachments {
			ct := att.ContentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			part, err := mixed.CreatePart(textproto.MIMEHeader{
				"Content-Type":              []string{ct},
				"Content-Transfer-Encoding": []string{"base64"},
				"Content-Disposition":       []string{fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(att.Filename, `"`, ""))},
			})
			if err != nil {
				return nil, nil, err
			}
			enc := base64.NewEncoder(base64.StdEncoding, part)
			_, _ = enc.Write(att.Data)
			_ = enc.Close()
		}
		_ = mixed.Close()
		return buf.Bytes(), envelopeTo, nil
	}

	alt := multipart.NewWriter(&buf)
	writeHdr("Content-Type", `multipart/alternative; boundary="`+alt.Boundary()+`"`)
	buf.WriteString("\r\n")
	if msg.TextBody != "" {
		p, err := alt.CreatePart(textproto.MIMEHeader{"Content-Type": []string{`text/plain; charset="UTF-8"`}})
		if err != nil {
			return nil, nil, err
		}
		_, _ = p.Write([]byte(msg.TextBody))
	}
	if msg.HTMLBody != "" {
		p, err := alt.CreatePart(textproto.MIMEHeader{"Content-Type": []string{`text/html; charset="UTF-8"`}})
		if err != nil {
			return nil, nil, err
		}
		_, _ = p.Write([]byte(msg.HTMLBody))
	}
	_ = alt.Close()
	return buf.Bytes(), envelopeTo, nil
}

func writeAlternative(w interface{ Write([]byte) (int, error) }, boundary, textBody, htmlBody string) error {
	alt := multipart.NewWriter(w)
	if err := alt.SetBoundary(boundary); err != nil {
		return err
	}
	if textBody != "" {
		p, err := alt.CreatePart(textproto.MIMEHeader{"Content-Type": []string{`text/plain; charset="UTF-8"`}})
		if err != nil {
			return err
		}
		_, _ = p.Write([]byte(textBody))
	}
	if htmlBody != "" {
		p, err := alt.CreatePart(textproto.MIMEHeader{"Content-Type": []string{`text/html; charset="UTF-8"`}})
		if err != nil {
			return err
		}
		_, _ = p.Write([]byte(htmlBody))
	}
	return alt.Close()
}

// MemoryMailer captures outbound messages in memory for tests (e.g. pangolintest).
type MemoryMailer struct {
	mu                 sync.Mutex
	messages           []Message
	maxAttachmentBytes int64
}

func NewMemoryMailer() *MemoryMailer {
	return &MemoryMailer{maxAttachmentBytes: DefaultMaxAttachmentBytes}
}

func (m *MemoryMailer) Send(ctx context.Context, msg Message) error {
	if ctx == nil {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := Validate(msg, m.maxAttachmentBytes); err != nil {
		return err
	}
	cp := msg
	cp.To = slices.Clone(msg.To)
	cp.CC = slices.Clone(msg.CC)
	cp.BCC = slices.Clone(msg.BCC)
	if len(msg.Headers) > 0 {
		cp.Headers = maps.Clone(msg.Headers)
	}
	if len(msg.Attachments) > 0 {
		cp.Attachments = make([]Attachment, len(msg.Attachments))
		for i, att := range msg.Attachments {
			att.Data = slices.Clone(att.Data)
			cp.Attachments[i] = att
		}
	}
	if len(msg.InlineAttachments) > 0 {
		cp.InlineAttachments = make([]InlineAttachment, len(msg.InlineAttachments))
		for i, in := range msg.InlineAttachments {
			in.Data = slices.Clone(in.Data)
			cp.InlineAttachments[i] = in
		}
	}
	m.mu.Lock()
	m.messages = append(m.messages, cp)
	m.mu.Unlock()
	return nil
}

func (m *MemoryMailer) Sent() []Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Message, len(m.messages))
	copy(out, m.messages)
	return out
}

// Reset clears all captured messages.
func (m *MemoryMailer) Reset() {
	m.mu.Lock()
	m.messages = nil
	m.mu.Unlock()
}

// NullMailer validates outbound messages and discards them without sending.
type NullMailer struct {
	maxAttachmentBytes int64
}

// NewNullMailer constructs a NullMailer using DefaultMaxAttachmentBytes.
func NewNullMailer() *NullMailer {
	return &NullMailer{maxAttachmentBytes: DefaultMaxAttachmentBytes}
}

// Send validates ctx and msg without performing any network delivery.
func (n *NullMailer) Send(ctx context.Context, msg Message) error {
	if ctx == nil {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if n == nil {
		return ErrInvalid
	}
	return Validate(msg, n.maxAttachmentBytes)
}

// SMTPConfig configures the legacy pure-stdlib SMTPMailer.
//
// Deprecated: Use TransportOptions with sub-module platform/mail/gomail instead.
type SMTPConfig struct {
	Addr               string
	Username           string
	Password           string
	ImplicitTLS        bool
	RequireSTARTTLS    bool
	TLSConfig          *tls.Config
	Timeout            time.Duration
	MaxAttachmentBytes int64
	Clock              clock.Clock
}

// SMTPMailer delivers messages over net/smtp with TLS/STARTTLS and CRLF defenses.
//
// Deprecated: Use platform/mail/gomail.New with TransportOptions instead.
type SMTPMailer struct {
	cfg SMTPConfig
}

// NewSMTPMailer constructs a legacy net/smtp Mailer.
//
// Deprecated: Use platform/mail/gomail.New with TransportOptions instead.
func NewSMTPMailer(cfg SMTPConfig) (*SMTPMailer, error) {
	if strings.TrimSpace(cfg.Addr) == "" {
		return nil, fmt.Errorf("%w: SMTP Addr required", ErrInvalid)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	if cfg.MaxAttachmentBytes <= 0 {
		cfg.MaxAttachmentBytes = DefaultMaxAttachmentBytes
	}
	return &SMTPMailer{cfg: cfg}, nil
}

func (s *SMTPMailer) Send(ctx context.Context, msg Message) error {
	if ctx == nil {
		return ErrInvalid
	}
	raw, recipients, err := BuildMIME(msg, s.cfg.MaxAttachmentBytes)
	if err != nil {
		return err
	}
	fromAddr, err := validateAddr(msg.From)
	if err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(s.cfg.Addr)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	tlsCfg := s.cfg.TLSConfig
	if tlsCfg == nil {
		tlsCfg = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	}
	if _, hasDL := ctx.Deadline(); !hasDL {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.cfg.Timeout)
		defer cancel()
	}
	dialer := &net.Dialer{Timeout: s.cfg.Timeout}
	var conn net.Conn
	if s.cfg.ImplicitTLS {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: tlsCfg}).DialContext(ctx, "tcp", s.cfg.Addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", s.cfg.Addr)
	}
	if err != nil {
		return err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer func() { _ = client.Close() }()
	if !s.cfg.ImplicitTLS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return err
			}
		} else if s.cfg.RequireSTARTTLS {
			return fmt.Errorf("%w: server does not support STARTTLS", ErrInvalid)
		}
	}
	if s.cfg.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, host)); err != nil {
			return err
		}
	}
	if err := client.Mail(fromAddr); err != nil {
		return err
	}
	for _, rcpt := range recipients {
		if err := client.Rcpt(rcpt); err != nil {
			return err
		}
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}

// Renderer renders localized multipart HTML (auto-escaped) and plain-text mail
// templates loaded from an io/fs.FS (typically kernel/vfs Overlay).
//
// Deprecated: Use platform/mailtemplate instead for Subject/HTML/Text,
// reusable layouts, i18n helpers, bounded output, and DB override support.
type Renderer struct {
	FS fs.FS
}

func (r *Renderer) readLocalized(name, locale, ext string) ([]byte, bool, error) {
	candidates := []string{}
	if loc := strings.TrimSpace(locale); loc != "" {
		candidates = append(candidates, name+"."+loc+ext)
		if idx := strings.IndexByte(loc, '-'); idx > 0 {
			candidates = append(candidates, name+"."+loc[:idx]+ext)
		}
	}
	candidates = append(candidates, name+ext)
	for _, path := range candidates {
		b, err := fs.ReadFile(r.FS, path)
		if err == nil {
			return b, true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, false, err
		}
	}
	return nil, false, nil
}

// Render renders <name>.<locale>.html/.txt (falling back to <name>.html/.txt).
func (r *Renderer) Render(name, locale string, data any) (textBody, htmlBody string, err error) {
	if r == nil || r.FS == nil || strings.TrimSpace(name) == "" {
		return "", "", ErrInvalid
	}
	if rawTxt, ok, rErr := r.readLocalized(name, locale, ".txt"); rErr != nil {
		return "", "", rErr
	} else if ok {
		tpl, pErr := texttpl.New(name + ".txt").Option("missingkey=error").Parse(string(rawTxt))
		if pErr != nil {
			return "", "", pErr
		}
		var b bytes.Buffer
		if eErr := tpl.Execute(&b, data); eErr != nil {
			return "", "", eErr
		}
		textBody = b.String()
	}
	if rawHTML, ok, rErr := r.readLocalized(name, locale, ".html"); rErr != nil {
		return "", "", rErr
	} else if ok {
		tpl, pErr := template.New(name + ".html").Option("missingkey=error").Parse(string(rawHTML))
		if pErr != nil {
			return "", "", pErr
		}
		var b bytes.Buffer
		if eErr := tpl.Execute(&b, data); eErr != nil {
			return "", "", eErr
		}
		htmlBody = b.String()
	}
	if textBody == "" && htmlBody == "" {
		return "", "", fs.ErrNotExist
	}
	_ = parse.Tree{}
	return textBody, htmlBody, nil
}
