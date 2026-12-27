package notification_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/notification"
	ndb "github.com/pangolin-framework/pangolin/modules/notification/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type spyDispatcher struct{ events []string }

func (d *spyDispatcher) Enqueue(_ context.Context, channel string, msg notification.Message, deliveryID string) error {
	d.events = append(d.events, channel+":"+msg.Category+":"+deliveryID)
	return nil
}

func TestUC_NOTI_01_MailSanitizationTemplateAndPreferenceRouting(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.NotificationMigration(env.Engine),
		)
		clk := clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
		store, err := ndb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		disp := &spyDispatcher{}
		svc, err := notification.NewService(store,
			notification.WithClock(clk),
			notification.WithExternalDispatcher(disp),
			notification.WithCategories(
				notification.CategoryDefinition{Name: "marketing", Mandatory: false, DefaultChannels: []string{notification.ChannelInApp, notification.ChannelEmail}},
				notification.CategoryDefinition{Name: "security.alert", Mandatory: true, DefaultChannels: []string{notification.ChannelInApp, notification.ChannelEmail, notification.ChannelWebhookIM}},
			),
		)
		if err != nil {
			t.Fatal(err)
		}
		mgr := env.NewUOW()
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
		}
		sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
		alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

		t.Run("negative-crlf-header-injection-rejected", func(t *testing.T) {
			cases := []mail.Message{
				{From: "ops@example.com", To: []string{"u@example.com"}, Subject: "ok\r\nBcc: evil@example.com", TextBody: "hi"},
				{From: "ops@example.com\r\nX: y", To: []string{"u@example.com"}, Subject: "hi", TextBody: "hi"},
				{From: "ops@example.com", To: []string{"u@example.com"}, Subject: "hi", Headers: map[string]string{"X-Bad": "a\nb"}, TextBody: "hi"},
			}
			for _, msg := range cases {
				if err := mail.Validate(msg, 0); !errors.Is(err, mail.ErrHeaderInjection) {
					t.Fatalf("expected ErrHeaderInjection for %+v, got %v", msg, err)
				}
			}
		})

		t.Run("happy-template-escaping-and-memory-mailer", func(t *testing.T) {
			tplFS := fstest.MapFS{
				"alert.zh-Hant.txt":  &fstest.MapFile{Data: []byte("Hi {{.Name}}")},
				"alert.zh-Hant.html": &fstest.MapFile{Data: []byte("<p>{{.Name}}</p>")},
			}
			r := &mail.Renderer{FS: tplFS}
			txt, html, err := r.Render("alert", "zh-Hant", map[string]string{"Name": "<script>alert(1)</script>"})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(html, "&lt;script&gt;") || strings.Contains(html, "<script>") {
				t.Fatalf("HTML template failed auto-escape: %s", html)
			}
			mailer := mail.NewMemoryMailer()
			if err := mailer.Send(aCtx, mail.Message{
				From:     "noreply@example.com",
				To:       []string{"alice@example.com"},
				Subject:  "Security Notice",
				TextBody: txt,
				HTMLBody: html,
			}); err != nil {
				t.Fatal(err)
			}
			if got := mailer.Sent(); len(got) != 1 || got[0].Subject != "Security Notice" {
				t.Fatalf("sent = %+v", got)
			}
		})

		t.Run("boundary-preference-opt-out-vs-mandatory-override", func(t *testing.T) {
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				if err := svc.SetPreference(txCtx, alice, "marketing", notification.ChannelEmail, false); err != nil {
					return err
				}
				if err := svc.SetPreference(txCtx, alice, "security.alert", notification.ChannelEmail, false); !errors.Is(err, notification.ErrInvalid) {
					return fmt.Errorf("expected ErrInvalid disabling mandatory category, got %v", err)
				}
				if _, ch, err := svc.Publish(txCtx, notification.PublishRequest{Recipient: alice, Category: "marketing", Title: "Promo"}); err != nil {
					return err
				} else if len(ch) != 1 || ch[0] != notification.ChannelInApp {
					return fmt.Errorf("opted-out marketing channels = %v, want [in_app]", ch)
				}
				if _, ch, err := svc.Publish(txCtx, notification.PublishRequest{Recipient: alice, Category: "security.alert", Title: "New login"}); err != nil {
					return err
				} else if len(ch) != 3 {
					return fmt.Errorf("mandatory security channels = %v, want 3 channels", ch)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			cnt := env.Observer.Count(t, env.Observer.Table("pangolin_notification", "messages"),
				fmt.Sprintf("tenant_id = %s AND recipient_id = %s", env.Dialect.Placeholder(1), env.Dialect.Placeholder(2)),
				"t-alpha", "alice",
			)
			if cnt != 2 || len(disp.events) != 2 {
				t.Fatalf("observer messages=%d external dispatches=%v, want 2 and 2", cnt, disp.events)
			}
		})
	})
}
