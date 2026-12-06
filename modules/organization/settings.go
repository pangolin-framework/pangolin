package organization

import (
	"context"
	"errors"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Parent implements the neutral Settings ancestry Port using current authority.
// Inherited product configuration never grants access to Enterprise content.
func (s *Store) Parent(ctx context.Context, b scope.ScopeBinding) (scope.ScopeRef, bool, error) {
	current, ok := scope.Current(ctx)
	if !ok || current != b || b.Ref.Kind != "org.organization" {
		return scope.ScopeRef{}, false, scope.ErrDenied
	}
	var snapshot Snapshot
	var err error
	uowErr := uow.Check(ctx, false)
	if uowErr == nil {
		snapshot, err = s.verify(b)
	} else {
		if !errors.Is(uowErr, uow.ErrRequired) {
			return scope.ScopeRef{}, false, uowErr
		}
		if _, err = s.verify(b); err != nil {
			return scope.ScopeRef{}, false, err
		}
		snapshot, err = s.snapshot(ctx, b.Principal, b.Ref)
		if err == nil && s.sign(snapshot) != b.AuthorityRevision {
			return scope.ScopeRef{}, false, scope.ErrDenied
		}
	}
	if err != nil {
		return scope.ScopeRef{}, false, err
	}
	if snapshot.ParentID == "" {
		return scope.ScopeRef{}, false, nil
	}
	return scope.ScopeRef{TenantID: b.Ref.TenantID, Kind: "org.enterprise", ID: snapshot.ParentID}, true, nil
}
