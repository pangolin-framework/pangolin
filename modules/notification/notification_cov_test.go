package notification_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/notification"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type spyExtDisp struct{ channels []string }

func (d *spyExtDisp) Enqueue(_ context.Context, ch string, _ notification.Message, _ string) error {
	d.channels = append(d.channels, ch)
	return nil
}

type fakeNtfStore struct {
	prefs map[string]bool
	msgs  []notification.Message
}

func (f *fakeNtfStore) InsertMessage(_ context.Context, m notification.Message) error {
	f.msgs = append(f.msgs, m)
	return nil
}
func (f *fakeNtfStore) ListInbox(context.Context, scope.PrincipalRef, bool, int, int) ([]notification.Message, error) {
	return f.msgs, nil
}
func (f *fakeNtfStore) UnreadCount(context.Context, scope.PrincipalRef) (int64, error) {
	return int64(len(f.msgs)), nil
}
func (*fakeNtfStore) MarkRead(context.Context, scope.PrincipalRef, string, time.Time) error {
	return nil
}
func (*fakeNtfStore) MarkAllRead(context.Context, scope.PrincipalRef, time.Time) (int64, error) {
	return 1, nil
}
func (f *fakeNtfStore) SetPreference(_ context.Context, _ scope.PrincipalRef, cat, ch string, en bool, _ time.Time) error {
	f.prefs[cat+":"+ch] = en
	return nil
}
func (f *fakeNtfStore) GetPreference(_ context.Context, _ scope.PrincipalRef, cat, ch string) (bool, bool, error) {
	v, ok := f.prefs[cat+":"+ch]
	return v, ok, nil
}

func TestNotificationServiceAndWebhookCoverage(t *testing.T) {
	ctx := context.Background()
	if _, err := notification.NewService(nil); !errors.Is(err, notification.ErrInvalid) {
		t.Fatal(err)
	}
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "ntf_cov.db"), MaxOpen: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Pool().Close()
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout: 5 * time.Second, CleanupTimeout: 2 * time.Second, HookTimeout: 2 * time.Second,
		MaxRequiresNewDepth: 2, DefaultIsolation: uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t1", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	st := &fakeNtfStore{prefs: map[string]bool{}}
	disp := &spyExtDisp{}
	svc, err := notification.NewService(st,
		notification.WithExternalDispatcher(disp),
		notification.WithCategories(
			notification.CategoryDefinition{Name: "sec.alert", Mandatory: true, DefaultChannels: []string{notification.ChannelInApp, notification.ChannelEmail}},
			notification.CategoryDefinition{Name: "news"},
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetPreference(aCtx, alice, "sec.alert", notification.ChannelEmail, false); !errors.Is(err, notification.ErrInvalid) {
		t.Fatal("mandatory opt-out must fail")
	}
	if err := svc.SetPreference(aCtx, alice, "news", notification.ChannelInApp, false); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		_, chs, pErr := svc.Publish(uCtx, notification.PublishRequest{Recipient: alice, Category: "sec.alert", Title: "Alert"})
		if pErr != nil || len(chs) != 2 {
			t.Fatalf("Publish mandatory = (%v, %v)", chs, pErr)
		}
		_, chs2, pErr2 := svc.Publish(uCtx, notification.PublishRequest{Recipient: alice, Category: "news", Title: "OptedOut"})
		if pErr2 != nil || len(chs2) != 0 {
			t.Fatalf("Publish opted-out = (%v, %v)", chs2, pErr2)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if msgs, err := svc.ListInbox(aCtx, alice, false, 10, 0); err != nil || len(msgs) != 1 {
		t.Fatal(err)
	}
	if cnt, err := svc.UnreadCount(aCtx, alice); err != nil || cnt != 1 {
		t.Fatal(err)
	}
	if err := svc.MarkRead(aCtx, alice, "m1"); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.MarkAllRead(aCtx, alice); err != nil || n != 1 {
		t.Fatal(err)
	}
	// SendIMWebhook happy & non-2xx & nil guards.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	if err := notification.SendIMWebhook(ctx, nil, srv.URL, notification.Message{}); !errors.Is(err, notification.ErrInvalid) {
		t.Fatal(err)
	}
	if err := notification.SendIMWebhook(ctx, srv.Client(), srv.URL+"/ok", notification.Message{Title: "Hi"}); err != nil {
		t.Fatal(err)
	}
	if err := notification.SendIMWebhook(ctx, srv.Client(), srv.URL+"/fail", notification.Message{Title: "Hi"}); !errors.Is(err, notification.ErrInvalid) {
		t.Fatal(err)
	}
	if err := notification.SendIMWebhook(ctx, srv.Client(), "://bad-url", notification.Message{Title: "Hi"}); err == nil {
		t.Fatal("bad url should fail")
	}
	// Publish & SetPreference validation guardrails.
	if _, _, err := svc.Publish(ctx, notification.PublishRequest{}); !errors.Is(err, notification.ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := svc.Publish(ctx, notification.PublishRequest{Recipient: alice, Category: "c", Title: "t"}); !errors.Is(err, scope.ErrDenied) {
		t.Fatal(err)
	}
	if _, _, err := svc.Publish(aCtx, notification.PublishRequest{Recipient: alice, Category: "c", Title: "t"}); err == nil {
		t.Fatal("Publish outside UOW should fail")
	}
	if err := svc.SetPreference(aCtx, alice, "", "in_app", true); !errors.Is(err, notification.ErrInvalid) {
		t.Fatal(err)
	}
}
