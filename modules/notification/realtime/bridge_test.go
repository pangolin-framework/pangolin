package realtime_test

import (
	"context"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/notification"
	nrt "github.com/pangolin-framework/pangolin/modules/notification/realtime"
	"github.com/pangolin-framework/pangolin/security/scope"
)

type spyBroadcaster struct {
	event string
	owner scope.ScopeRef
	rcpt  scope.PrincipalRef
}

func (s *spyBroadcaster) SendToPrincipal(_ context.Context, owner scope.ScopeRef, rcpt scope.PrincipalRef, event string, _ any) error {
	s.owner, s.rcpt, s.event = owner, rcpt, event
	return nil
}

func TestPushAfterCommit(t *testing.T) {
	ctx := context.Background()
	if err := nrt.PushAfterCommit(ctx, nil, scope.ScopeRef{}, notification.Message{}, 0); err != nil {
		t.Fatal(err)
	}
	spy := &spyBroadcaster{}
	owner := scope.ScopeRef{TenantID: "t1", Kind: "tenant", ID: "t1"}
	rcpt := scope.PrincipalRef{Kind: "user", ID: "alice"}
	if err := nrt.PushAfterCommit(ctx, spy, owner, notification.Message{ID: "m1", Recipient: rcpt}, 3); err != nil {
		t.Fatal(err)
	}
	if spy.event != "notification.received" || spy.owner != owner || spy.rcpt != rcpt {
		t.Fatalf("unexpected broadcast: %+v", spy)
	}
}
