package mail_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/platform/mail"
)

func startFakeSMTP(t *testing.T) (addr string, gotData func() string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var captured strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		w := bufio.NewWriter(conn)
		r := bufio.NewReader(conn)
		say := func(s string) { _, _ = fmt.Fprintf(w, "%s\r\n", s); _ = w.Flush() }
		say("220 fake.local ESMTP ready")
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			trimmed := strings.TrimRight(line, "\r\n")
			if inData {
				if trimmed == "." {
					inData = false
					say("250 OK queued")
					continue
				}
				captured.WriteString(trimmed + "\n")
				continue
			}
			upper := strings.ToUpper(trimmed)
			switch {
			case strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO"):
				say("250-fake.local")
				say("250 AUTH PLAIN")
			case strings.HasPrefix(upper, "AUTH"):
				say("235 Authentication successful")
			case strings.HasPrefix(upper, "MAIL FROM") || strings.HasPrefix(upper, "RCPT TO"):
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
	}()
	return ln.Addr().String(), func() string {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		return captured.String()
	}
}

func TestSMTPMailerAndEdgeBranches(t *testing.T) {
	ctx := context.Background()
	if _, err := mail.NewSMTPMailer(mail.SMTPConfig{}); !errors.Is(err, mail.ErrInvalid) {
		t.Fatal(err)
	}
	addr, gotData := startFakeSMTP(t)
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	sm, err := mail.NewSMTPMailer(mail.SMTPConfig{
		Addr:     addr,
		Username: "u",
		Password: "p",
		Clock:    clk,
		Timeout:  3 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = sm.Send(ctx, mail.Message{
		From:    "sender@example.com",
		To:      []string{"to@example.com"},
		CC:      []string{"cc@example.com"},
		ReplyTo: "reply@example.com",
		Subject: "Loopback",
		Headers: map[string]string{"X-Custom": "1", "From": "spoof@evil.com"},
		TextBody: "plain body",
		HTMLBody: "<p>html body</p>",
	})
	if err != nil {
		t.Fatalf("SMTP Send: %v", err)
	}
	body := gotData()
	if !strings.Contains(body, "multipart/alternative") || !strings.Contains(body, "X-Custom: 1") || strings.Contains(body, "spoof@evil.com") {
		t.Fatalf("unexpected SMTP DATA:\n%s", body)
	}

	// RequireSTARTTLS against server without STARTTLS fails closed.
	addr2, _ := startFakeSMTP(t)
	smTLS, _ := mail.NewSMTPMailer(mail.SMTPConfig{Addr: addr2, RequireSTARTTLS: true, Timeout: 2 * time.Second})
	if err := smTLS.Send(ctx, mail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "s", TextBody: "b"}); !errors.Is(err, mail.ErrInvalid) {
		t.Fatalf("RequireSTARTTLS = %v, want ErrInvalid", err)
	}
	// Bad addr / nil ctx / empty recipients / empty body / empty subject / bad header key.
	if err := smTLS.Send(nil, mail.Message{}); !errors.Is(err, mail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := mail.BuildMIME(mail.Message{From: "a@example.com", Subject: "s", TextBody: "b"}, 100); !errors.Is(err, mail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := mail.BuildMIME(mail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: " ", TextBody: "b"}, 100); !errors.Is(err, mail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := mail.BuildMIME(mail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "s"}, 100); !errors.Is(err, mail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := mail.BuildMIME(mail.Message{From: "not-an-email", To: []string{"b@example.com"}, Subject: "s", TextBody: "b"}, 100); !errors.Is(err, mail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := mail.BuildMIME(mail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "s", TextBody: "b", Headers: map[string]string{"": "v"}}, 100); !errors.Is(err, mail.ErrHeaderInjection) {
		t.Fatal(err)
	}

	// Renderer edge cases: missing template, nil receiver, bad template syntax, execute missingkey error.
	var nilR *mail.Renderer
	if _, _, err := nilR.Render("x", "en", nil); !errors.Is(err, mail.ErrInvalid) {
		t.Fatal(err)
	}
	r := &mail.Renderer{FS: fstest.MapFS{
		"bad.txt":     &fstest.MapFile{Data: []byte("{{.Unclosed")},
		"bad.html":    &fstest.MapFile{Data: []byte("{{.Unclosed")},
		"key.txt":     &fstest.MapFile{Data: []byte("hi {{.Missing}}")},
		"key.html":    &fstest.MapFile{Data: []byte("<p>{{.Missing}}</p>")},
	}}
	if _, _, err := r.Render("missing", "en", nil); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if _, _, err := r.Render("bad", "en-US", nil); err == nil {
		t.Fatal("expected txt parse error")
	}
	if _, _, err := (&mail.Renderer{FS: fstest.MapFS{"only.html": &fstest.MapFile{Data: []byte("{{.Bad")}}}).Render("only", "en", nil); err == nil {
		t.Fatal("expected html parse error")
	}
	if _, _, err := r.Render("key", "en", map[string]string{}); err == nil {
		t.Fatal("expected missingkey error")
	}
	// ImplicitTLS dial error, invalid host:port, and explicit context deadline branch.
	smImp, _ := mail.NewSMTPMailer(mail.SMTPConfig{Addr: "127.0.0.1:1", ImplicitTLS: true, Timeout: 200 * time.Millisecond})
	dlCtx, dlCancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer dlCancel()
	if err := smImp.Send(dlCtx, mail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "s", TextBody: "b"}); err == nil {
		t.Fatal("expected dial error")
	}
	smBadAddr, _ := mail.NewSMTPMailer(mail.SMTPConfig{Addr: "missing-port"})
	if err := smBadAddr.Send(ctx, mail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "s", TextBody: "b"}); !errors.Is(err, mail.ErrInvalid) {
		t.Fatalf("bad addr = %v", err)
	}
	// Attachment without explicit ContentType defaults to application/octet-stream.
	if raw, _, err := mail.BuildMIME(mail.Message{
		From: "a@example.com", To: []string{"b@example.com"}, Subject: "s",
		TextBody: "t", HTMLBody: "<p>h</p>",
		Attachments: []mail.Attachment{{Filename: `f"1.bin`, Data: []byte("abc")}},
	}, 1024); err != nil || !strings.Contains(string(raw), "application/octet-stream") {
		t.Fatalf("default attachment ct failed: %v", err)
	}
	// Alternative-only HTML message without attachments.
	if raw, _, err := mail.BuildMIME(mail.Message{
		From: "a@example.com", To: []string{"b@example.com"}, Subject: "s",
		TextBody: "t", HTMLBody: "<p>h</p>",
	}, 1024); err != nil || !strings.Contains(string(raw), "multipart/alternative") {
		t.Fatalf("alternative-only failed: %v", err)
	}
	// Bad recipient/reply-to validation branches.
	if err := mail.Validate(mail.Message{From: "a@example.com", To: []string{"bad"}, Subject: "s", TextBody: "b"}, 100); !errors.Is(err, mail.ErrInvalid) {
		t.Fatal(err)
	}
	if err := mail.Validate(mail.Message{From: "a@example.com", To: []string{"b@example.com"}, ReplyTo: "bad", Subject: "s", TextBody: "b"}, 100); !errors.Is(err, mail.ErrInvalid) {
		t.Fatal(err)
	}
	// SMTP server returning non-220 banner exercises smtp.NewClient error path.
	badLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		defer func() { _ = badLn.Close() }()
		if c, e := badLn.Accept(); e == nil {
			_, _ = c.Write([]byte("421 unavailable\r\n"))
			_ = c.Close()
		}
	}()
	smBadSrv, _ := mail.NewSMTPMailer(mail.SMTPConfig{Addr: badLn.Addr().String(), Timeout: time.Second})
	if err := smBadSrv.Send(ctx, mail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "s", TextBody: "b"}); err == nil {
		t.Fatal("expected SMTP 421 error")
	}
	// MemoryMailer nil/cancelled context.
	mm := mail.NewMemoryMailer()
	if err := mm.Send(nil, mail.Message{}); !errors.Is(err, mail.ErrInvalid) {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := mm.Send(cctx, mail.Message{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
