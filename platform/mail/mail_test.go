package mail_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pangolin-framework/pangolin/platform/mail"
)

func TestMemoryMailerValidationCRLFAndMIME(t *testing.T) {
	mm := mail.NewMemoryMailer()
	ctx := context.Background()

	// CRLF injection rejected across headers, subject, addresses, filenames.
	bad := []mail.Message{
		{From: "a@example.com\r\nBcc: evil@x.com", To: []string{"b@example.com"}, Subject: "hi", TextBody: "body"},
		{From: "a@example.com", To: []string{"b@example.com"}, Subject: "hi\r\nevil", TextBody: "body"},
		{From: "a@example.com", To: []string{"b@example.com"}, Subject: "hi", TextBody: "body", Headers: map[string]string{"X-A": "ok\nInject: 1"}},
		{From: "a@example.com", To: []string{"b@example.com"}, Subject: "hi", TextBody: "body", Attachments: []mail.Attachment{{Filename: "a\rb.txt", Data: []byte("x")}}},
	}
	for i, msg := range bad {
		if err := mm.Send(ctx, msg); !errors.Is(err, mail.ErrHeaderInjection) {
			t.Fatalf("case %d: got %v, want ErrHeaderInjection", i, err)
		}
	}
	// Oversized attachment rejected.
	if _, _, err := mail.BuildMIME(mail.Message{
		From: "a@example.com", To: []string{"b@example.com"}, Subject: "hi", TextBody: "body",
		Attachments: []mail.Attachment{{Filename: "big.bin", Data: make([]byte, 100)}},
	}, 50); !errors.Is(err, mail.ErrTooLarge) {
		t.Fatalf("oversized attachment = %v, want ErrTooLarge", err)
	}
	// Multipart mixed + alternative encodes cleanly.
	raw, rcpts, err := mail.BuildMIME(mail.Message{
		From: "sender@example.com", To: []string{"to@example.com"}, BCC: []string{"bcc@example.com"},
		Subject: "Hello", TextBody: "plain", HTMLBody: "<p>hi</p>",
		Attachments: []mail.Attachment{{Filename: "doc.txt", ContentType: "text/plain", Data: []byte("hello")}},
	}, 1024)
	if err != nil || len(rcpts) != 2 || !strings.Contains(string(raw), "multipart/mixed") {
		t.Fatalf("BuildMIME failed: rcpts=%v err=%v", rcpts, err)
	}
	// MemoryMailer records valid message.
	if err := mm.Send(ctx, mail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Welcome", TextBody: "hi"}); err != nil {
		t.Fatal(err)
	}
	if len(mm.Sent()) != 1 || mm.Sent()[0].Subject != "Welcome" {
		t.Fatalf("Sent = %+v", mm.Sent())
	}
}

func TestRendererLocalizationAndHTMLAutoEscape(t *testing.T) {
	r := &mail.Renderer{
		FS: fstest.MapFS{
			"welcome.txt":          &fstest.MapFile{Data: []byte("Hello {{.Name}}")},
			"welcome.zh-Hant.html": &fstest.MapFile{Data: []byte("<p>你好 {{.Name}}</p>")},
			"welcome.html":         &fstest.MapFile{Data: []byte("<p>Hi {{.Name}}</p>")},
		},
	}
	txt, html, err := r.Render("welcome", "zh-Hant", map[string]string{"Name": "<script>x</script>"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(txt, "<script>x</script>") || strings.Contains(html, "<script>") || !strings.Contains(html, "你好") {
		t.Fatalf("unexpected render output: txt=%q html=%q", txt, html)
	}
}
