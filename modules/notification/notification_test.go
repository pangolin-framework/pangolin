package notification_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/notification"
	ndb "github.com/pangolin-framework/pangolin/modules/notification/database"
	nrt "github.com/pangolin-framework/pangolin/modules/notification/realtime"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type recDispatcher struct{ ids []string }

func (d *recDispatcher) Enqueue(_ context.Context, _ string, _ notification.Message, deliveryID string) error {
	d.ids = append(d.ids, deliveryID)
	return nil
}

type stubBroadcaster struct{ events int }

func (b *stubBroadcaster) SendToPrincipal(context.Context, scope.ScopeRef, scope.PrincipalRef, string, any) error {
	b.events++
	return nil
}

func TestNotificationInboxPreferencesMandatoryAndRollback(t *testing.T) {
	ctx := context.Background()
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "notif.db"), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	db := res.Pool()
	t.Cleanup(func() { _ = db.Close() })

	runner, err := migration.New(db, dbport.SQLiteDialect, migration.JoinFS(map[string]fs.FS{
		"n": ndb.MigrationsFor(dbport.EngineSQLite),
	}), 4960007, 5000000)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{{Module: "n", Directory: "n"}}); err != nil {
		t.Fatal(err)
	}
	store, err := ndb.NewStore(db, dbport.SQLiteDialect)
	if err != nil {
		t.Fatal(err)
	}
	disp := &recDispatcher{}
	clk := clock.NewFake(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	svc, err := notification.NewService(store,
		notification.WithClock(clk),
		notification.WithExternalDispatcher(disp),
		notification.WithCategories(
			notification.CategoryDefinition{Name: "security.mfa", Mandatory: true, DefaultChannels: []string{notification.ChannelInApp, notification.ChannelEmail}},
			notification.CategoryDefinition{Name: "billing.digest", DefaultChannels: []string{notification.ChannelInApp, notification.ChannelEmail}},
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := uow.NewManager(res, uow.DefaultOptions{
		DefaultTimeout:      5 * time.Second,
		CleanupTimeout:      2 * time.Second,
		HookTimeout:         2 * time.Second,
		MaxRequiresNewDepth: 2,
		DefaultIsolation:    uow.Serializable,
	})
	idFn := func(context.Context) (scope.PrincipalRef, string, bool) {
		return scope.PrincipalRef{Kind: "user", ID: "alice"}, "t-alpha", true
	}
	sReg, _ := scope.NewRegistry(idFn, scope.TenantScopeProvider{Identity: idFn})
	aCtx, _ := sReg.Bind(ctx, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	// Mandatory category cannot be opted out.
	if err := svc.SetPreference(aCtx, alice, "security.mfa", notification.ChannelEmail, false); !errors.Is(err, notification.ErrInvalid) {
		t.Fatalf("mandatory opt-out = %v, want ErrInvalid", err)
	}
	// Opt out of billing email, publish both.
	err = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		if err := svc.SetPreference(txCtx, alice, "billing.digest", notification.ChannelEmail, false); err != nil {
			return err
		}
		_, ch1, err := svc.Publish(txCtx, notification.PublishRequest{Recipient: alice, Category: "billing.digest", Title: "Digest"})
		if err != nil || !slices.Equal(ch1, []string{notification.ChannelInApp}) {
			t.Fatalf("billing channels = (%v, %v)", ch1, err)
		}
		msg, ch2, err := svc.Publish(txCtx, notification.PublishRequest{Recipient: alice, Category: "security.mfa", Title: "MFA changed"})
		if err != nil || len(ch2) != 2 {
			t.Fatalf("mfa channels = (%v, %v)", ch2, err)
		}
		if err := svc.MarkRead(txCtx, alice, msg.ID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if unread, err := svc.UnreadCount(aCtx, alice); err != nil || unread != 1 {
		t.Fatalf("UnreadCount = (%d, %v), want 1", unread, err)
	}
	if list, err := svc.ListInbox(aCtx, alice, true, 10, 0); err != nil || len(list) != 1 {
		t.Fatalf("ListInbox(unreadOnly) = (%d, %v)", len(list), err)
	}
	err = mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(txCtx context.Context) error {
		n, err := svc.MarkAllRead(txCtx, alice)
		if err != nil || n != 1 {
			t.Fatalf("MarkAllRead = (%d, %v)", n, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// IM webhook sender & realtime bridge smoke.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	if err := notification.SendIMWebhook(ctx, srv.Client(), srv.URL, notification.Message{Title: "T", Summary: "S"}); err != nil {
		t.Fatal(err)
	}
	sb := &stubBroadcaster{}
	if err := nrt.PushAfterCommit(ctx, sb, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"}, notification.Message{Recipient: alice}, 0); err != nil || sb.events != 1 {
		t.Fatalf("PushAfterCommit = (%v, %d)", err, sb.events)
	}
}
