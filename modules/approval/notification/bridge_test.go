package notification_test

import (
	"context"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/approval"
	apntf "github.com/pangolin-framework/pangolin/modules/approval/notification"
	"github.com/pangolin-framework/pangolin/modules/notification"
	"github.com/pangolin-framework/pangolin/persistence/sqlite"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"path/filepath"
)

type memNtfStore struct{ msgs []notification.Message }

func (m *memNtfStore) InsertMessage(_ context.Context, msg notification.Message) error {
	m.msgs = append(m.msgs, msg)
	return nil
}
func (*memNtfStore) ListInbox(context.Context, scope.PrincipalRef, bool, int, int) ([]notification.Message, error) {
	return nil, nil
}
func (*memNtfStore) UnreadCount(context.Context, scope.PrincipalRef) (int64, error) { return 0, nil }
func (*memNtfStore) MarkRead(context.Context, scope.PrincipalRef, string, time.Time) error {
	return nil
}
func (*memNtfStore) MarkAllRead(context.Context, scope.PrincipalRef, time.Time) (int64, error) {
	return 0, nil
}
func (*memNtfStore) SetPreference(context.Context, scope.PrincipalRef, string, string, bool, time.Time) error {
	return nil
}
func (*memNtfStore) GetPreference(context.Context, scope.PrincipalRef, string, string) (bool, bool, error) {
	return false, false, nil
}

func TestNotifyTaskAssigned(t *testing.T) {
	res, err := sqlite.Open(sqlite.Config{Path: filepath.Join(t.TempDir(), "apntf.db"), MaxOpen: 1})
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
	aCtx, _ := sReg.Bind(context.Background(), scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"})
	st := &memNtfStore{}
	svc, _ := notification.NewService(st)
	if err := mgr.Within(aCtx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, func(uCtx context.Context) error {
		return apntf.NotifyTaskAssigned(uCtx, svc, approval.Task{RequestID: "apr-1", Stage: "mgr", Assignee: scope.PrincipalRef{Kind: "user", ID: "bob"}})
	}); err != nil {
		t.Fatal(err)
	}
	if len(st.msgs) != 1 || st.msgs[0].Category != "approval.task_assigned" {
		t.Fatalf("msgs = %+v", st.msgs)
	}
}
