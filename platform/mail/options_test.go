package mail_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/platform/mail"
)

func TestTransportOptionsAndExtendedValidation(t *testing.T) {
	// Default Normalize sets SecuritySTARTTLS, AuthNone (no user), AuthAuto (with user).
	opt := (mail.TransportOptions{Host: " smtp.example.com ", Port: 587}).Normalize()
	if opt.Host != "smtp.example.com" || opt.Security != mail.SecuritySTARTTLS || opt.Auth != mail.AuthNone || opt.Timeout != 15*time.Second || opt.MaxAttachmentBytes != mail.DefaultMaxAttachmentBytes {
		t.Fatalf("unexpected normalized options: %+v", opt)
	}
	optAuth := (mail.TransportOptions{Host: "smtp.example.com", Port: 587, Username: "u", Password: "secret"}).Normalize()
	if optAuth.Auth != mail.AuthAuto {
		t.Fatalf("expected AuthAuto, got %q", optAuth.Auth)
	}
	// Redaction in String and LogValue.
	if strings.Contains(optAuth.String(), "secret") || !strings.Contains(optAuth.String(), "[REDACTED]") {
		t.Fatalf("String leaked password: %s", optAuth.String())
	}
	if strings.Contains(optAuth.LogValue().String(), "secret") || !strings.Contains(optAuth.LogValue().String(), "[REDACTED]") {
		t.Fatalf("LogValue leaked password: %s", optAuth.LogValue().String())
	}
	// Plaintext auth refused unless AllowInsecureAuth.
	plainAuth := mail.TransportOptions{Host: "127.0.0.1", Port: 1025, Security: mail.SecurityNone, Auth: mail.AuthPlain, Username: "u", Password: "p"}
	if err := plainAuth.Validate(); !errors.Is(err, mail.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for insecure auth, got %v", err)
	}
	plainAuth.AllowInsecureAuth = true
	if err := plainAuth.Validate(); err != nil {
		t.Fatalf("expected insecure auth allowed when opted in, got %v", err)
	}
	// Invalid option cases.
	badOpts := []mail.TransportOptions{
		{Host: "", Port: 587},
		{Host: "bad host", Port: 587},
		{Host: "smtp.example.com", Port: 0},
		{Host: "smtp.example.com", Port: 65536},
		{Host: "smtp.example.com", Port: 587, Security: "sslv3"},
		{Host: "smtp.example.com", Port: 587, Auth: "kerberos"},
		{Host: "smtp.example.com", Port: 587, Auth: mail.AuthPlain},
		{Host: "smtp.example.com", Port: 587, Timeout: -time.Second},
		{Host: "smtp.example.com", Port: 587, MaxAttachmentBytes: -1},
	}
	for i, bo := range badOpts {
		if err := bo.Validate(); !errors.Is(err, mail.ErrInvalid) {
			t.Fatalf("badOpts[%d]: got %v, want ErrInvalid", i, err)
		}
	}
	for i, bo := range []mail.TransportOptions{
		{Host: "a\r\nb", Port: 587},
		{Host: "a", Port: 587, HELO: "h\n"},
		{Host: "a", Port: 587, Username: "u\x00"},
	} {
		if err := bo.Validate(); !errors.Is(err, mail.ErrHeaderInjection) {
			t.Fatalf("crlf opts[%d]: got %v, want ErrHeaderInjection", i, err)
		}
	}

	// Extended Message validation: FromName, Priority, InlineAttachments.
	base := mail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Hi", TextBody: "body"}
	if err := mail.Validate(mail.Message{From: base.From, FromName: "Bad\r\nName", To: base.To, Subject: base.Subject, TextBody: base.TextBody}, 1024); !errors.Is(err, mail.ErrHeaderInjection) {
		t.Fatalf("FromName CRLF: got %v", err)
	}
	if err := mail.Validate(mail.Message{From: base.From, To: base.To, Subject: base.Subject, TextBody: base.TextBody, Priority: "urgent"}, 1024); !errors.Is(err, mail.ErrInvalid) {
		t.Fatalf("Priority invalid: got %v", err)
	}
	if err := mail.Validate(mail.Message{From: base.From, To: base.To, Subject: base.Subject, TextBody: base.TextBody, InlineAttachments: []mail.InlineAttachment{{ContentID: "cid\r", Filename: "a.png", Data: []byte("1")}}}, 1024); !errors.Is(err, mail.ErrHeaderInjection) {
		t.Fatalf("Inline CID CRLF: got %v", err)
	}
	if err := mail.Validate(mail.Message{From: base.From, To: base.To, Subject: base.Subject, TextBody: base.TextBody, InlineAttachments: []mail.InlineAttachment{
		{ContentID: "logo", Filename: "a.png", Data: []byte("1")},
		{ContentID: "logo", Filename: "b.png", Data: []byte("2")},
	}}, 1024); !errors.Is(err, mail.ErrInvalid) {
		t.Fatalf("duplicate CID: got %v", err)
	}
	if err := mail.Validate(mail.Message{From: base.From, To: base.To, Subject: base.Subject, TextBody: base.TextBody, InlineAttachments: []mail.InlineAttachment{
		{ContentID: "logo", Filename: "a.png", Data: make([]byte, 20)},
	}}, 10); !errors.Is(err, mail.ErrTooLarge) {
		t.Fatalf("inline too large: got %v", err)
	}

	// MemoryMailer deep clones and Reset.
	mm := mail.NewMemoryMailer()
	hdr := map[string]string{"X-Test": "v1"}
	attData := []byte("hello")
	inData := []byte("img")
	msg := mail.Message{
		From: "a@example.com", FromName: "Sender", To: []string{"b@example.com"},
		Subject: "Clone", TextBody: "txt", Priority: mail.PriorityHigh, Headers: hdr,
		Attachments:       []mail.Attachment{{Filename: "a.txt", Data: attData}},
		InlineAttachments: []mail.InlineAttachment{{ContentID: "logo", Filename: "l.png", Data: inData}},
	}
	if err := mm.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	hdr["X-Test"] = "mutated"
	attData[0] = 'X'
	inData[0] = 'Y'
	got := mm.Sent()
	if len(got) != 1 || got[0].Headers["X-Test"] != "v1" || string(got[0].Attachments[0].Data) != "hello" || string(got[0].InlineAttachments[0].Data) != "img" {
		t.Fatalf("MemoryMailer did not deep-clone message: %+v", got)
	}
	mm.Reset()
	if len(mm.Sent()) != 0 {
		t.Fatalf("Reset left %d messages", len(mm.Sent()))
	}

	// NullMailer behavior.
	nm := mail.NewNullMailer()
	if err := nm.Send(nil, base); !errors.Is(err, mail.ErrInvalid) {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := nm.Send(cctx, base); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var nilNM *mail.NullMailer
	if err := nilNM.Send(context.Background(), base); !errors.Is(err, mail.ErrInvalid) {
		t.Fatal(err)
	}
	if err := nm.Send(context.Background(), base); err != nil {
		t.Fatal(err)
	}
}
