package gomail_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/platform/mail/gomail"
)

type capturedMail struct {
	ehlo     string
	authLine string
	mailFrom string
	rcptTo   []string
	data     string
}

type fakeSMTP struct {
	ln       net.Listener
	mu       sync.Mutex
	messages []capturedMail
	startTLS bool
	authCap  string
	done     chan struct{}
}

func newFakeSMTP(t *testing.T, authCap string, startTLS bool) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeSMTP{
		ln:       ln,
		authCap:  authCap,
		startTLS: startTLS,
		done:     make(chan struct{}),
	}
	t.Cleanup(func() {
		_ = ln.Close()
		<-s.done
	})
	go s.serve()
	return s
}

func (s *fakeSMTP) port() int {
	return s.ln.Addr().(*net.TCPAddr).Port
}

func (s *fakeSMTP) last() (capturedMail, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) == 0 {
		return capturedMail{}, false
	}
	return s.messages[len(s.messages)-1], true
}

func (s *fakeSMTP) serve() {
	defer close(s.done)
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.handle(conn)
	}
}

func (s *fakeSMTP) handle(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	say := func(line string) {
		_, _ = fmt.Fprintf(w, "%s\r\n", line)
		_ = w.Flush()
	}
	say("220 fake.local ESMTP ready")
	var cur capturedMail
	inData := false
	var dataBuf strings.Builder
	awaitingLogin := 0
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if awaitingLogin == 1 {
			cur.authLine += " user=" + trimmed
			awaitingLogin = 2
			say("334 UGFzc3dvcmQ6")
			continue
		}
		if awaitingLogin == 2 {
			cur.authLine += " pass=" + trimmed
			awaitingLogin = 0
			say("235 Authentication successful")
			continue
		}
		if inData {
			if trimmed == "." {
				inData = false
				cur.data = dataBuf.String()
				dataBuf.Reset()
				s.mu.Lock()
				s.messages = append(s.messages, cur)
				s.mu.Unlock()
				cur = capturedMail{ehlo: cur.ehlo, authLine: cur.authLine}
				say("250 OK queued")
				continue
			}
			dataBuf.WriteString(trimmed + "\r\n")
			continue
		}
		upper := strings.ToUpper(trimmed)
		switch {
		case strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO"):
			cur.ehlo = trimmed
			say("250-fake.local")
			say("250-8BITMIME")
			if s.startTLS {
				say("250-STARTTLS")
			}
			if s.authCap != "" {
				say("250-AUTH " + s.authCap)
			}
			say("250 OK")
		case strings.HasPrefix(upper, "AUTH LOGIN"):
			cur.authLine = trimmed
			awaitingLogin = 1
			say("334 VXNlcm5hbWU6")
		case strings.HasPrefix(upper, "AUTH"):
			cur.authLine = trimmed
			say("235 Authentication successful")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			cur.mailFrom = trimmed
			say("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			cur.rcptTo = append(cur.rcptTo, trimmed)
			say("250 OK")
		case upper == "RSET":
			say("250 OK")
		case upper == "NOOP":
			say("250 OK")
		case upper == "DATA":
			inData = true
			say("354 End data with <CR><LF>.<CR><LF>")
		case upper == "QUIT":
			say("221 Bye")
			return
		default:
			say("250 OK")
		}
	}
}

func TestGoMailSendModesAuthAndEdgeCases(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 26, 8, 30, 0, 0, time.UTC))

	// Plain relay with AUTH PLAIN (AllowInsecureAuth opted in).
	srv := newFakeSMTP(t, "PLAIN LOGIN", false)
	m, err := gomail.New(pmail.TransportOptions{
		Host:              "127.0.0.1",
		Port:              srv.port(),
		Security:          pmail.SecurityNone,
		Auth:              pmail.AuthPlain,
		Username:          "alice",
		Password:          "s3cr3t",
		AllowInsecureAuth: true,
		HELO:              "pangolin.test",
		Timeout:           3 * time.Second,
		Clock:             clk,
	})
	if err != nil {
		t.Fatalf("gomail.New: %v", err)
	}
	err = m.Send(ctx, pmail.Message{
		From:     "sender@example.com",
		FromName: "panGOlin 郵件",
		To:       []string{"to@example.com"},
		CC:       []string{"cc@example.com"},
		BCC:      []string{"bcc@example.com"},
		ReplyTo:  "reply@example.com",
		Subject:  "測試主旨 UTF-8",
		TextBody: "Plain text body",
		HTMLBody: "<p>HTML body <img src=\"cid:logo\"></p>",
		Priority: pmail.PriorityHigh,
		Headers: map[string]string{
			"X-Trace": "trace-123",
			"From":    "spoof@evil.com",
			"Date":    "Thu, 01 Jan 1970 00:00:00 +0000",
		},
		Attachments:       []pmail.Attachment{{Filename: "note.txt", ContentType: "text/plain", Data: []byte("hello")}},
		InlineAttachments: []pmail.InlineAttachment{{ContentID: "logo", Filename: "logo.png", Data: []byte{0x89, 'P', 'N', 'G'}}},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	got, ok := srv.last()
	if !ok {
		t.Fatal("expected captured SMTP message")
	}
	if !strings.Contains(got.ehlo, "pangolin.test") {
		t.Fatalf("expected HELO pangolin.test, got %q", got.ehlo)
	}
	if !strings.HasPrefix(got.authLine, "AUTH PLAIN") {
		t.Fatalf("expected AUTH PLAIN, got %q", got.authLine)
	}
	if len(got.rcptTo) != 3 {
		t.Fatalf("expected 3 envelope recipients (to+cc+bcc), got %v", got.rcptTo)
	}
	for _, want := range []string{"x-trace: trace-123", "sat, 26 dec 2026 08:30:00 +0000", "content-id:", "logo", "note.txt", "importance: high", "multipart/alternative"} {
		if !strings.Contains(strings.ToLower(got.data), want) {
			t.Fatalf("missing %q in SMTP DATA:\n%s", want, got.data)
		}
	}
	if strings.Contains(got.data, "spoof@evil.com") || strings.Contains(got.data, "1970") {
		t.Fatalf("reserved header spoof leaked into DATA:\n%s", got.data)
	}

	// HTML-only + PriorityLow + AUTH LOGIN.
	srvLogin := newFakeSMTP(t, "LOGIN", false)
	mLogin, err := gomail.New(pmail.TransportOptions{
		Host: "127.0.0.1", Port: srvLogin.port(), Security: pmail.SecurityNone,
		Auth: pmail.AuthLogin, Username: "bob", Password: "pw", AllowInsecureAuth: true, Clock: clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mLogin.Send(ctx, pmail.Message{
		From: "a@example.com", To: []string{"b@example.com"}, Subject: "HTML only",
		HTMLBody: "<p>only html</p>", Priority: pmail.PriorityLow,
	}); err != nil {
		t.Fatal(err)
	}
	gotL, _ := srvLogin.last()
	if !strings.HasPrefix(gotL.authLine, "AUTH LOGIN") || !strings.Contains(gotL.data, "Importance: low") {
		t.Fatalf("unexpected login/low msg: auth=%q data=%s", gotL.authLine, gotL.data)
	}

	// Text-only without auth + Factory constructors.
	srvPlain := newFakeSMTP(t, "", false)
	f := gomail.NewFactory()
	mPlain, err := f.NewMailer(pmail.TransportOptions{
		Host: "127.0.0.1", Port: srvPlain.port(), Security: pmail.SecurityNone, Auth: pmail.AuthNone, Clock: clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mPlain.Send(ctx, pmail.Message{
		From: "a@example.com", To: []string{"b@example.com"}, Subject: "Text only", TextBody: "hi",
	}); err != nil {
		t.Fatal(err)
	}

	// Validate auth constructors for remaining AuthType options.
	for _, at := range []pmail.AuthType{pmail.AuthAuto, pmail.AuthCRAMMD5, pmail.AuthSCRAMSHA1, pmail.AuthSCRAMSHA256, pmail.AuthXOAUTH2} {
		if _, err := gomail.New(pmail.TransportOptions{
			Host: "smtp.example.com", Port: 587, Security: pmail.SecuritySTARTTLS,
			Auth: at, Username: "u", Password: "p",
		}); err != nil {
			t.Fatalf("auth %q constructor failed: %v", at, err)
		}
	}
	for _, at := range []pmail.AuthType{pmail.AuthPlain, pmail.AuthLogin} {
		if _, err := gomail.New(pmail.TransportOptions{
			Host: "smtp.example.com", Port: 587, Security: pmail.SecuritySTARTTLS,
			Auth: at, Username: "u", Password: "p",
		}); err != nil {
			t.Fatalf("STARTTLS auth %q constructor failed: %v", at, err)
		}
	}
	if _, err := gomail.New(pmail.TransportOptions{
		Host: "smtp.example.com", Port: 465, Security: pmail.SecurityImplicitTLS, Auth: pmail.AuthNone,
	}); err != nil {
		t.Fatalf("implicit TLS constructor failed: %v", err)
	}

	// Invalid addresses, attachment default content type, inline default content type, and dial failure.
	if err := mPlain.Send(ctx, pmail.Message{
		From: "a@example.com", To: []string{"b@example.com"}, Subject: "Defaults",
		TextBody:          "body",
		Attachments:       []pmail.Attachment{{Filename: "raw.bin", Data: []byte{1, 2, 3}}},
		InlineAttachments: []pmail.InlineAttachment{{ContentID: "cid-def", Filename: "img.bin", Data: []byte{4, 5, 6}}},
	}); err != nil {
		t.Fatalf("default content types send failed: %v", err)
	}
	// Dial failure wraps ErrSendFailed.
	dead, err := gomail.New(pmail.TransportOptions{
		Host: "127.0.0.1", Port: 1, Security: pmail.SecurityNone, Auth: pmail.AuthNone,
		Timeout: 200 * time.Millisecond, Clock: clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := dead.Send(ctx, pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Dead", TextBody: "b"}); !errors.Is(err, pmail.ErrSendFailed) {
		t.Fatalf("expected ErrSendFailed on dead port, got %v", err)
	}
	// Nil/cancelled/invalid guards.
	var nilF *gomail.Factory
	if _, err := nilF.NewMailer(pmail.TransportOptions{Host: "a", Port: 25, Security: pmail.SecurityNone}); err == nil {
		t.Fatal("expected error for nil factory")
	}
	var nilM *gomail.Mailer
	if err := nilM.Send(ctx, pmail.Message{}); !errors.Is(err, pmail.ErrInvalid) {
		t.Fatal(err)
	}
	if err := m.Send(nil, pmail.Message{}); !errors.Is(err, pmail.ErrInvalid) {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := m.Send(cctx, pmail.Message{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := m.Send(ctx, pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "s\r\nX: y", TextBody: "b"}); !errors.Is(err, pmail.ErrHeaderInjection) {
		t.Fatal(err)
	}
	if _, err := gomail.New(pmail.TransportOptions{Host: "", Port: 587}); !errors.Is(err, pmail.ErrInvalid) {
		t.Fatal(err)
	}
}

type consumerRoot struct {
	module.Base
	factory pmail.TransportFactory
	mailer  pmail.Mailer
}

func (c *consumerRoot) DependsOn() []module.Ref {
	return []module.Ref{module.Of[gomail.Module]()}
}

func (c *consumerRoot) Start(ctx context.Context, r module.Runtime) error {
	var err error
	c.factory, err = module.Resolve[pmail.TransportFactory](ctx, r.Services())
	if err != nil {
		return err
	}
	c.mailer, err = module.Resolve[pmail.Mailer](ctx, r.Services())
	return err
}

func TestModuleRootDI(t *testing.T) {
	defaults := []config.Source{{Name: "defaults", Values: map[string]string{
		"uow.default_timeout":        "5s",
		"uow.cleanup_timeout":        "2s",
		"uow.hook_timeout":           "1s",
		"uow.max_requires_new_depth": "4",
	}}}
	host, err := runtime.New(runtime.Options{
		DrainTimeout:   2 * time.Second,
		CleanupTimeout: 2 * time.Second,
		Clock:          clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)),
	}, defaults)
	if err != nil {
		t.Fatal(err)
	}
	opts := pmail.TransportOptions{
		Host: "smtp.example.com", Port: 587, Security: pmail.SecuritySTARTTLS, Auth: pmail.AuthNone,
	}
	mod := &gomail.Module{Options: &opts}
	if mod.ModuleMetadata().Name != "platform/mail/gomail" {
		t.Fatalf("unexpected module metadata: %+v", mod.ModuleMetadata())
	}
	consumer := &consumerRoot{}
	// Validate Module with nil Options (exports TransportFactory only).
	if err := runtime.StartRoot(context.Background(), host, mod, consumer); err != nil {
		t.Fatalf("StartRoot: %v", err)
	}
	if consumer.factory == nil || consumer.mailer == nil {
		t.Fatal("expected TransportFactory and Mailer resolved from Root DI")
	}
	_ = host.Stop(context.Background())

	host2, err := runtime.New(runtime.Options{
		DrainTimeout:   2 * time.Second,
		CleanupTimeout: 2 * time.Second,
		Clock:          clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)),
	}, defaults)
	if err != nil {
		t.Fatal(err)
	}
	modNoOpts := &gomail.Module{}
	if err := runtime.StartRoot(context.Background(), host2, modNoOpts); err != nil {
		t.Fatalf("StartRoot without options: %v", err)
	}
	_ = host2.Stop(context.Background())
}
