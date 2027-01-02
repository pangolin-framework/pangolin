package gomail_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/platform/mail/gomail"
)

func TestUC_MAIL_01_GoMailSMTPContract(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC))

	t.Run("happy-utf8-multipart-attachments-and-inline-cid-roundtrip", func(t *testing.T) {
		srv := newFakeSMTP(t, "", false)
		m, err := gomail.New(pmail.TransportOptions{
			Host: "127.0.0.1", Port: srv.port(), Security: pmail.SecurityNone, Auth: pmail.AuthNone, Clock: clk,
		})
		if err != nil {
			t.Fatal(err)
		}
		err = m.Send(ctx, pmail.Message{
			From:              "noreply@example.com",
			FromName:          "panGOlin 通知",
			To:                []string{"alice@example.com"},
			Subject:           "歡迎加入 panGOlin",
			TextBody:          "Hello Alice",
			HTMLBody:          `<p>Hello <img src="cid:banner"></p>`,
			Attachments:       []pmail.Attachment{{Filename: "guide.txt", ContentType: "text/plain", Data: []byte("guide")}},
			InlineAttachments: []pmail.InlineAttachment{{ContentID: "banner", Filename: "banner.png", ContentType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}},
		})
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		got, ok := srv.last()
		if !ok || !strings.Contains(got.data, "guide.txt") || !strings.Contains(got.data, "banner") || !strings.Contains(got.data, "multipart/alternative") {
			t.Fatalf("unexpected captured message: ok=%v data=%s", ok, got.data)
		}
	})

	t.Run("negative-starttls-downgrade-and-insecure-auth-fail-closed", func(t *testing.T) {
		// Server offers no STARTTLS; SecuritySTARTTLS MUST fail closed.
		srv := newFakeSMTP(t, "", false)
		m, err := gomail.New(pmail.TransportOptions{
			Host: "127.0.0.1", Port: srv.port(), Security: pmail.SecuritySTARTTLS, Auth: pmail.AuthNone, Timeout: 2 * time.Second, Clock: clk,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Send(ctx, pmail.Message{
			From: "a@example.com", To: []string{"b@example.com"}, Subject: "TLS check", TextBody: "body",
		}); !errors.Is(err, pmail.ErrSendFailed) {
			t.Fatalf("expected ErrSendFailed when STARTTLS unavailable, got %v", err)
		}
		// Plaintext auth rejected at construction unless AllowInsecureAuth.
		if _, err := gomail.New(pmail.TransportOptions{
			Host: "127.0.0.1", Port: srv.port(), Security: pmail.SecurityNone,
			Auth: pmail.AuthPlain, Username: "u", Password: "p",
		}); !errors.Is(err, pmail.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for plaintext auth, got %v", err)
		}
	})

	t.Run("boundary-header-spoofing-oversized-attachments-and-module-di", func(t *testing.T) {
		srv := newFakeSMTP(t, "", false)
		m, err := gomail.New(pmail.TransportOptions{
			Host: "127.0.0.1", Port: srv.port(), Security: pmail.SecurityNone, Auth: pmail.AuthNone,
			MaxAttachmentBytes: 16, Clock: clk,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Send(ctx, pmail.Message{
			From: "a@example.com", To: []string{"b@example.com"}, Subject: "Too big", TextBody: "body",
			Attachments: []pmail.Attachment{{Filename: "big.bin", Data: make([]byte, 32)}},
		}); !errors.Is(err, pmail.ErrTooLarge) {
			t.Fatalf("expected ErrTooLarge, got %v", err)
		}
		if err := m.Send(ctx, pmail.Message{
			From: "a@example.com", To: []string{"b@example.com"}, Subject: "Spoof test", TextBody: "body",
			Headers: map[string]string{"From": "evil@x.com", "X-Safe": "ok"},
		}); err != nil {
			t.Fatal(err)
		}
		got, _ := srv.last()
		if strings.Contains(got.data, "evil@x.com") || !strings.Contains(got.data, "X-Safe: ok") {
			t.Fatalf("header anti-spoofing failed:\n%s", got.data)
		}
		defaults := []config.Source{{Name: "defaults", Values: map[string]string{
			"uow.default_timeout":        "5s",
			"uow.cleanup_timeout":        "2s",
			"uow.hook_timeout":           "1s",
			"uow.max_requires_new_depth": "4",
		}}}
		host, err := runtime.New(runtime.Options{DrainTimeout: 2 * time.Second, CleanupTimeout: 2 * time.Second, Clock: clk}, defaults)
		if err != nil {
			t.Fatal(err)
		}
		consumer := &consumerRoot{}
		opts := pmail.TransportOptions{Host: "127.0.0.1", Port: srv.port(), Security: pmail.SecurityNone}
		if err := runtime.StartRoot(ctx, host, &gomail.Module{Options: &opts}, consumer); err != nil {
			t.Fatal(err)
		}
		if consumer.factory == nil || consumer.mailer == nil {
			t.Fatal("DI resolution failed")
		}
		_ = host.Stop(ctx)
	})
}
