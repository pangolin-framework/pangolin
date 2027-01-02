package gomail_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strconv"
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
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/i18n"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	jobsdb "github.com/pangolin-framework/pangolin/platform/jobs/database"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/platform/mail/gomail"
	pmt "github.com/pangolin-framework/pangolin/platform/mailtemplate"
	"github.com/pangolin-framework/pangolin/platform/settings"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	tenancydb "github.com/pangolin-framework/pangolin/tenancy/database"
)

type allowAllAuthz struct{}

func (allowAllAuthz) Authorize(context.Context, string) error { return nil }

func mailpitHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		},
	}
}

type mailpitListResp struct {
	Messages []struct {
		ID      string `json:"ID"`
		Subject string `json:"Subject"`
		From    struct {
			Name    string `json:"Name"`
			Address string `json:"Address"`
		} `json:"From"`
		To []struct {
			Address string `json:"Address"`
		} `json:"To"`
	} `json:"messages"`
}

type mailpitDetailResp struct {
	ID          string `json:"ID"`
	Subject     string `json:"Subject"`
	Text        string `json:"Text"`
	HTML        string `json:"HTML"`
	Attachments []struct {
		FileName string `json:"FileName"`
	} `json:"Attachments"`
	Inline []struct {
		FileName  string `json:"FileName"`
		ContentID string `json:"ContentID"`
	} `json:"Inline"`
}

func deleteMailpitIDs(t *testing.T, client *http.Client, apiBase string, ids []string) {
	t.Helper()
	if len(ids) == 0 {
		return
	}
	payload, _ := json.Marshal(map[string][]string{"IDs": ids})
	req, err := http.NewRequest(http.MethodDelete, apiBase+"/api/v1/messages", bytes.NewReader(payload))
	if err != nil {
		t.Logf("cleanup request error: %v", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Logf("cleanup delete error: %v", err)
		return
	}
	_ = resp.Body.Close()
}

func findMailpitBySubject(t *testing.T, client *http.Client, apiBase, wantSubject string) (string, mailpitDetailResp) {
	t.Helper()
	resp, err := client.Get(apiBase + "/api/v1/messages")
	if err != nil {
		t.Fatalf("GET Mailpit messages: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Mailpit list status %d: %s", resp.StatusCode, body)
	}
	var list mailpitListResp
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode Mailpit list: %v (%s)", err, body)
	}
	var foundID string
	for _, m := range list.Messages {
		if m.Subject == wantSubject {
			foundID = m.ID
			break
		}
	}
	if foundID == "" {
		t.Fatalf("message with subject %q not found in Mailpit (got %d messages)", wantSubject, len(list.Messages))
	}
	dResp, err := client.Get(apiBase + "/api/v1/message/" + foundID)
	if err != nil {
		t.Fatalf("GET Mailpit message %s: %v", foundID, err)
	}
	defer dResp.Body.Close()
	dBody, err := io.ReadAll(dResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if dResp.StatusCode != http.StatusOK {
		t.Fatalf("Mailpit detail status %d: %s", dResp.StatusCode, dBody)
	}
	var detail mailpitDetailResp
	if err := json.Unmarshal(dBody, &detail); err != nil {
		t.Fatalf("decode Mailpit detail: %v (%s)", err, dBody)
	}
	return foundID, detail
}

// TestMailpitRealSMTPDelivery verifies the entire two-layer stack (VFS + i18n +
// mailtemplate DB override + encrypted settings + jobs.Worker + modules/mail +
// platform/mail/gomail) end-to-end against Runestone Mailpit.
// Opt-in via PANGOLIN_MAILPIT_TEST=1 so offline CI remains hermetic.
func TestMailpitRealSMTPDelivery(t *testing.T) {
	if os.Getenv("PANGOLIN_MAILPIT_TEST") != "1" {
		t.Skip("set PANGOLIN_MAILPIT_TEST=1 to run real Runestone Mailpit integration test")
	}
	smtpAddr := os.Getenv("PANGOLIN_MAILPIT_SMTP")
	if smtpAddr == "" {
		smtpAddr = "127.0.0.1:1025"
	}
	apiBase := strings.TrimRight(os.Getenv("PANGOLIN_MAILPIT_API"), "/")
	if apiBase == "" {
		apiBase = "https://mailpit.local.developers-homelab.net"
	}
	smtpHost, smtpPortStr, err := net.SplitHostPort(smtpAddr)
	if err != nil {
		t.Fatalf("invalid PANGOLIN_MAILPIT_SMTP %q: %v", smtpAddr, err)
	}
	smtpPort, err := strconv.Atoi(smtpPortStr)
	if err != nil {
		t.Fatalf("invalid SMTP port %q: %v", smtpPortStr, err)
	}

	httpClient := mailpitHTTPClient()
	var createdIDs []string
	t.Cleanup(func() { deleteMailpitIDs(t, httpClient, apiBase, createdIDs) })

	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))

	// 1. Direct gomail SMTP smoke check (UTF-8 subject, HTML+Text, attachment, inline CID).
	directSubject := "panGOlin MailKit 直寄測試 2026"
	dm, err := gomail.New(pmail.TransportOptions{
		Host:     smtpHost,
		Port:     smtpPort,
		Security: pmail.SecurityNone,
		Auth:     pmail.AuthNone,
		Timeout:  10 * time.Second,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("gomail.New: %v", err)
	}
	if err := dm.Send(ctx, pmail.Message{
		From:     "noreply@pangolin.local",
		FromName: "panGOlin 郵件測試",
		To:       []string{"qa@pangolin.local"},
		Subject:  directSubject,
		TextBody: "Plain text payload from wneessen/go-mail.",
		HTMLBody: `<p>HTML payload <img src="cid:logo-cid"></p>`,
		Attachments: []pmail.Attachment{
			{Filename: "hello.txt", ContentType: "text/plain", Data: []byte("hello attachment")},
		},
		InlineAttachments: []pmail.InlineAttachment{
			{ContentID: "logo-cid", Filename: "logo.png", ContentType: "image/png", Data: []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}},
		},
	}); err != nil {
		t.Fatalf("direct gomail Send: %v", err)
	}
	id1, d1 := findMailpitBySubject(t, httpClient, apiBase, directSubject)
	createdIDs = append(createdIDs, id1)
	if !strings.Contains(d1.HTML, "cid:logo-cid") || !strings.Contains(d1.Text, "wneessen/go-mail") || len(d1.Attachments) != 1 || len(d1.Inline) != 1 {
		t.Fatalf("unexpected direct Mailpit detail: %+v", d1)
	}

	// 2. Full two-layer stack: VFS + i18n + mailtemplate DB override + encrypted settings + jobs.Worker + modules/mail + gomail.Factory.
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	d := res.Dialect()
	migRunner, err := migration.New(res.Pool(), d, migration.JoinFS(map[string]fs.FS{
		"tenancy":      tenancydb.MigrationsFor(d.Engine),
		"scope":        migration.ScopeMigrationsFor(d.Engine),
		"jobs":         jobsdb.MigrationsFor(d.Engine),
		"mail":         maildb.MigrationsFor(d.Engine),
		"mailtemplate": mtdb.MigrationsFor(d.Engine),
	}), 3000001, 4990002)
	if err != nil {
		t.Fatal(err)
	}
	if err := migRunner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "tenancy", Directory: "tenancy"},
		{Module: "scope", DependsOn: []string{"tenancy"}, Directory: "scope"},
		{Module: "jobs", DependsOn: []string{"scope"}, Directory: "jobs"},
		{Module: "mail", DependsOn: []string{"scope"}, Directory: "mail"},
		{Module: "mailtemplate", DependsOn: []string{"scope"}, Directory: "mailtemplate"},
	}); err != nil {
		t.Fatal(err)
	}
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      10 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "service", ID: "mail-worker"}, "t-e2e", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-e2e", Kind: "tenant", ID: "t-e2e"})

	// Seed tenant membership & resource_scopes catalog rows required by jobs FK.
	if _, err := res.Pool().ExecContext(ctx, "INSERT OR IGNORE INTO pangolin_security_tenant_memberships (tenant_id, principal_kind, principal_id, state, revision) VALUES (?, ?, ?, ?, ?)", "t-e2e", "service", "mail-worker", "active", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := res.Pool().ExecContext(ctx, "INSERT OR IGNORE INTO pangolin_resource_scopes (tenant_id, scope_kind, scope_id, state, version) VALUES (?, ?, ?, ?, ?)", "t-e2e", "tenant", "t-e2e", "active", 1); err != nil {
		t.Fatal(err)
	}

	vb := vfs.NewBuilder()
	if err := vb.MountLayer("e2e", "mail/templates", fstest.MapFS{
		"welcome.subject.txt": &fstest.MapFile{Data: []byte("VFS Welcome {{.Name}}")},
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
	tplReg, err := pmt.NewRegistry(pmt.Definition{
		Name: "welcome", DisplayName: "Welcome", Layout: pmt.StandardLayoutName,
		VirtualPath: "mail/templates/welcome", DefaultLocale: "en",
		SampleData: map[string]any{"Name": "Alice"},
	})
	if err != nil {
		t.Fatal(err)
	}
	mtStore, err := mtdb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	mtStore.Clock = clk
	mc, err := kcache.NewMemoryWithOptions(kcache.DefaultOptions(), clk)
	if err != nil {
		t.Fatal(err)
	}
	mtSvc, err := mmt.NewService(mmt.Config{
		Registry: tplReg, FS: overlay, I18n: i18nMgr, Store: mtStore, Cache: mc, CacheTTL: time.Minute, Clock: clk,
	})
	if err != nil {
		t.Fatal(err)
	}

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
	sc, err := cache.NewMemory("mailpit-e2e", "0.12.0-dev", 1024)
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
	mailStore, err := maildb.NewStore(res.Pool(), d)
	if err != nil {
		t.Fatal(err)
	}
	mailStore.Clock = clk
	jPolicy := jobs.Policy{
		Lease: 30 * time.Second, ExecutionTimeout: 10 * time.Second, CleanupTimeout: 2 * time.Second,
		PollInterval: 50 * time.Millisecond, RetryInitial: time.Second, RetryMax: 5 * time.Second,
		Retention: time.Hour, MaxAttempts: 3, Concurrency: 1, BatchSize: 4, MaxPending: 100,
	}
	var mailSvc *mmail.Service
	// Build a temporary placeholder registry referencing mailSvc once constructed.
	svcHolder := &struct{ svc *mmail.Service }{}
	jReg, err := jobs.NewRegistry(256<<10, jobs.Definition{
		Type:    mmail.JobTypeSendMail,
		Version: mmail.JobVersionSendMail,
		Validate: func(raw json.RawMessage) error {
			return svcHolder.svc.JobDefinition().Validate(raw)
		},
		Handle: func(hctx context.Context, j jobs.Job) error {
			return svcHolder.svc.JobDefinition().Handle(hctx, j)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	jStore, err := jobsdb.NewStore(res.Pool(), d, jReg, jPolicy, func(context.Context, string) error { return nil }, jobsdb.WithClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	mailSvc, err = mmail.NewService(mmail.Config{
		Store:            mailStore,
		Settings:         setSvc,
		TransportFactory: gomail.NewFactory(),
		Jobs:             jStore,
		UOW:              mgr,
		Clock:            clk,
	})
	if err != nil {
		t.Fatal(err)
	}
	svcHolder.svc = mailSvc

	// Configure tenant SMTP settings pointing to Runestone Mailpit.
	secNone := pmail.SecurityNone
	authNone := pmail.AuthNone
	fromAddr := "e2e@pangolin.local"
	fromName := "panGOlin E2E"
	if _, err := mailSvc.UpdateSettings(aCtx, allowAllAuthz{}, mmail.UpdateSettingsInput{
		Host:               &smtpHost,
		Port:               &smtpPort,
		Security:           &secNone,
		AuthType:           &authNone,
		DefaultFromAddress: &fromAddr,
		DefaultFromName:    &fromName,
	}); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	// Create tenant DB template override, render with XSS payload, and enqueue inside writable UOW.
	overrideSubject := "panGOlin 雙層整合測試 — {{.Name}}"
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := mtSvc.UpsertOverride(txCtx, allowAllAuthz{}, mmt.UpsertOverrideRequest{
			Kind: mmt.KindTemplate, Name: "welcome", Locale: "zh-Hant",
			Subject:  overrideSubject,
			HTMLBody: `<p>你好 {{.Name}} <img src="cid:badge"></p>`,
			TextBody: `你好 {{.Name}}`,
		}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("UpsertOverride: %v", err)
	}

	xssName := "<script>alert(1)</script>"
	rendered, err := mtSvc.Render(aCtx, pmt.RenderRequest{
		Name: "welcome", Locale: "zh-Hant", Data: map[string]any{"Name": xssName},
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if strings.Contains(rendered.HTMLBody, "<script>") || !strings.Contains(rendered.HTMLBody, "&lt;script&gt;") {
		t.Fatalf("XSS was not escaped: %s", rendered.HTMLBody)
	}

	var rec mmail.DeliveryRecord
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		msg := rendered.ToMessage(pmail.Message{
			To:                []string{"tenant-user@pangolin.local"},
			IdempotencyKey:    "e2e-mailpit-1",
			Attachments:       []pmail.Attachment{{Filename: "summary.txt", ContentType: "text/plain", Data: []byte("summary")}},
			InlineAttachments: []pmail.InlineAttachment{{ContentID: "badge", Filename: "badge.png", ContentType: "image/png", Data: []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}}},
		})
		rec, err = mailSvc.Enqueue(txCtx, mmail.EnqueueRequest{Message: msg})
		return err
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	worker, err := jobs.NewWorker(jStore, jReg, jPolicy, "e2e-worker", func(bctx context.Context, _ jobs.Job) (context.Context, error) {
		return sReg.Bind(bctx, scope.ScopeRef{TenantID: "t-e2e", Kind: "tenant", ID: "t-e2e"})
	}, func(context.Context, jobs.Job) error { return nil }, nil, jobs.WithWorkerClock(clk))
	if err != nil {
		t.Fatal(err)
	}
	processed, err := worker.Process(ctx)
	if err != nil || !processed {
		t.Fatalf("worker.Process: processed=%v err=%v", processed, err)
	}

	after, err := mailStore.GetByID(aCtx, rec.ID)
	if err != nil || after.Status != mmail.StatusSent {
		t.Fatalf("expected StatusSent after worker delivery, got %+v err=%v", after, err)
	}
	id2, d2 := findMailpitBySubject(t, httpClient, apiBase, rendered.Subject)
	createdIDs = append(createdIDs, id2)
	if strings.Contains(d2.HTML, "<script>") || !strings.Contains(d2.HTML, "&lt;script&gt;") || !strings.Contains(d2.HTML, "<!DOCTYPE html>") || len(d2.Attachments) != 1 || len(d2.Inline) != 1 {
		t.Fatalf("unexpected E2E Mailpit detail: %+v", d2)
	}
}
