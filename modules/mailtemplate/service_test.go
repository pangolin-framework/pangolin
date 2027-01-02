package mailtemplate_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	"github.com/pangolin-framework/pangolin/kernel/vfs"
	mmt "github.com/pangolin-framework/pangolin/modules/mailtemplate"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	pmt "github.com/pangolin-framework/pangolin/platform/mailtemplate"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type allowSet map[string]bool

func (a allowSet) Authorize(_ context.Context, perm string) error {
	if a[perm] {
		return nil
	}
	return scope.ErrDenied
}

type spyAudit struct {
	mu     sync.Mutex
	events []mmt.AuditEvent
}

func (a *spyAudit) Record(_ context.Context, ev mmt.AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, ev)
	return nil
}

func bindCtx(tenantID, userID string) context.Context {
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: userID}, tenantID, true
	}
	reg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	ctx, _ := reg.Bind(context.Background(), scope.ScopeRef{TenantID: tenantID, Kind: "tenant", ID: tenantID})
	return ctx
}

func setupService(t *testing.T) (*mmt.Service, uow.UnitOfWorkManager, *pmail.MemoryMailer, *spyAudit, func()) {
	t.Helper()
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
	mc, err := kcache.NewMemoryWithOptions(kcache.DefaultOptions(), clk)
	if err != nil {
		t.Fatal(err)
	}
	vb := vfs.NewBuilder()
	if err := vb.MountLayer("test", "mail/templates", fstest.MapFS{
		"welcome.subject.txt": &fstest.MapFile{Data: []byte("Welcome {{.Name}}")},
		"welcome.html":        &fstest.MapFile{Data: []byte("<p>VFS Hello {{.Name}}</p>")},
		"welcome.txt":         &fstest.MapFile{Data: []byte("VFS Hello {{.Name}}")},
	}); err != nil {
		t.Fatal(err)
	}
	overlay := vb.Build()
	i18nMgr, err := i18n.NewManager(overlay, "en", []string{"en", "zh-Hant"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := pmt.NewRegistry(
		pmt.Definition{
			Name:           "welcome",
			DisplayName:    "Welcome Email",
			Layout:         pmt.StandardLayoutName,
			VirtualPath:    "mail/templates/welcome",
			DefaultLocale:  "en",
			SampleData:     map[string]any{"Name": "Alice"},
		},
		pmt.Definition{
			Name:           "reset",
			DisplayName:    "Password Reset",
			Layout:         pmt.StandardLayoutName,
			DefaultSubject: "Reset {{.Name}}",
			DefaultText:    "Reset link for {{.Name}}",
			SampleData:     map[string]any{"Name": "Bob"},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	mailer := pmail.NewMemoryMailer()
	aud := &spyAudit{}
	svc, err := mmt.NewService(mmt.Config{
		Registry:    reg,
		FS:          overlay,
		I18n:        i18nMgr,
		Store:       mmt.NewMemoryStore(),
		Cache:       mc,
		CacheTTL:    time.Minute,
		Sender:      mailer,
		DefaultFrom: "noreply@example.com",
		Audit:       aud,
		Clock:       clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, mgr, mailer, aud, func() { _ = res.Pool().Close() }
}

func TestMailTemplateServiceLifecycleCacheAndSecurity(t *testing.T) {
	pb := policy.NewDefinitionBuilder()
	if err := mmt.RegisterPermissions(pb); err != nil {
		t.Fatal(err)
	}
	if err := mmt.RegisterPermissions(nil); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	pReg, err := pb.Build()
	if err != nil || len(pReg.Codes()) != 4 {
		t.Fatalf("expected 4 permissions, got %v err=%v", pReg.Codes(), err)
	}
	if _, err := mmt.NewService(mmt.Config{}); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}

	svc, mgr, mailer, aud, cleanup := setupService(t)
	defer cleanup()
	auth := allowSet{
		mmt.PermissionRead:     true,
		mmt.PermissionWrite:    true,
		mmt.PermissionPreview:  true,
		mmt.PermissionTestSend: true,
	}
	t1 := bindCtx("t1", "admin")
	t2 := bindCtx("t2", "admin")

	// Render default VFS content (warms cache miss entry).
	r0, err := svc.Render(t1, pmt.RenderRequest{Name: "welcome", Locale: "en", Data: map[string]any{"Name": "Eve"}})
	if err != nil || r0.Source != pmt.SourceVFS || !strings.Contains(r0.HTMLBody, "VFS Hello Eve") {
		t.Fatalf("initial render: %+v err=%v", r0, err)
	}

	// UpsertOverride outside writable UOW fails closed.
	if _, err := svc.UpsertOverride(t1, auth, mmt.UpsertOverrideRequest{
		Kind: mmt.KindTemplate, Name: "welcome", Locale: "en",
		Subject: "Custom", HTMLBody: "<p>Custom</p>",
	}); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("expected uow.ErrRequired, got %v", err)
	}

	// Unsafe directive and broken SampleData trial render rejected.
	if err := mgr.Within(t1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := svc.UpsertOverride(txCtx, auth, mmt.UpsertOverrideRequest{
			Kind: mmt.KindTemplate, Name: "welcome", Locale: "en",
			Subject: "Bad", HTMLBody: `{{template "x"}}`,
		}); !errors.Is(err, pmt.ErrUnsafeTemplate) {
			return errors.New("expected ErrUnsafeTemplate")
		}
		if _, err := svc.UpsertOverride(txCtx, auth, mmt.UpsertOverrideRequest{
			Kind: mmt.KindTemplate, Name: "welcome", Locale: "en",
			Subject: "Missing {{.Unknown}}", HTMLBody: "<p>ok</p>",
		}); !errors.Is(err, pmt.ErrRenderFailed) {
			return errors.New("expected trial render ErrRenderFailed")
		}
		saved, err := svc.UpsertOverride(txCtx, auth, mmt.UpsertOverrideRequest{
			Kind: mmt.KindTemplate, Name: "welcome", Locale: "en",
			Subject: "T1 Custom {{.Name}}", HTMLBody: "<p>T1 {{.Name}}</p>", TextBody: "T1 {{.Name}}",
		})
		if err != nil || saved.Version != 1 {
			t.Fatalf("UpsertOverride v1: %+v err=%v", saved, err)
		}
		// Layout override also supported.
		ls, err := svc.UpsertOverride(txCtx, auth, mmt.UpsertOverrideRequest{
			Kind: mmt.KindLayout, Name: pmt.StandardLayoutName, Locale: "en",
			HTMLBody: "<main>{{.Content}}</main>", TextBody: "[T1] {{.Content}}",
		})
		if err != nil || ls.Version != 1 {
			t.Fatalf("Layout UpsertOverride: %+v err=%v", ls, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// After commit, cache is invalidated: t1 sees override, t2 stays on VFS!
	r1, err := svc.Render(t1, pmt.RenderRequest{Name: "welcome", Locale: "en", Data: map[string]any{"Name": "<script>x</script>"}})
	if err != nil || r1.Source != pmt.SourceOverride || !strings.Contains(r1.HTMLBody, "<main>") || strings.Contains(r1.HTMLBody, "<script>") {
		t.Fatalf("t1 override render: %+v err=%v", r1, err)
	}
	r2, err := svc.Render(t2, pmt.RenderRequest{Name: "welcome", Locale: "en", Data: map[string]any{"Name": "Other"}})
	if err != nil || r2.Source != pmt.SourceVFS || strings.Contains(r2.HTMLBody, "T1 ") {
		t.Fatalf("t2 isolation failed: %+v err=%v", r2, err)
	}

	// ListDefinitions, ListLayouts, GetTemplate, GetLayout, Preview, SendTest.
	hasOv := true
	page, err := svc.ListDefinitions(t1, auth, mmt.ListDefinitionsRequest{HasOverride: &hasOv, Search: "wel", Page: paging.PageRequest{Limit: 10}})
	if err != nil || len(page.Items) != 1 || page.Items[0].Name != "welcome" {
		t.Fatalf("ListDefinitions: %+v err=%v", page, err)
	}
	layouts, err := svc.ListLayouts(t1, auth)
	if err != nil || len(layouts) != 1 {
		t.Fatalf("ListLayouts: %+v err=%v", layouts, err)
	}
	detail, err := svc.GetTemplate(t1, auth, "welcome", "en")
	if err != nil || detail.EffectiveSource != pmt.SourceOverride || len(detail.Overrides) != 1 {
		t.Fatalf("GetTemplate: %+v err=%v", detail, err)
	}
	lc, err := svc.GetLayout(t1, auth, pmt.StandardLayoutName, "en")
	if err != nil || lc.Source != pmt.SourceOverride {
		t.Fatalf("GetLayout: %+v err=%v", lc, err)
	}
	prev, err := svc.Preview(t1, auth, mmt.PreviewRequest{Name: "welcome", Locale: "en", Subject: "Draft {{.Name}}", HTMLBody: "<b>{{.Name}}</b>"})
	if err != nil || !strings.Contains(prev.HTMLBody, "<b>Alice</b>") {
		t.Fatalf("Preview draft: %+v err=%v", prev, err)
	}
	if _, err := svc.SendTest(t1, auth, mmt.SendTestRequest{Name: "welcome", Locale: "en", To: "qa@example.com"}); err != nil {
		t.Fatalf("SendTest: %v", err)
	}
	if len(mailer.Sent()) != 1 || !strings.Contains(mailer.Sent()[0].Subject, "T1 Custom Alice") {
		t.Fatalf("unexpected sent test mail: %+v", mailer.Sent())
	}

	// DeleteOverride restores VFS default after commit.
	if err := mgr.Within(t1, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		return svc.DeleteOverride(txCtx, auth, mmt.KindTemplate, "welcome", "en")
	}); err != nil {
		t.Fatal(err)
	}
	rRestored, err := svc.Render(t1, pmt.RenderRequest{Name: "welcome", Locale: "en", Data: map[string]any{"Name": "Back"}})
	if err != nil || rRestored.Source != pmt.SourceVFS {
		t.Fatalf("restored render: %+v err=%v", rRestored, err)
	}
	if len(aud.events) < 3 {
		t.Fatalf("expected audit events, got %+v", aud.events)
	}

	// Denied permissions fail closed.
	if _, err := svc.ListDefinitions(t1, allowSet{}, mmt.ListDefinitionsRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.GetTemplate(t1, allowSet{}, "welcome", "en"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.Preview(t1, allowSet{}, mmt.PreviewRequest{Name: "welcome"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.SendTest(t1, allowSet{}, mmt.SendTestRequest{Name: "welcome", To: "a@b.com"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := svc.DeleteOverride(t1, allowSet{}, mmt.KindTemplate, "welcome", "en"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
}

func TestMailTemplateConcurrentOverrideReadsRace(t *testing.T) {
	svc, _, _, _, cleanup := setupService(t)
	defer cleanup()
	ctx := bindCtx("t-race", "u1")
	const workers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := svc.Render(ctx, pmt.RenderRequest{Name: "welcome", Locale: "en", Data: map[string]any{"Name": "Race"}})
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

type mtConsumer struct {
	module.Base
	svc *mmt.Service
	eng *pmt.Engine
}

func (c *mtConsumer) DependsOn() []module.Ref { return []module.Ref{module.Of[mmt.Module]()} }
func (c *mtConsumer) Start(ctx context.Context, r module.Runtime) error {
	var err error
	c.svc, err = module.Resolve[*mmt.Service](ctx, r.Services())
	if err != nil {
		return err
	}
	c.eng, err = module.Resolve[*pmt.Engine](ctx, r.Services())
	return err
}

func TestMailTemplateModuleRootDI(t *testing.T) {
	reg, err := pmt.NewRegistry(pmt.Definition{Name: "hi", DefaultSubject: "S", DefaultText: "T"})
	if err != nil {
		t.Fatal(err)
	}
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
	c := &mtConsumer{}
	if err := runtime.StartRoot(context.Background(), host, &mmt.Module{Config: mmt.Config{Registry: reg}}, c); err != nil {
		t.Fatal(err)
	}
	if c.svc == nil || c.eng == nil {
		t.Fatal("expected *Service and *Engine resolved")
	}
	_ = host.Stop(context.Background())
}
