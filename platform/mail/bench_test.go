package mail_test

import (
	"testing"

	"github.com/pangolin-framework/pangolin/platform/mail"
)

func BenchmarkValidateAndBuildMIME(b *testing.B) {
	msg := mail.Message{
		From:        "sender@example.com",
		FromName:    "panGOlin Mail",
		To:          []string{"alice@example.com", "bob@example.com"},
		Subject:     "Benchmark Notification",
		TextBody:    "Hello from panGOlin.",
		HTMLBody:    "<p>Hello from <strong>panGOlin</strong>.</p>",
		Headers:     map[string]string{"X-App": "pangolin"},
		Attachments: []mail.Attachment{{Filename: "report.txt", ContentType: "text/plain", Data: []byte("report-data")}},
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := mail.BuildMIME(msg, mail.DefaultMaxAttachmentBytes); err != nil {
			b.Fatal(err)
		}
	}
}
