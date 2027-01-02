package mail_test

import (
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	mmail "github.com/pangolin-framework/pangolin/modules/mail"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
)

func BenchmarkMailServiceSend(b *testing.B) {
	svc, err := mmail.NewService(mmail.Config{
		Store:        mmail.NewMemoryStore(),
		StaticMailer: pmail.NewNullMailer(),
		Clock:        clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)),
	})
	if err != nil {
		b.Fatal(err)
	}
	ctx := bindCtx("t1", "bench")
	msg := pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Bench", TextBody: "body"}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := svc.Send(ctx, msg); err != nil {
			b.Fatal(err)
		}
	}
}
