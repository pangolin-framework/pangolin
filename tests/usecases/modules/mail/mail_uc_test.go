package mail_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/vfs"
	mmail "github.com/pangolin-framework/pangolin/modules/mail"
	maildb "github.com/pangolin-framework/pangolin/modules/mail/database"
	mmt "github.com/pangolin-framework/pangolin/modules/mailtemplate"
	mtdb "github.com/pangolin-framework/pangolin/modules/mailtemplate/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	pmt "github.com/pangolin-framework/pangolin/platform/mailtemplate"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

type allowAll struct{}

func (allowAll) Authorize(context.Context, string) error { return nil }

type recordingEnqueuer struct{ items []jobs.Job }

func (r *recordingEnqueuer) Enqueue(_ context.Context, j jobs.Job) error {
	r.items = append(r.items, j)
	return nil
}

func TestUC_MAIL_02_TransactionalQueueAndSettingsEncryption(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.MailMigration(env.Engine),
		)
		clk := clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
		store, err := maildb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		store.Clock = clk
		k, err := keyring.GenerateKey(keyring.PurposeSettingsEncryption, keyring.AlgAES256GCM, clk.Now())
		if err != nil {
			t.Fatal(err)
		}
		krStore, err := keyring.NewMemoryStore(k)
		if err != nil {
			t.Fatal(err)
		}
		krMgr, err := keyring.NewManager(krStore)
		if err != nil {
			t.Fatal(err)
		}
		enc, err := keyring.NewAESGCMEncryptor(krMgr, false)
		if err != nil {
			t.Fatal(err)
		}
		sc, err := cache.NewMemory("uc-mail", "0.12.0-dev", 1024)
		if err != nil {
			t.Fatal(err)
		}
		setSvc, err := settings.NewWithOptions(settings.NewMemoryProvider(nil), sc, nil, time.Minute,
			settings.WithDefinitions(mmail.SettingDefinitions()...),
			settings.WithEncryptor(enc, keyring.PurposeSettingsEncryption),
		)
		if err != nil {
			t.Fatal(err)
		}
		mgr := env.NewUOW()
		enq := &recordingEnqueuer{}
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
		}
		sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})

		t.Run("happy-uow-commit-queues-delivery-and-redacts-smtp-password", func(t *testing.T) {
			mm := pmail.NewMemoryMailer()
			svc, err := mmail.NewService(mmail.Config{
				Store: store, Settings: setSvc, Jobs: enq, StaticMailer: mm, UOW: mgr, Clock: clk,
			})
			if err != nil {
				t.Fatal(err)
			}
			pw := "super-secret-smtp-password"
			from := "ops@example.com"
			view, err := svc.UpdateSettings(aCtx, allowAll{}, mmail.UpdateSettingsInput{
				Password: &pw, DefaultFromAddress: &from,
			})
			if err != nil || !view.HasPassword {
				t.Fatalf("UpdateSettings: %+v err=%v", view, err)
			}
			raw, _ := json.Marshal(view)
			if strings.Contains(string(raw), pw) {
				t.Fatalf("secret password leaked in settings view: %s", raw)
			}
			var rec mmail.DeliveryRecord
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				rec, err = svc.Enqueue(txCtx, mmail.EnqueueRequest{
					Message: pmail.Message{To: []string{"bob@example.com"}, Subject: "Hello", TextBody: "Hi Bob", IdempotencyKey: "idem-ok"},
				})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if len(enq.items) != 1 {
				t.Fatalf("expected 1 enqueued job, got %d", len(enq.items))
			}
			if err := svc.JobDefinition().Handle(aCtx, enq.items[0]); err != nil {
				t.Fatalf("job Handle: %v", err)
			}
			got, err := store.GetByID(aCtx, rec.ID)
			if err != nil || got.Status != mmail.StatusSent || len(mm.Sent()) != 1 {
				t.Fatalf("expected sent record: %+v sent=%d err=%v", got, len(mm.Sent()), err)
			}
		})

		t.Run("negative-rollback-and-missing-transport-fail-closed", func(t *testing.T) {
			noFac, err := mmail.NewService(mmail.Config{Store: store, Settings: setSvc, Clock: clk})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := noFac.Send(aCtx, pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "NoFac", TextBody: "body"}); !errors.Is(err, pmail.ErrTransportUnavailable) {
				t.Fatalf("expected ErrTransportUnavailable, got %v", err)
			}
			_ = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				if _, err := noFac.Send(txCtx, pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "x", TextBody: "y"}); err == nil {
					return errors.New("expected error")
				}
				_, _, err := store.Create(txCtx, mmail.DeliveryRecord{
					ID: "ml_rolled_back", Status: mmail.StatusQueued, FromAddress: "a@example.com",
					Recipients: []string{"b@example.com"}, Subject: "RB",
				})
				if err != nil {
					return err
				}
				return errors.New("force rollback")
			})
			if _, err := store.GetByID(aCtx, "ml_rolled_back"); !errors.Is(err, mmail.ErrNotFound) {
				t.Fatalf("rolled-back delivery survived: %v", err)
			}
		})

		t.Run("boundary-idempotency-deduplicates-requeued-mail", func(t *testing.T) {
			mm := pmail.NewMemoryMailer()
			localEnq := &recordingEnqueuer{}
			svc, err := mmail.NewService(mmail.Config{
				Store: store, Jobs: localEnq, StaticMailer: mm, UOW: mgr, Clock: clk,
			})
			if err != nil {
				t.Fatal(err)
			}
			var id1, id2 string
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				r1, err := svc.Enqueue(txCtx, mmail.EnqueueRequest{
					Message: pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Once", TextBody: "body", IdempotencyKey: "dedup-1"},
				})
				if err != nil {
					return err
				}
				r2, err := svc.Enqueue(txCtx, mmail.EnqueueRequest{
					Message: pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Once", TextBody: "body", IdempotencyKey: "dedup-1"},
				})
				if err != nil {
					return err
				}
				id1, id2 = r1.ID, r2.ID
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if id1 != id2 || len(localEnq.items) != 1 {
				t.Fatalf("idempotency dedup failed: id1=%s id2=%s jobs=%d", id1, id2, len(localEnq.items))
			}
		})
	})
}

func TestUC_MAIL_03_TemplateOverridesLayoutXSSAndPreview(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.MailTemplateMigration(env.Engine),
		)
		clk := clock.NewFake(time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC))
		store, err := mtdb.NewStore(env.AppDB, env.Dialect)
		if err != nil {
			t.Fatal(err)
		}
		store.Clock = clk
		mc, err := kcache.NewMemoryWithOptions(kcache.DefaultOptions(), clk)
		if err != nil {
			t.Fatal(err)
		}
		vb := vfs.NewBuilder()
		if err := vb.MountLayer("uc", "mail/templates", fstest.MapFS{
			"welcome.subject.txt": &fstest.MapFile{Data: []byte("Welcome {{.Name}}")},
			"welcome.html":        &fstest.MapFile{Data: []byte("<p>VFS {{.Name}}</p>")},
			"welcome.txt":         &fstest.MapFile{Data: []byte("VFS {{.Name}}")},
		}); err != nil {
			t.Fatal(err)
		}
		overlay := vb.Build()
		i18nMgr, err := i18n.NewManager(overlay, "en", []string{"en", "zh-Hant"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		reg, err := pmt.NewRegistry(pmt.Definition{
			Name: "welcome", DisplayName: "Welcome", Layout: pmt.StandardLayoutName,
			VirtualPath: "mail/templates/welcome", DefaultLocale: "en",
			SampleData: map[string]any{"Name": "Alice"},
		})
		if err != nil {
			t.Fatal(err)
		}
		svc, err := mmt.NewService(mmt.Config{
			Registry: reg, FS: overlay, I18n: i18nMgr, Store: store, Cache: mc, CacheTTL: time.Minute, Clock: clk,
		})
		if err != nil {
			t.Fatal(err)
		}
		mgr := env.NewUOW()
		idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
			return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
		}
		sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
		aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})

		t.Run("happy-vfs-layout-override-and-restore-invalidate-cache", func(t *testing.T) {
			r0, err := svc.Render(aCtx, pmt.RenderRequest{Name: "welcome", Locale: "en", Data: map[string]any{"Name": "Alice"}})
			if err != nil || r0.Source != pmt.SourceVFS || !strings.Contains(r0.HTMLBody, "<!DOCTYPE html>") {
				t.Fatalf("initial render: %+v err=%v", r0, err)
			}
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				_, err := svc.UpsertOverride(txCtx, allowAll{}, mmt.UpsertOverrideRequest{
					Kind: mmt.KindTemplate, Name: "welcome", Locale: "en",
					Subject: "Override {{.Name}}", HTMLBody: "<p>DB {{.Name}}</p>", TextBody: "DB {{.Name}}",
				})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			r1, err := svc.Render(aCtx, pmt.RenderRequest{Name: "welcome", Locale: "en", Data: map[string]any{"Name": "Alice"}})
			if err != nil || r1.Source != pmt.SourceOverride || !strings.Contains(r1.HTMLBody, "DB Alice") {
				t.Fatalf("override render: %+v err=%v", r1, err)
			}
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				return svc.DeleteOverride(txCtx, allowAll{}, mmt.KindTemplate, "welcome", "en")
			}); err != nil {
				t.Fatal(err)
			}
			r2, err := svc.Render(aCtx, pmt.RenderRequest{Name: "welcome", Locale: "en", Data: map[string]any{"Name": "Alice"}})
			if err != nil || r2.Source != pmt.SourceVFS {
				t.Fatalf("restored render: %+v err=%v", r2, err)
			}
		})

		t.Run("negative-xss-escaped-crlf-and-unsafe-directives-blocked", func(t *testing.T) {
			prev, err := svc.Preview(aCtx, allowAll{}, mmt.PreviewRequest{
				Name: "welcome", Locale: "en", Data: map[string]any{"Name": "<img src=x onerror=alert(1)>"},
			})
			if err != nil || strings.Contains(prev.HTMLBody, "<img src=x") {
				t.Fatalf("XSS escaped failed: %+v err=%v", prev, err)
			}
			if _, err := svc.Preview(aCtx, allowAll{}, mmt.PreviewRequest{
				Name: "welcome", Locale: "en", Data: map[string]any{"Name": "bad\r\nBcc: evil@x.com"},
			}); !errors.Is(err, pmail.ErrHeaderInjection) {
				t.Fatalf("CRLF subject preview = %v, want ErrHeaderInjection", err)
			}
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				_, err := svc.UpsertOverride(txCtx, allowAll{}, mmt.UpsertOverrideRequest{
					Kind: mmt.KindTemplate, Name: "welcome", Locale: "en",
					Subject: "Bad", HTMLBody: `{{template "secret"}}`,
				})
				if !errors.Is(err, pmt.ErrUnsafeTemplate) {
					return errors.New("expected ErrUnsafeTemplate")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})

		t.Run("boundary-missing-key-and-cas-conflict-fail-closed", func(t *testing.T) {
			if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
				if _, err := svc.UpsertOverride(txCtx, allowAll{}, mmt.UpsertOverrideRequest{
					Kind: mmt.KindTemplate, Name: "welcome", Locale: "en",
					Subject: "Hi {{.Missing}}", HTMLBody: "<p>ok</p>",
				}); !errors.Is(err, pmt.ErrRenderFailed) {
					return errors.New("expected ErrRenderFailed on missing key")
				}
				saved, err := svc.UpsertOverride(txCtx, allowAll{}, mmt.UpsertOverrideRequest{
					Kind: mmt.KindTemplate, Name: "welcome", Locale: "en",
					Subject: "V1 {{.Name}}", HTMLBody: "<p>V1 {{.Name}}</p>",
				})
				if err != nil {
					return err
				}
				if _, err := svc.UpsertOverride(txCtx, allowAll{}, mmt.UpsertOverrideRequest{
					Kind: mmt.KindTemplate, Name: "welcome", Locale: "en",
					Subject: "Stale {{.Name}}", HTMLBody: "<p>Stale {{.Name}}</p>",
					ExpectedVersion: saved.Version + 99,
				}); !errors.Is(err, mmt.ErrConflict) {
					return errors.New("expected ErrConflict")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	})
}
