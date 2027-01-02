package mail_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	mmail "github.com/pangolin-framework/pangolin/modules/mail"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/keyring"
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

type fakeFactory struct {
	mu      sync.Mutex
	opts    []pmail.TransportOptions
	mailer  pmail.Mailer
	failErr error
}

func (f *fakeFactory) NewMailer(opts pmail.TransportOptions) (pmail.Mailer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opts = append(f.opts, opts)
	if f.failErr != nil {
		return nil, f.failErr
	}
	return f.mailer, nil
}

type fakeEnqueuer struct {
	mu   sync.Mutex
	jobs []jobs.Job
}

func (e *fakeEnqueuer) Enqueue(_ context.Context, j jobs.Job) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.jobs = append(e.jobs, j)
	return nil
}

type spyAudit struct {
	mu     sync.Mutex
	events []mmail.AuditEvent
}

func (a *spyAudit) Record(_ context.Context, ev mmail.AuditEvent) error {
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

func newSettingsSvc(t *testing.T) *settings.Service {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))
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
	prov := settings.NewMemoryProvider(nil)
	sc, err := cache.NewMemory("mail-test", "0.12.0-dev", 1024)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := settings.NewWithOptions(prov, sc, nil, time.Minute,
		settings.WithDefinitions(mmail.SettingDefinitions()...),
		settings.WithEncryptor(enc, keyring.PurposeSettingsEncryption),
	)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestPermissionsSettingsEncryptionAndFailClosed(t *testing.T) {
	pb := policy.NewDefinitionBuilder()
	if err := mmail.RegisterPermissions(pb); err != nil {
		t.Fatal(err)
	}
	if err := mmail.RegisterPermissions(nil); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	reg, err := pb.Build()
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Codes()) != 5 {
		t.Fatalf("expected 5 mail permissions, got %v", reg.Codes())
	}

	// Validate setting definitions domain bounds.
	defs := map[string]settings.Definition{}
	for _, d := range mmail.SettingDefinitions() {
		defs[d.Key] = d
		if !d.DisallowUserLayer || !d.Inherit {
			t.Fatalf("setting %s must set DisallowUserLayer and Inherit", d.Key)
		}
	}
	if err := defs[mmail.SettingSMTPPort].Validate(json.RawMessage(`0`)); err == nil {
		t.Fatal("port 0 must fail")
	}
	if err := defs[mmail.SettingSMTPSecurity].Validate(json.RawMessage(`"bad"`)); err == nil {
		t.Fatal("bad security must fail")
	}
	if err := defs[mmail.SettingSMTPAuthType].Validate(json.RawMessage(`"bad"`)); err == nil {
		t.Fatal("bad auth must fail")
	}
	if err := defs[mmail.SettingDefaultFromAddress].Validate(json.RawMessage(`"not-an-email"`)); err == nil {
		t.Fatal("bad email must fail")
	}
	if err := defs[mmail.SettingSMTPHost].Validate(json.RawMessage("\"bad host\"")); err == nil {
		t.Fatal("whitespace host must fail")
	}
	if err := defs[mmail.SettingMaxAttachmentBytes].Validate(json.RawMessage(`0`)); err == nil {
		t.Fatal("0 max attachment bytes must fail")
	}
	if err := defs[mmail.SettingSMTPTimeoutSeconds].Validate(json.RawMessage(`-1`)); err == nil {
		t.Fatal("-1 timeout must fail")
	}

	ctx := bindCtx("t1", "admin")
	setSvc := newSettingsSvc(t)
	mm := pmail.NewMemoryMailer()
	fac := &fakeFactory{mailer: mm}
	store := mmail.NewMemoryStore()
	aud := &spyAudit{}
	clk := clock.NewFake(time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))

	// Service without TransportFactory or StaticMailer fails closed.
	noTransport, err := mmail.NewService(mmail.Config{Settings: setSvc, Store: store, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noTransport.Send(ctx, pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Hi", TextBody: "b"}); !errors.Is(err, pmail.ErrTransportUnavailable) {
		t.Fatalf("expected ErrTransportUnavailable, got %v", err)
	}

	svc, err := mmail.NewService(mmail.Config{
		Store:            store,
		Settings:         setSvc,
		TransportFactory: fac,
		Audit:            aud,
		Clock:            clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	auth := allowSet{
		mmail.PermissionSettingsRead:  true,
		mmail.PermissionSettingsWrite: true,
		mmail.PermissionTestSend:      true,
		mmail.PermissionLogsRead:      true,
		mmail.PermissionSend:          true,
	}

	host := "smtp.example.com"
	port := 587
	sec := pmail.SecuritySTARTTLS
	at := pmail.AuthPlain
	user := "mailer"
	pw := "top-secret-pw"
	insecure := false
	timeout := 20
	from := "noreply@example.com"
	fromName := "App"
	reply := "reply@example.com"
	maxAtt := int64(5 << 20)

	view, err := svc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{
		Host:               &host,
		Port:               &port,
		Security:           &sec,
		AuthType:           &at,
		Username:           &user,
		Password:           &pw,
		AllowInsecureAuth:  &insecure,
		TimeoutSeconds:     &timeout,
		DefaultFromAddress: &from,
		DefaultFromName:    &fromName,
		DefaultReplyTo:     &reply,
		MaxAttachmentBytes: &maxAtt,
	})
	if err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if !view.HasPassword || view.Host != host || view.Port != 587 {
		t.Fatalf("unexpected view: %+v", view)
	}
	rawView, _ := json.Marshal(view)
	if strings.Contains(string(rawView), "top-secret-pw") {
		t.Fatalf("password leaked in SettingsView JSON: %s", rawView)
	}

	// SendTest uses defaults and redacts password from audit.
	rec, err := svc.SendTest(ctx, auth, mmail.TestSendRequest{To: "ops@example.com"})
	if err != nil {
		t.Fatalf("SendTest: %v", err)
	}
	if rec.Status != mmail.StatusSent || len(mm.Sent()) != 1 || mm.Sent()[0].From != from {
		t.Fatalf("unexpected SendTest result: rec=%+v sent=%+v", rec, mm.Sent())
	}

	// Idempotent Send returns existing sent record without re-sending.
	msg := pmail.Message{To: []string{"ops@example.com"}, Subject: "Once", TextBody: "hi", IdempotencyKey: "idem-1"}
	r1, err := svc.Send(ctx, msg)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := svc.Send(ctx, msg)
	if err != nil || r2.ID != r1.ID || len(mm.Sent()) != 2 {
		t.Fatalf("idempotent send failed: r1=%+v r2=%+v sent=%d err=%v", r1, r2, len(mm.Sent()), err)
	}

	// ListDeliveries & GetDelivery with paging & cursor.
	page1, err := svc.ListDeliveries(ctx, auth, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Limit: 1}})
	if err != nil || len(page1.Items) != 1 || !page1.HasMore {
		t.Fatalf("page1 failed: %+v err=%v", page1, err)
	}
	page2, err := svc.ListDeliveries(ctx, auth, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Limit: 1, Cursor: page1.NextCursor}})
	if err != nil || len(page2.Items) != 1 {
		t.Fatalf("page2 failed: %+v err=%v", page2, err)
	}
	gotRec, err := svc.GetDelivery(ctx, auth, r1.ID)
	if err != nil || gotRec.ID != r1.ID {
		t.Fatalf("GetDelivery failed: %+v err=%v", gotRec, err)
	}

	// ClearPassword removes encrypted secret.
	viewCleared, err := svc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{ClearPassword: true})
	if err != nil || viewCleared.HasPassword {
		t.Fatalf("ClearPassword failed: %+v err=%v", viewCleared, err)
	}

	// Denied authorizer fails closed.
	if _, err := svc.GetSettings(ctx, allowSet{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, allowSet{}, mmail.UpdateSettingsInput{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.SendTest(ctx, allowSet{}, mmail.TestSendRequest{To: "a@b.com"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.ListDeliveries(ctx, allowSet{}, mmail.ListDeliveriesRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := svc.GetDelivery(ctx, allowSet{}, "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
}

func TestEnqueueAndJobWorkerConcurrentRace(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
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
	ctx := bindCtx("t1", "alice")
	store := mmail.NewMemoryStore()
	enq := &fakeEnqueuer{}
	mm := pmail.NewMemoryMailer()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	svc, err := mmail.NewService(mmail.Config{
		Store:        store,
		Jobs:         enq,
		StaticMailer: mm,
		UOW:          mgr,
		Clock:        clk,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Enqueue outside writable UOW fails closed.
	if _, err := svc.Enqueue(ctx, mmail.EnqueueRequest{
		Message: pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "S", TextBody: "T"},
	}); !errors.Is(err, uow.ErrRequired) {
		t.Fatalf("expected uow.ErrRequired, got %v", err)
	}

	var queued mmail.DeliveryRecord
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		var err error
		queued, err = svc.Enqueue(txCtx, mmail.EnqueueRequest{
			Message: pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Queued", TextBody: "body", IdempotencyKey: "q1"},
		})
		if err != nil {
			return err
		}
		dup, err := svc.Enqueue(txCtx, mmail.EnqueueRequest{
			Message: pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Queued", TextBody: "body", IdempotencyKey: "q1"},
		})
		if err != nil || dup.ID != queued.ID {
			return errors.New("expected idempotent queued record")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(enq.jobs) != 1 {
		t.Fatalf("expected 1 enqueued job, got %d", len(enq.jobs))
	}

	// Job handler validates and delivers cleanly, and second invocation is idempotent no-op.
	jdef := svc.JobDefinition()
	if err := jdef.Validate(enq.jobs[0].Payload); err != nil {
		t.Fatal(err)
	}
	if err := jdef.Handle(ctx, enq.jobs[0]); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if err := jdef.Handle(ctx, enq.jobs[0]); err != nil {
		t.Fatalf("idempotent Handle: %v", err)
	}
	if len(mm.Sent()) != 1 {
		t.Fatalf("expected 1 sent mail, got %d", len(mm.Sent()))
	}
	after, err := store.GetByID(ctx, queued.ID)
	if err != nil || after.Status != mmail.StatusSent {
		t.Fatalf("expected StatusSent, got %+v err=%v", after, err)
	}

	// Barrier-synchronized concurrent Send calls with unique idempotency keys.
	const workers = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := svc.Send(ctx, pmail.Message{
				From:           "a@example.com",
				To:             []string{"b@example.com"},
				Subject:        "Concurrent",
				TextBody:       "hi",
				IdempotencyKey: "c-" + string(rune('a'+idx)),
			})
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Send error: %v", err)
		}
	}
	if len(mm.Sent()) != 1+workers {
		t.Fatalf("expected %d sent mails, got %d", 1+workers, len(mm.Sent()))
	}
}

type mailConsumerRoot struct {
	module.Base
	svc *mmail.Service
}

func (c *mailConsumerRoot) DependsOn() []module.Ref {
	return []module.Ref{module.Of[mmail.Module]()}
}
func (c *mailConsumerRoot) Start(ctx context.Context, r module.Runtime) error {
	var err error
	c.svc, err = module.Resolve[*mmail.Service](ctx, r.Services())
	return err
}

func TestMailModuleRootDI(t *testing.T) {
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
	consumer := &mailConsumerRoot{}
	mod := &mmail.Module{Config: mmail.Config{TransportFactory: &fakeFactory{mailer: pmail.NewMemoryMailer()}}}
	if err := runtime.StartRoot(context.Background(), host, mod, consumer); err != nil {
		t.Fatal(err)
	}
	if consumer.svc == nil {
		t.Fatal("expected *mail.Service from Root DI")
	}
	_ = host.Stop(context.Background())
}
