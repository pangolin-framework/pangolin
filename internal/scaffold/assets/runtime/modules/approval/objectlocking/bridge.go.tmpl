// Package objectlocking bridges modules/approval and modules/objectlocking so
// submitted documents can be locked during review and unlocked upon completion.
package objectlocking

import (
	"context"
	"time"

	ol "github.com/pangolin-framework/pangolin/modules/objectlocking"
)

func LockForApproval(ctx context.Context, locks *ol.Service, resourceType, resourceID string, ttl time.Duration) (ol.Lock, string, error) {
	return locks.Acquire(ctx, ol.Target{ObjectType: resourceType, ObjectID: resourceID}, ttl, "pending approval")
}

func UnlockAfterApproval(ctx context.Context, locks *ol.Service, resourceType, resourceID, rawToken string) error {
	return locks.Release(ctx, ol.Target{ObjectType: resourceType, ObjectID: resourceID}, rawToken)
}
