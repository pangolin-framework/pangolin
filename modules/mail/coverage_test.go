package mail_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	mmail "github.com/pangolin-framework/pangolin/modules/mail"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/jobs"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func jobPayload(t *testing.T, deliveryID string, msg pmail.Message) jobs.Job {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"delivery_id": deliveryID, "message": msg})
	if err != nil {
		t.Fatal(err)
	}
	return jobs.Job{ID: "j_" + deliveryID, Type: mmail.JobTypeSendMail, Version: mmail.JobVersionSendMail, Payload: raw}
}

type failingMailer struct{ err error }

func (f failingMailer) Send(context.Context, pmail.Message) error { return f.err }

func TestMailServiceAndMemoryStoreCoverageEdges(t *testing.T) {
	if _, err := mmail.NewService(mmail.Config{MaxAttachmentBytes: -1}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := mmail.NewService(mmail.Config{MaxQueuedPayloadBytes: -1}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := mmail.NewService(mmail.Config{DefaultJobDeadline: -1}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}

	ctx := bindCtx("t1", "alice")
	other := bindCtx("t2", "bob")
	anon := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))
	ms := mmail.NewMemoryStore()

	// Missing scope errors on MemoryStore.
	if _, _, err := ms.Create(anon, mmail.DeliveryRecord{ID: "x"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := ms.GetByID(anon, "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := ms.GetByIdempotencyKey(anon, "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, found, err := ms.GetByIdempotencyKey(ctx, " "); err != nil || found {
		t.Fatalf("empty idem key: found=%v err=%v", found, err)
	}
	if _, err := ms.UpdateState(anon, "x", 1, mmail.StatusSent, 1, "", nil); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := ms.List(anon, mmail.ListDeliveriesRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}

	// Create, conflict, cross-tenant, sort asc, cursor unknown, past-offset, status filter.
	now := clk.Now()
	_, _, _ = ms.Create(ctx, mmail.DeliveryRecord{ID: "a1", Status: mmail.StatusQueued, CreatedAt: now})
	_, _, _ = ms.Create(ctx, mmail.DeliveryRecord{ID: "a2", Status: mmail.StatusFailed, CreatedAt: now.Add(time.Second)})
	if _, err := ms.GetByID(other, "a1"); !errors.Is(err, mmail.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := ms.UpdateState(other, "a1", 1, mmail.StatusSent, 1, "", nil); !errors.Is(err, mmail.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := ms.UpdateState(ctx, "a1", 99, mmail.StatusSent, 1, "", nil); !errors.Is(err, mmail.ErrConflict) {
		t.Fatal(err)
	}
	if _, err := ms.List(ctx, mmail.ListDeliveriesRequest{Status: mmail.StatusFailed, Page: paging.PageRequest{Sorts: []paging.SortField{{Field: "created_at", Desc: false}, {Field: "id", Desc: false}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ms.List(ctx, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Cursor: "missing"}}); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatal(err)
	}
	emptyPage, err := ms.List(ctx, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Offset: 99}})
	if err != nil || len(emptyPage.Items) != 0 {
		t.Fatalf("emptyPage = %+v err=%v", emptyPage, err)
	}

	// Service edge paths: failed sends, redacted error codes, payload too large, GetSettings, missing deps.
	auth := allowSet{mmail.PermissionSettingsRead: true, mmail.PermissionSettingsWrite: true, mmail.PermissionLogsRead: true, mmail.PermissionTestSend: true}
	setSvc := newSettingsSvc(t)
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"injection", pmail.ErrHeaderInjection},
		{"too_large", pmail.ErrTooLarge},
		{"unavailable", pmail.ErrTransportUnavailable},
		{"invalid", pmail.ErrInvalid},
		{"send_failed", errors.New("smtp 550")},
	} {
		s, _ := mmail.NewService(mmail.Config{Store: mmail.NewMemoryStore(), Settings: setSvc, StaticMailer: failingMailer{err: tc.err}, Clock: clk})
		rec, err := s.Send(ctx, pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Err", TextBody: "b"})
		if err == nil || rec.ID == "" {
			t.Fatalf("case %s expected send error, got rec=%+v err=%v", tc.name, rec, err)
		}
	}
	noDeps, _ := mmail.NewService(mmail.Config{Clock: clk})
	if _, err := noDeps.GetSettings(ctx, auth); err != nil {
		t.Fatal(err)
	}
	if _, err := noDeps.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := noDeps.ListDeliveries(ctx, auth, mmail.ListDeliveriesRequest{}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := noDeps.GetDelivery(ctx, auth, "id"); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := noDeps.Enqueue(ctx, mmail.EnqueueRequest{}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := noDeps.SendTest(ctx, auth, mmail.TestSendRequest{To: " "}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	// JobDefinition validate error paths + handle error path.
	jdef := noDeps.JobDefinition()
	if err := jdef.Validate(json.RawMessage(`{bad`)); err == nil {
		t.Fatal("expected JSON error")
	}
	if err := jdef.Validate(json.RawMessage(`{"delivery_id":"","message":{}}`)); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal("expected missing delivery_id")
	}
	if err := jdef.Handle(ctx, jobPayload(t, "d1", pmail.Message{})); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal("expected store required")
	}
	// Failing mailer in job handler updates record to failed.
	failSvc, _ := mmail.NewService(mmail.Config{Store: ms, Settings: setSvc, StaticMailer: failingMailer{err: errors.New("boom")}, Clock: clk})
	if err := failSvc.JobDefinition().Handle(ctx, jobPayload(t, "a1", pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "S", TextBody: "T"})); err == nil {
		t.Fatal("expected boom")
	}
	after, _ := ms.GetByID(ctx, "a1")
	if after.Status != mmail.StatusFailed || !strings.Contains(after.LastError, "MAIL_SEND_FAILED") {
		t.Fatalf("expected failed metadata, got %+v", after)
	}
	// Send with cancelled ctx / missing scope / invalid message.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := failSvc.Send(cctx, pmail.Message{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := failSvc.Send(anon, pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "S", TextBody: "T"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	// Send with GetSettings after UpdateSettings + bad factory.
	badFacSvc, _ := mmail.NewService(mmail.Config{Store: ms, Settings: setSvc, TransportFactory: &fakeFactory{failErr: errors.New("bad cfg")}, Clock: clk})
	host := "smtp.example.com"
	port := 587
	sec := pmail.SecuritySTARTTLS
	at := pmail.AuthNone
	_, _ = badFacSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{Host: &host, Port: &port, Security: &sec, AuthType: &at})
	if _, err := badFacSvc.GetSettings(ctx, auth); err != nil {
		t.Fatal(err)
	}
	if _, err := badFacSvc.Send(ctx, pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "S", TextBody: "T"}); err == nil {
		t.Fatal("expected factory error")
	}

	// Nil receiver guards and remaining Enqueue / UpdateSettings / authz branches.
	var nilSvc *mmail.Service
	if _, err := nilSvc.Send(ctx, pmail.Message{}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.Enqueue(ctx, mmail.EnqueueRequest{}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.GetSettings(ctx, auth); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.SendTest(ctx, auth, mmail.TestSendRequest{}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.ListDeliveries(ctx, auth, mmail.ListDeliveriesRequest{}); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.GetDelivery(ctx, auth, "x"); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := badFacSvc.UpdateSettings(anon, auth, mmail.UpdateSettingsInput{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := badFacSvc.ListDeliveries(anon, auth, mmail.ListDeliveriesRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := badFacSvc.GetDelivery(anon, auth, "x"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := badFacSvc.GetDelivery(ctx, auth, " "); !errors.Is(err, mmail.ErrInvalid) {
		t.Fatal(err)
	}
	// UpdateSettings invalid values trigger validation errors.
	badPort := 99999
	if _, err := badFacSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{Port: &badPort}); err == nil {
		t.Fatal("expected bad port error")
	}
	badSec := pmail.SecurityMode("ssl2")
	if _, err := badFacSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{Security: &badSec}); err == nil {
		t.Fatal("expected bad security error")
	}
	badAuth := pmail.AuthType("none2")
	if _, err := badFacSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{AuthType: &badAuth}); err == nil {
		t.Fatal("expected bad auth error")
	}
	badTimeout := -5
	if _, err := badFacSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{TimeoutSeconds: &badTimeout}); err == nil {
		t.Fatal("expected bad timeout error")
	}
	badFrom := "not-an-email"
	if _, err := badFacSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{DefaultFromAddress: &badFrom}); err == nil {
		t.Fatal("expected bad from error")
	}
	badReply := "not-an-email"
	if _, err := badFacSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{DefaultReplyTo: &badReply}); err == nil {
		t.Fatal("expected bad reply error")
	}
	badMax := int64(-1)
	if _, err := badFacSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{MaxAttachmentBytes: &badMax}); err == nil {
		t.Fatal("expected bad max bytes error")
	}
	badHost := "bad host"
	if _, err := badFacSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{Host: &badHost}); err == nil {
		t.Fatal("expected bad host error")
	}
	badUser := "u\r\n"
	if _, err := badFacSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{Username: &badUser}); err == nil {
		t.Fatal("expected bad user error")
	}
	badName := "n\n"
	if _, err := badFacSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{DefaultFromName: &badName}); err == nil {
		t.Fatal("expected bad name error")
	}
	// Enqueue missing scope & payload too large & bad deadline.
	tinySvc, _ := mmail.NewService(mmail.Config{Store: ms, Jobs: &fakeEnqueuer{}, MaxQueuedPayloadBytes: 32, Clock: clk})
	if _, err := tinySvc.Enqueue(anon, mmail.EnqueueRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: ":memory:", MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	mgr, err := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := tinySvc.Enqueue(txCtx, mmail.EnqueueRequest{
			Message: pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Too big", TextBody: strings.Repeat("x", 128)},
		}); !errors.Is(err, mmail.ErrPayloadTooLarge) {
			t.Fatalf("expected ErrPayloadTooLarge, got %v", err)
		}
		if _, err := tinySvc.Enqueue(txCtx, mmail.EnqueueRequest{
			Message:  pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Bad dl", TextBody: "x"},
			DueAt:    clk.Now().Add(time.Hour),
			Deadline: clk.Now(),
		}); !errors.Is(err, mmail.ErrInvalid) {
			t.Fatalf("expected ErrInvalid for bad deadline, got %v", err)
		}
		return nil
	})
	// handleQueuedDelivery with invalid message & missing transport factory.
	qStore := mmail.NewMemoryStore()
	_, _, _ = qStore.Create(ctx, mmail.DeliveryRecord{ID: "qbad", Status: mmail.StatusQueued})
	_, _, _ = qStore.Create(ctx, mmail.DeliveryRecord{ID: "qnotr", Status: mmail.StatusQueued})
	noTrSvc, _ := mmail.NewService(mmail.Config{Store: qStore, Settings: setSvc, Clock: clk})
	if err := noTrSvc.JobDefinition().Handle(ctx, jobPayload(t, "qbad", pmail.Message{From: "bad"})); err == nil {
		t.Fatal("expected invalid message error")
	}
	if err := noTrSvc.JobDefinition().Handle(ctx, jobPayload(t, "qnotr", pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "S", TextBody: "T"})); !errors.Is(err, pmail.ErrTransportUnavailable) {
		t.Fatalf("expected ErrTransportUnavailable, got %v", err)
	}
	// ResolveSettings non-JSON / validation checks on SettingDefinitions.
	for _, d := range mmail.SettingDefinitions() {
		switch d.Key {
		case mmail.SettingSMTPPort:
			_ = d.Validate(json.RawMessage(`"x"`))
		case mmail.SettingSMTPSecurity, mmail.SettingSMTPAuthType, mmail.SettingDefaultFromAddress, mmail.SettingSMTPHost, mmail.SettingSMTPPassword:
			_ = d.Validate(json.RawMessage(`123`))
		case mmail.SettingAllowInsecureAuth:
			_ = d.Validate(json.RawMessage(`"nope"`))
		case mmail.SettingSMTPTimeoutSeconds, mmail.SettingMaxAttachmentBytes:
			_ = d.Validate(json.RawMessage(`"nope"`))
		}
	}
	// Idempotency key hit on Send returns existing sent record before dialing.
	hitStore := mmail.NewMemoryStore()
	_, _, _ = hitStore.Create(ctx, mmail.DeliveryRecord{ID: "sent_1", IdempotencyKey: "k-hit", Status: mmail.StatusSent})
	hitSvc, _ := mmail.NewService(mmail.Config{Store: hitStore, Settings: setSvc, StaticMailer: failingMailer{err: errors.New("must not call")}, Clock: clk})
	gotHit, err := hitSvc.Send(ctx, pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "S", TextBody: "T", IdempotencyKey: "k-hit"})
	if err != nil || gotHit.ID != "sent_1" {
		t.Fatalf("idempotent hit: %+v err=%v", gotHit, err)
	}
	// Enqueue & handleQueuedDelivery with already-sent record is a no-op.
	if err := hitSvc.JobDefinition().Handle(ctx, jobPayload(t, "sent_1", pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "S", TextBody: "T"})); err != nil {
		t.Fatalf("already sent job handle: %v", err)
	}
	// Validate UpdateSettings with all optional fields cleared / empty password preserved.
	emptyStr := ""
	if _, err := badFacSvc.UpdateSettings(ctx, auth, mmail.UpdateSettingsInput{DefaultFromAddress: &emptyStr, DefaultReplyTo: &emptyStr, Password: &emptyStr}); err != nil {
		t.Fatal(err)
	}

	// MemoryStore.List edge cases: unknown sort, cross-tenant empty, ascending created_at, equal CreatedAt tie-breaks.
	if _, err := ms.List(ctx, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Sorts: []paging.SortField{{Field: "unknown"}}}}); err == nil {
		t.Fatal("expected error for unknown sort field")
	}
	otherPage, err := ms.List(other, mmail.ListDeliveriesRequest{})
	if err != nil || len(otherPage.Items) != 0 {
		t.Fatalf("cross-tenant list = %+v err=%v", otherPage, err)
	}
	ascPage, err := ms.List(ctx, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Sorts: []paging.SortField{{Field: "created_at", Desc: false}}}})
	if err != nil || len(ascPage.Items) < 2 || ascPage.Items[0].ID != "a1" {
		t.Fatalf("ascending list = %+v err=%v", ascPage, err)
	}
	tieAt := now.Add(2 * time.Second)
	_, _, _ = ms.Create(ctx, mmail.DeliveryRecord{ID: "a3", Status: mmail.StatusQueued, CreatedAt: tieAt})
	_, _, _ = ms.Create(ctx, mmail.DeliveryRecord{ID: "a4", Status: mmail.StatusQueued, CreatedAt: tieAt})
	tieAsc, err := ms.List(ctx, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Sorts: []paging.SortField{{Field: "created_at", Desc: false}, {Field: "id", Desc: false}}}})
	if err != nil || len(tieAsc.Items) != 4 || tieAsc.Items[2].ID != "a3" || tieAsc.Items[3].ID != "a4" {
		t.Fatalf("tie ascending list = %+v err=%v", tieAsc, err)
	}
	tieFallback, err := ms.List(ctx, mmail.ListDeliveriesRequest{Page: paging.PageRequest{Sorts: []paging.SortField{{Field: "created_at", Desc: true}}}})
	if err != nil || len(tieFallback.Items) != 4 || tieFallback.Items[0].ID != "a4" || tieFallback.Items[1].ID != "a3" {
		t.Fatalf("tie fallback list = %+v err=%v", tieFallback, err)
	}

	// Service edge cases: missing recipients, missing delivery ID in job handler, nil Store with StaticMailer.
	if _, err := failSvc.Send(ctx, pmail.Message{From: "a@example.com", Subject: "NoTo", TextBody: "T"}); !errors.Is(err, pmail.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for missing To, got %v", err)
	}
	if err := failSvc.JobDefinition().Handle(ctx, jobPayload(t, "missing-delivery-id", pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "S", TextBody: "T"})); !errors.Is(err, mmail.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing delivery, got %v", err)
	}
	memMailer := pmail.NewMemoryMailer()
	storelessSvc, err := mmail.NewService(mmail.Config{StaticMailer: memMailer, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storelessSvc.Send(ctx, pmail.Message{From: "a@example.com", To: []string{"b@example.com"}, Subject: "Storeless", TextBody: "Hi"}); err != nil {
		t.Fatalf("storeless Send: %v", err)
	}
	if len(memMailer.Sent()) != 1 {
		t.Fatalf("expected 1 sent message, got %d", len(memMailer.Sent()))
	}
}
