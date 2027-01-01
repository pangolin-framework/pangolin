// Package external provides a Mode C external-authority scope.ScopeProvider
// that prefetches authority snapshots before Unit of Work transactions, signs
// them with HMAC-SHA256 into ScopeBinding.AuthorityRevision, and implements
// policy.RoleResolver and policy.BatchRuleEvaluator with zero network I/O inside
// active transactions.
package external

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/kernel/clock"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// CatalogPolicy controls whether Resolve checks local pangolin.resource_scopes.
type CatalogPolicy uint8

const (
	// CatalogNone skips local resource_scopes lookup (pure dynamic browsing).
	CatalogNone CatalogPolicy = iota
	// CatalogRequireActive verifies ref exists as active in pangolin.resource_scopes.
	CatalogRequireActive
)

// AdmitFreshnessPolicy controls how ReadWrite UOW admission handles a snapshot
// fetched earlier inside the exact same HTTP request.
type AdmitFreshnessPolicy uint8

const (
	// FreshnessWithinWindow (default) reuses an HMAC-verified snapshot fetched
	// earlier in the same request within RequestFreshnessWindow (default 2s),
	// preventing double remote API calls when ResolveScope precedes ReadWrite Within.
	FreshnessWithinWindow AdmitFreshnessPolicy = iota
	// FreshnessAlwaysLiveOnWrite bypasses the request freshness window and calls
	// FetchAuthority on every ReadWrite UOW admission.
	FreshnessAlwaysLiveOnWrite
)

const (
	DefaultRequestFreshnessWindow = 2 * time.Second
	DefaultSnapshotTTL            = 30 * time.Second
	DefaultFetchTimeout           = 15 * time.Second
	maxSignedPayloadBytes         = 32768
)

// ExternalSnapshot is the immutable authority snapshot returned by FetchAuthority.
// Metadata must contain non-secret summaries only (never tokens or secrets).
type ExternalSnapshot struct {
	Ref             scope.ScopeRef
	State           string
	Visibility      string
	Roles           []string
	Decisions       map[string]policy.Decision
	ExternalVersion string
	Parents         []scope.ParentLink
	FetchedAt       time.Time
	Metadata        map[string]string
}

// FetchAuthorityFunc queries the external authority system for (principal, ref).
// Implementations should use platform/httpclient and return HTTPStatusError or
// scope.ErrDenied / scope.ErrAuthorityUnavailable for clean classification.
type FetchAuthorityFunc func(ctx context.Context, principal scope.PrincipalRef, ref scope.ScopeRef) (ExternalSnapshot, error)

// HTTPStatusError wraps an upstream HTTP status code and optional cause for
// canonical classification by ClassifyUpstreamError.
type HTTPStatusError struct {
	StatusCode int
	Cause      error
}

func (e HTTPStatusError) Error() string {
	return http.StatusText(e.StatusCode)
}

func (e HTTPStatusError) Unwrap() error { return e.Cause }

func (e HTTPStatusError) HTTPStatus() int { return e.StatusCode }

// ClassifyUpstreamError maps external HTTP statuses and transport errors to
// panGOlin fail-closed scope errors:
//   - 401, 403, 404 -> scope.ErrDenied (prevents private resource probing)
//   - 429, 5xx, timeout, network, or unknown errors -> scope.ErrAuthorityUnavailable
func ClassifyUpstreamError(status int, err error) error {
	if errors.Is(err, scope.ErrDenied) {
		return err
	}
	if errors.Is(err, scope.ErrAuthorityUnavailable) {
		return err
	}
	if status == 0 && err != nil {
		var sc interface{ HTTPStatus() int }
		if errors.As(err, &sc) {
			status = sc.HTTPStatus()
		}
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		if err != nil {
			return errors.Join(scope.ErrDenied, err)
		}
		return scope.ErrDenied
	default:
		if err != nil {
			return errors.Join(scope.ErrAuthorityUnavailable, err)
		}
		return scope.ErrAuthorityUnavailable
	}
}

// ProviderConfig configures a Mode C external-authority ScopeProvider.
type ProviderConfig struct {
	Kind                 string
	Parents              []scope.ParentEdge
	AllowMultipleParents bool
	ParallelConflict     scope.ParallelConflictMode

	Identity       scope.IdentityReader
	FetchAuthority FetchAuthorityFunc
	FetchAnonymous func(ctx context.Context, ref scope.ScopeRef) (ExternalSnapshot, error)

	CatalogPolicy CatalogPolicy
	CatalogDB     *sql.DB
	Dialect       dbport.Dialect

	// Permissions is the primary pit-of-success authorization target (*policy.GrantAuthorizer).
	Permissions policy.PrincipalAuthorizer
	// Restrictions is required for custom authorization unless Permissions implements it.
	// It must explicitly support anonymous principals to allow anonymous callbacks.
	Restrictions policy.RestrictionChecker

	// CustomAuthorizeEscapeHatch is a last-resort override. It requires a
	// non-empty CustomAuthorizeReason, emits a startup warning, and still
	// enforces identity.CheckDelegation and Restrictions before executing.
	CustomAuthorizeEscapeHatch func(ctx context.Context, snap ExternalSnapshot, permission string) error
	CustomAuthorizeReason      string

	FreshnessPolicy        AdmitFreshnessPolicy
	RequestFreshnessWindow time.Duration
	Cache                  kcache.Store
	CacheTTL               time.Duration
	// Deprecated: active UOWs always require a valid bound snapshot.
	ForbidFetchInWriteTx *bool
	SigningKey           [32]byte
	SnapshotTTL          time.Duration
	FetchTimeout         time.Duration
	Clock                clock.Clock
	AllowAnonymousPerm   func(permission string) bool
}
