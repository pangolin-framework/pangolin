// Package organization bridges modules/sharelink and modules/organization so
// non-members (same-tenant members of other orgs or allowed anonymous guests)
// presenting valid share tokens receive a restricted delegated organization
// ScopeBinding limited exclusively to the shared resource and action.
package organization

import (
	"context"
	"strings"

	"github.com/pangolin-framework/pangolin/modules/sharelink"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// ResolveDelegatedScope verifies one or more share grants on the same request.
// Conflicting grants across different organization scopes fail closed with
// sharelink.ErrScopeConflict (HTTP 400).
func ResolveDelegatedScope(ctx context.Context, grants []sharelink.Grant) (scope.ScopeBinding, error) {
	if ctx == nil || len(grants) == 0 {
		return scope.ScopeBinding{}, sharelink.ErrNotFound
	}
	owner := grants[0].Owner
	if err := scope.Validate(owner); err != nil {
		return scope.ScopeBinding{}, err
	}
	for _, g := range grants[1:] {
		if g.Owner != owner {
			return scope.ScopeBinding{}, sharelink.ErrScopeConflict
		}
	}
	principal := scope.PrincipalRef{Kind: scope.PrincipalAnonymous, ID: scope.PrincipalAnonymous}
	if b, ok := scope.Current(ctx); ok && b.Principal.ID != "" {
		principal = b.Principal
	}
	ids := make([]string, len(grants))
	for i, g := range grants {
		ids[i] = g.LinkID
	}
	return scope.ScopeBinding{
		Ref:               owner,
		Principal:         principal,
		AuthorityRevision: "share-delegated:" + strings.Join(ids, ","),
	}, nil
}
