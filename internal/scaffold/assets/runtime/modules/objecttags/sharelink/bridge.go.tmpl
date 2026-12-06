// Package sharelink is the independent bridge module connecting
// modules/objecttags with modules/sharelink. When not imported, objecttags has
// zero awareness of share links and resolves only DataAccessScope. When wired,
// requests carrying a valid sharelink.Grant expand ReadSource to include
// CrossBoundaryAccessScope for shareable object types while keeping objecttags
// view permissions strictly decoupled.
package sharelink

import (
	"context"
	"slices"
	"strings"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/modules/objecttags"
	sl "github.com/pangolin-framework/pangolin/modules/sharelink"
	"github.com/pangolin-framework/pangolin/security/scope"
)

var grantVar = ambient.New[sl.Grant]()

// WithGrant attaches a verified sharelink.Grant onto ctx via an immutable
// ambient chain so objecttags visibility checks can recognize cross-boundary
// shared access without leaking raw tokens.
func WithGrant(ctx context.Context, grant sl.Grant) context.Context {
	return grantVar.With(ctx, grant)
}

// CurrentGrant returns the verified sharelink.Grant carried on ctx, if any.
func CurrentGrant(ctx context.Context) (sl.Grant, bool) {
	return grantVar.Current(ctx)
}

func isAllowedReadAction(action string) bool {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "read", "view", "list":
		return true
	default:
		return false
	}
}

// Bridge implements objecttags.ReadSourceResolver and wraps TaggableSpec
// VisibleFilters to safely union DataAccessScope and CrossBoundaryAccessScope.
type Bridge struct {
	shareableTypes map[string]bool
	service        *sl.Service
}

// NewBridge creates an objecttags × sharelink bridge enabled for shareableTypes.
func NewBridge(svc *sl.Service, shareableTypes ...string) (*Bridge, error) {
	if svc == nil {
		return nil, objecttags.ErrInvalid
	}
	allowed := make(map[string]bool, len(shareableTypes))
	for _, t := range shareableTypes {
		if trimmed := strings.TrimSpace(t); trimmed != "" {
			allowed[trimmed] = true
		}
	}
	return &Bridge{shareableTypes: allowed, service: svc}, nil
}

// RedeemAndAttach validates rawToken for action using modules/sharelink.Service
// and attaches the resulting Grant to ctx.
func (b *Bridge) RedeemAndAttach(ctx context.Context, rawToken, action string) (context.Context, sl.Grant, error) {
	if b == nil || b.service == nil {
		return ctx, sl.Grant{}, objecttags.ErrInvalid
	}
	grant, err := b.service.Redeem(ctx, rawToken, action)
	if err != nil {
		return ctx, sl.Grant{}, err
	}
	return WithGrant(ctx, grant), grant, nil
}

// ResolveReadSource returns DataAccessScope | CrossBoundaryAccessScope when
// objectType is shareable and ctx carries a verified read/view/list Grant
// matching both objectType and the active scope owner.
func (b *Bridge) ResolveReadSource(ctx context.Context, objectType string) (objecttags.ReadSource, error) {
	rs := objecttags.DataAccessScope
	ot := strings.TrimSpace(objectType)
	if b == nil || !b.shareableTypes[ot] {
		return rs, nil
	}
	binding, hasScope := scope.Current(ctx)
	if !hasScope {
		return rs, nil
	}
	if grant, ok := CurrentGrant(ctx); ok &&
		grant.ResourceType == ot &&
		grant.Owner == binding.Ref &&
		isAllowedReadAction(grant.Action) {
		rs |= objecttags.CrossBoundaryAccessScope
	}
	return rs, nil
}

// WrapVisibleFilter wraps an application's internal VisibleFilter so that when
// CrossBoundaryAccessScope is enabled in req.ReadSource and ctx holds a verified
// read/view/list Grant matching req.Owner and req.ObjectType, the granted
// ResourceID is unioned into the visible IDs (without widening any other object).
func (b *Bridge) WrapVisibleFilter(base func(context.Context, objecttags.VisibilityRequest) ([]string, error)) func(context.Context, objecttags.VisibilityRequest) ([]string, error) {
	return func(ctx context.Context, req objecttags.VisibilityRequest) ([]string, error) {
		var out []string
		if base != nil {
			var err error
			out, err = base(ctx, req)
			if err != nil {
				return nil, err
			}
		}
		if req.ReadSource&objecttags.CrossBoundaryAccessScope == 0 {
			return out, nil
		}
		grant, ok := CurrentGrant(ctx)
		if !ok || grant.ResourceType != req.ObjectType || grant.Owner != req.Owner || !isAllowedReadAction(grant.Action) {
			return out, nil
		}
		if slices.Contains(req.CandidateIDs, grant.ResourceID) && !slices.Contains(out, grant.ResourceID) {
			out = append(out, grant.ResourceID)
		}
		return out, nil
	}
}

var _ objecttags.ReadSourceResolver = (*Bridge)(nil)
