package mailtemplate_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	mmt "github.com/pangolin-framework/pangolin/modules/mailtemplate"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	pmail "github.com/pangolin-framework/pangolin/platform/mail"
	pmt "github.com/pangolin-framework/pangolin/platform/mailtemplate"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestMailTemplateServiceCoverageEdges(t *testing.T) {
	reg, err := pmt.NewRegistry(
		pmt.Definition{Name: "t1", DisplayName: "One", Layout: pmt.StandardLayoutName, DefaultSubject: "S {{.Name}}", DefaultText: "T {{.Name}}", SampleData: map[string]any{"Name": "A"}},
		pmt.Definition{Name: "t2", DisplayName: "Two", Layout: pmt.StandardLayoutName, DefaultSubject: "S2", DefaultText: "T2"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mmt.NewService(mmt.Config{Registry: reg, CacheTTL: -time.Second}); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	ms := mmt.NewMemoryStore()
	ctx := bindCtx("t1", "alice")
	anon := context.Background()
	auth := allowSet{mmt.PermissionRead: true, mmt.PermissionWrite: true, mmt.PermissionPreview: true, mmt.PermissionTestSend: true}

	// MemoryStore missing scope, conflict, delete missing.
	if _, _, err := ms.Get(anon, mmt.KindTemplate, "t1", "en"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := ms.Upsert(anon, mmt.OverrideRecord{}, 0); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := ms.Upsert(ctx, mmt.OverrideRecord{Kind: mmt.KindTemplate, Name: "t1", Locale: "en"}, 5); !errors.Is(err, mmt.ErrConflict) {
		t.Fatal(err)
	}
	if err := ms.Delete(anon, mmt.KindTemplate, "t1", "en"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := ms.Delete(ctx, mmt.KindTemplate, "t1", "en"); !errors.Is(err, mmt.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := ms.ListForName(anon, mmt.KindTemplate, "t1"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}

	// Service without store/sender error paths.
	bare, _ := mmt.NewService(mmt.Config{Registry: reg, Clock: clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))})
	if _, err := bare.UpsertOverride(ctx, auth, mmt.UpsertOverrideRequest{}); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if err := bare.DeleteOverride(ctx, auth, mmt.KindTemplate, "t1", "en"); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := bare.SendTest(ctx, auth, mmt.SendTestRequest{Name: "t1", To: "a@b.com"}); !errors.Is(err, pmail.ErrTransportUnavailable) {
		t.Fatal(err)
	}

	// ListDefinitions cursor, past offset, and filter.
	p1, err := bare.ListDefinitions(ctx, auth, mmt.ListDefinitionsRequest{Page: paging.PageRequest{Limit: 1}})
	if err != nil || !p1.HasMore {
		t.Fatalf("p1=%+v err=%v", p1, err)
	}
	p2, err := bare.ListDefinitions(ctx, auth, mmt.ListDefinitionsRequest{Page: paging.PageRequest{Limit: 1, Cursor: p1.NextCursor}})
	if err != nil || len(p2.Items) != 1 {
		t.Fatalf("p2=%+v err=%v", p2, err)
	}
	if _, err := bare.ListDefinitions(ctx, auth, mmt.ListDefinitionsRequest{Page: paging.PageRequest{Cursor: "missing"}}); !errors.Is(err, paging.ErrCursorInvalid) {
		t.Fatal(err)
	}
	if pEmpty, err := bare.ListDefinitions(ctx, auth, mmt.ListDefinitionsRequest{Page: paging.PageRequest{Offset: 99}}); err != nil || len(pEmpty.Items) != 0 {
		t.Fatalf("pEmpty=%+v err=%v", pEmpty, err)
	}
	if _, err := bare.GetTemplate(ctx, auth, "missing", "en"); !errors.Is(err, pmt.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := bare.Preview(ctx, auth, mmt.PreviewRequest{Name: "missing"}); !errors.Is(err, pmt.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := bare.Preview(ctx, auth, mmt.PreviewRequest{Name: "t1", Locale: "en"}); err != nil {
		t.Fatal(err)
	}

	// SendTest draft + missing recipient + unknown template.
	mm := pmail.NewMemoryMailer()
	withSender, _ := mmt.NewService(mmt.Config{Registry: reg, Store: ms, Sender: mm, DefaultFrom: "noreply@example.com", Clock: clock.NewFake(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC))})
	if _, err := withSender.SendTest(ctx, auth, mmt.SendTestRequest{Name: "t1", To: " "}); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := withSender.SendTest(ctx, auth, mmt.SendTestRequest{Name: "missing", To: "a@b.com"}); !errors.Is(err, pmt.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := withSender.SendTest(ctx, auth, mmt.SendTestRequest{Name: "t1", To: "a@b.com", Subject: "Draft {{.Name}}", TextBody: "Hi {{.Name}}"}); err != nil {
		t.Fatal(err)
	}

	// Nil receiver guards and missing scope paths.
	var nilSvc *mmt.Service
	if nilSvc.Engine() != nil {
		t.Fatal("expected nil engine")
	}
	if _, err := nilSvc.Render(ctx, pmt.RenderRequest{}); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.ListDefinitions(ctx, auth, mmt.ListDefinitionsRequest{}); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.ListLayouts(ctx, auth); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.GetTemplate(ctx, auth, "t1", "en"); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.GetLayout(ctx, auth, pmt.StandardLayoutName, "en"); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.UpsertOverride(ctx, auth, mmt.UpsertOverrideRequest{}); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if err := nilSvc.DeleteOverride(ctx, auth, mmt.KindTemplate, "t1", "en"); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.Preview(ctx, auth, mmt.PreviewRequest{}); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := nilSvc.SendTest(ctx, auth, mmt.SendTestRequest{}); !errors.Is(err, mmt.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := withSender.ListDefinitions(anon, auth, mmt.ListDefinitionsRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := withSender.ListLayouts(ctx, allowSet{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := withSender.GetTemplate(anon, auth, "t1", "en"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := withSender.GetLayout(anon, auth, pmt.StandardLayoutName, "en"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := withSender.GetLayout(ctx, allowSet{}, pmt.StandardLayoutName, "en"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := withSender.UpsertOverride(anon, auth, mmt.UpsertOverrideRequest{}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if err := withSender.DeleteOverride(anon, auth, mmt.KindTemplate, "t1", "en"); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := withSender.Preview(anon, auth, mmt.PreviewRequest{Name: "t1"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	// ListDefinitions with HasOverride=false and non-matching search.
	hasOvFalse := false
	pNoOv, err := withSender.ListDefinitions(ctx, auth, mmt.ListDefinitionsRequest{HasOverride: &hasOvFalse, Search: "zzz"})
	if err != nil || len(pNoOv.Items) != 0 {
		t.Fatalf("pNoOv=%+v err=%v", pNoOv, err)
	}
	// SendTest with saved template.
	if _, err := withSender.SendTest(ctx, auth, mmt.SendTestRequest{Name: "t1", To: "saved@b.com", Locale: "en"}); err != nil {
		t.Fatal(err)
	}
	// UpsertOverride / DeleteOverride validation edges inside UOW.
	svc, mgr, _, _, cleanup := setupService(t)
	defer cleanup()
	if err := mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if _, err := svc.UpsertOverride(txCtx, auth, mmt.UpsertOverrideRequest{Kind: mmt.KindTemplate, Name: "../bad", Locale: "en"}); !errors.Is(err, mmt.ErrInvalid) {
			t.Fatalf("bad name: %v", err)
		}
		if _, err := svc.UpsertOverride(txCtx, auth, mmt.UpsertOverrideRequest{Kind: mmt.KindTemplate, Name: "missing", Locale: "en", Subject: "S", TextBody: "T"}); !errors.Is(err, pmt.ErrNotFound) {
			t.Fatalf("missing tpl: %v", err)
		}
		if _, err := svc.UpsertOverride(txCtx, auth, mmt.UpsertOverrideRequest{Kind: mmt.KindLayout, Name: "missing", Locale: "en", TextBody: "T"}); !errors.Is(err, pmt.ErrNotFound) {
			t.Fatalf("missing layout: %v", err)
		}
		if _, err := svc.UpsertOverride(txCtx, auth, mmt.UpsertOverrideRequest{Kind: mmt.KindLayout, Name: pmt.StandardLayoutName, Locale: "en", TextBody: "{{template \"x\"}}"}); !errors.Is(err, pmt.ErrUnsafeTemplate) {
			t.Fatalf("unsafe layout: %v", err)
		}
		if _, err := svc.UpsertOverride(txCtx, auth, mmt.UpsertOverrideRequest{Kind: "weird", Name: "welcome", Locale: "en"}); !errors.Is(err, mmt.ErrInvalid) {
			t.Fatalf("bad kind: %v", err)
		}
		if err := svc.DeleteOverride(txCtx, auth, "weird", "welcome", "en"); !errors.Is(err, mmt.ErrInvalid) {
			t.Fatalf("delete bad kind: %v", err)
		}
		if err := svc.DeleteOverride(txCtx, auth, mmt.KindTemplate, " ", " "); !errors.Is(err, mmt.ErrInvalid) {
			t.Fatalf("delete blank: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
