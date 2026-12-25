// Package realtime bridges modules/notification with real-time push hubs so
// committed notifications push live cards and unread counts without coupling
// core modules/notification to modules/realtime.
package realtime

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/notification"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Broadcaster delivers a post-commit notification event to connected clients.
type Broadcaster interface {
	SendToPrincipal(ctx context.Context, owner scope.ScopeRef, recipient scope.PrincipalRef, event string, payload any) error
}

// PushAfterCommit emits a notification card and unread count update.
func PushAfterCommit(ctx context.Context, b Broadcaster, owner scope.ScopeRef, msg notification.Message, unread int64) error {
	if b == nil {
		return nil
	}
	return b.SendToPrincipal(ctx, owner, msg.Recipient, "notification.received", map[string]any{
		"message":      msg,
		"unread_count": unread,
	})
}
