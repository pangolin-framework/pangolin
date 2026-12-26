// Package objectlocking bridges modules/objectversioning and modules/objectlocking
// without coupling either core module. CheckInAndCommit atomically commits a new
// snapshot version and releases the checkout edit lock inside one writable UOW.
package objectlocking

import (
	"context"
	"errors"

	ol "github.com/pangolin-framework/pangolin/modules/objectlocking"
	ov "github.com/pangolin-framework/pangolin/modules/objectversioning"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

var ErrInvalid = errors.New("OBJECTVERSIONING_LOCKING_INVALID")

// Bridge coordinates object locking with object versioning.
type Bridge struct {
	Versions *ov.Service
	Locks    *ol.Service
}

// NewBridge validates both services and returns a Bridge.
func NewBridge(versions *ov.Service, locks *ol.Service) (*Bridge, error) {
	if versions == nil || locks == nil {
		return nil, ErrInvalid
	}
	return &Bridge{Versions: versions, Locks: locks}, nil
}

// Commit verifies the checkout lock before creating a version snapshot.
func (b *Bridge) Commit(ctx context.Context, req ov.CommitRequest, rawLockToken string) (ov.Version, bool, error) {
	if b == nil {
		return ov.Version{}, false, ErrInvalid
	}
	if err := b.Locks.VerifyWrite(ctx, ol.Target{ObjectType: req.ObjectType, ObjectID: req.ObjectID}, rawLockToken); err != nil {
		return ov.Version{}, false, err
	}
	return b.Versions.Commit(ctx, req)
}

// CheckInAndCommit atomically verifies the checkout lock, commits a snapshot,
// and releases the lock inside the caller's active writable UOW.
func (b *Bridge) CheckInAndCommit(ctx context.Context, req ov.CommitRequest, rawLockToken string) (ov.Version, bool, error) {
	if b == nil {
		return ov.Version{}, false, ErrInvalid
	}
	if err := uow.Check(ctx, true); err != nil {
		return ov.Version{}, false, err
	}
	target := ol.Target{ObjectType: req.ObjectType, ObjectID: req.ObjectID}
	if err := b.Locks.VerifyWrite(ctx, target, rawLockToken); err != nil {
		return ov.Version{}, false, err
	}
	ver, created, err := b.Versions.Commit(ctx, req)
	if err != nil {
		return ov.Version{}, false, err
	}
	if rawLockToken != "" {
		if err := b.Locks.Release(ctx, target, rawLockToken); err != nil {
			return ov.Version{}, false, err
		}
	}
	return ver, created, nil
}
