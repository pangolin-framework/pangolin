// Package gomail implements platform/mail.Mailer and
// platform/mail.TransportFactory backed exclusively by github.com/wneessen/go-mail
// (panGOlin's Go MailKit equivalent). Zero third-party types leak across the
// exported package boundary.
package gomail

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/mail"
	"strings"

	wg "github.com/wneessen/go-mail"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
)

var reservedHeaders = map[string]struct{}{
	"from":                      {},
	"to":                        {},
	"cc":                        {},
	"bcc":                       {},
	"reply-to":                  {},
	"subject":                   {},
	"mime-version":              {},
	"content-type":              {},
	"content-transfer-encoding": {},
	"date":                      {},
	"message-id":                {},
}

// Mailer delivers platform/mail.Message values over SMTP via wneessen/go-mail.
type Mailer struct {
	client             *wg.Client
	timeout            pmail.TransportOptions
	maxAttachmentBytes int64
	clock              clock.Clock
}

// New validates opts and constructs a Mailer backed by wneessen/go-mail.
func New(opts pmail.TransportOptions) (*Mailer, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	n := opts.Normalize()
	tlsCfg := n.TLSConfig
	if tlsCfg == nil {
		tlsCfg = &tls.Config{
			ServerName: n.Host,
			MinVersion: tls.VersionTLS12,
		}
	}

	clientOpts := []wg.Option{
		wg.WithPort(n.Port),
		wg.WithTimeout(n.Timeout),
	}
	switch n.Security {
	case pmail.SecurityImplicitTLS:
		clientOpts = append(clientOpts, wg.WithSSLPort(false), wg.WithSSL(), wg.WithTLSConfig(tlsCfg))
	case pmail.SecuritySTARTTLS:
		clientOpts = append(clientOpts, wg.WithTLSPolicy(wg.TLSMandatory), wg.WithTLSConfig(tlsCfg))
	case pmail.SecurityNone:
		clientOpts = append(clientOpts, wg.WithTLSPolicy(wg.NoTLS))
	default:
		return nil, fmt.Errorf("%w: unsupported SMTP security mode %q", pmail.ErrInvalid, n.Security)
	}

	switch n.Auth {
	case pmail.AuthNone:
		// No SMTP AUTH.
	case pmail.AuthAuto:
		clientOpts = append(clientOpts, wg.WithSMTPAuth(wg.SMTPAuthAutoDiscover), wg.WithUsername(n.Username), wg.WithPassword(n.Password))
	case pmail.AuthPlain:
		authMech := wg.SMTPAuthPlain
		if n.Security == pmail.SecurityNone && n.AllowInsecureAuth {
			authMech = wg.SMTPAuthPlainNoEnc
		}
		clientOpts = append(clientOpts, wg.WithSMTPAuth(authMech), wg.WithUsername(n.Username), wg.WithPassword(n.Password))
	case pmail.AuthLogin:
		authMech := wg.SMTPAuthLogin
		if n.Security == pmail.SecurityNone && n.AllowInsecureAuth {
			authMech = wg.SMTPAuthLoginNoEnc
		}
		clientOpts = append(clientOpts, wg.WithSMTPAuth(authMech), wg.WithUsername(n.Username), wg.WithPassword(n.Password))
	case pmail.AuthCRAMMD5:
		clientOpts = append(clientOpts, wg.WithSMTPAuth(wg.SMTPAuthCramMD5), wg.WithUsername(n.Username), wg.WithPassword(n.Password))
	case pmail.AuthSCRAMSHA1:
		clientOpts = append(clientOpts, wg.WithSMTPAuth(wg.SMTPAuthSCRAMSHA1), wg.WithUsername(n.Username), wg.WithPassword(n.Password))
	case pmail.AuthSCRAMSHA256:
		clientOpts = append(clientOpts, wg.WithSMTPAuth(wg.SMTPAuthSCRAMSHA256), wg.WithUsername(n.Username), wg.WithPassword(n.Password))
	case pmail.AuthXOAUTH2:
		clientOpts = append(clientOpts, wg.WithSMTPAuth(wg.SMTPAuthXOAUTH2), wg.WithUsername(n.Username), wg.WithPassword(n.Password))
	default:
		return nil, fmt.Errorf("%w: unsupported SMTP auth type %q", pmail.ErrInvalid, n.Auth)
	}

	if n.HELO != "" {
		clientOpts = append(clientOpts, wg.WithHELO(n.HELO))
	}

	client, err := wg.NewClient(n.Host, clientOpts...)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", pmail.ErrInvalid, err)
	}
	return &Mailer{
		client:             client,
		timeout:            n,
		maxAttachmentBytes: n.MaxAttachmentBytes,
		clock:              clock.Effective(n.Clock),
	}, nil
}

// Send validates and delivers msg using wneessen/go-mail.
func (m *Mailer) Send(ctx context.Context, msg pmail.Message) error {
	if m == nil || m.client == nil || ctx == nil {
		return pmail.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := pmail.Validate(msg, m.maxAttachmentBytes); err != nil {
		return err
	}

	gm := buildMsg(msg, m.clock)

	sendCtx := ctx
	if _, hasDL := ctx.Deadline(); !hasDL {
		var cancel context.CancelFunc
		sendCtx, cancel = context.WithTimeout(ctx, m.timeout.Timeout)
		defer cancel()
	}

	if err := m.client.DialAndSendWithContext(sendCtx, gm); err != nil {
		return fmt.Errorf("%w: %w", pmail.ErrSendFailed, err)
	}
	return nil
}

func parseAddr(raw string) string {
	parsed, _ := mail.ParseAddress(strings.TrimSpace(raw))
	return parsed.Address
}

func buildMsg(msg pmail.Message, clk clock.Clock) *wg.Msg {
	gm := wg.NewMsg()

	fromAddr := parseAddr(msg.From)
	if name := strings.TrimSpace(msg.FromName); name != "" {
		_ = gm.FromFormat(name, fromAddr)
	} else {
		_ = gm.From(fromAddr)
	}
	for _, to := range msg.To {
		_ = gm.AddTo(parseAddr(to))
	}
	for _, cc := range msg.CC {
		_ = gm.AddCc(parseAddr(cc))
	}
	for _, bcc := range msg.BCC {
		_ = gm.AddBcc(parseAddr(bcc))
	}
	if strings.TrimSpace(msg.ReplyTo) != "" {
		_ = gm.ReplyTo(parseAddr(msg.ReplyTo))
	}

	gm.Subject(msg.Subject)
	gm.SetDateWithValue(clock.Effective(clk).Now().UTC())
	gm.SetMessageID()

	switch msg.Priority {
	case pmail.PriorityHigh:
		gm.SetImportance(wg.ImportanceHigh)
	case pmail.PriorityLow:
		gm.SetImportance(wg.ImportanceLow)
	}

	for k, v := range msg.Headers {
		lk := strings.ToLower(strings.TrimSpace(k))
		if _, skip := reservedHeaders[lk]; skip {
			continue
		}
		gm.SetGenHeader(wg.Header(k), v)
	}

	switch {
	case msg.TextBody != "" && msg.HTMLBody != "":
		gm.SetBodyString(wg.TypeTextPlain, msg.TextBody)
		gm.AddAlternativeString(wg.TypeTextHTML, msg.HTMLBody)
	case msg.HTMLBody != "":
		gm.SetBodyString(wg.TypeTextHTML, msg.HTMLBody)
	default:
		gm.SetBodyString(wg.TypeTextPlain, msg.TextBody)
	}

	for _, att := range msg.Attachments {
		ct := strings.TrimSpace(att.ContentType)
		if ct == "" {
			ct = string(wg.TypeAppOctetStream)
		}
		_ = gm.AttachReader(att.Filename, bytes.NewReader(att.Data), wg.WithFileContentType(wg.ContentType(ct)))
	}

	for _, in := range msg.InlineAttachments {
		ct := strings.TrimSpace(in.ContentType)
		if ct == "" {
			ct = string(wg.TypeAppOctetStream)
		}
		_ = gm.EmbedReader(in.Filename, bytes.NewReader(in.Data), wg.WithFileContentID(strings.TrimSpace(in.ContentID)), wg.WithFileContentType(wg.ContentType(ct)))
	}

	return gm
}

// Factory implements platform/mail.TransportFactory using wneessen/go-mail.
type Factory struct{}

// NewFactory returns a Factory that constructs wneessen/go-mail-backed Mailers.
func NewFactory() *Factory { return &Factory{} }

// NewMailer constructs a Mailer from neutral TransportOptions.
func (f *Factory) NewMailer(opts pmail.TransportOptions) (pmail.Mailer, error) {
	if f == nil {
		return nil, errors.New("MAIL_TRANSPORT_UNAVAILABLE: nil gomail.Factory")
	}
	return New(opts)
}
