// Package mcp is an optional nested Go sub-module encapsulating
// github.com/modelcontextprotocol/go-sdk v1.9.1 for bidirectional MCP Server/Client
// hosting, OIDC-to-identity delegation bridging, multi-organization scope
// selection, SSRF hardening, and isolated stdio transport management.
package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/pangolin-framework/pangolin/kernel/ambient"
	"github.com/pangolin-framework/pangolin/modules/aitools"
	"github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

const (
	// CredentialKindOIDCMCP identifies an already-verified OIDC MCP token handed
	// to identity.Pipeline through TokenBridge.
	CredentialKindOIDCMCP = "oidc_mcp"
	// MethodOIDCMCP is the non-secret authentication method recorded on identity.
	MethodOIDCMCP = "oidc_mcp"
)

// OAuthDelegation holds non-secret OAuth delegation metadata installed by TokenBridge.
type OAuthDelegation struct {
	ClientID   string
	GrantID    string
	Resource   string
	Scopes     []string
	FixedOwner scope.ScopeRef
}

var (
	oauthDelegationVar = ambient.New[OAuthDelegation]()
	verifiedTokenVar   = ambient.New[*auth.TokenInfo]()
)

// CurrentDelegation returns the OAuth delegation metadata attached to ctx, if any.
func CurrentDelegation(ctx context.Context) (OAuthDelegation, bool) {
	d, ok := oauthDelegationVar.Current(ctx)
	if !ok {
		return OAuthDelegation{}, false
	}
	d.Scopes = slices.Clone(d.Scopes)
	return d, true
}

// TokenBridge bridges oidcserver.ProtectMCP auth.TokenInfo results into the
// canonical security/identity.Pipeline without mutating API-key KeyDelegation.
type TokenBridge struct {
	resource string
	pipeline *identity.Pipeline
}

type bridgeVerifier struct{}

func (bridgeVerifier) Kind() string { return CredentialKindOIDCMCP }

func (bridgeVerifier) Verify(ctx context.Context, cred identity.Credential) (identity.Result, error) {
	if cred.Kind != CredentialKindOIDCMCP {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	info, ok := verifiedTokenVar.Current(ctx)
	if !ok || info == nil || strings.TrimSpace(info.UserID) == "" {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	tenant, _ := info.Extra["tenant"].(string)
	if strings.TrimSpace(tenant) == "" {
		return identity.Result{}, identity.ErrUnauthenticated
	}
	return identity.Result{
		Status:     identity.StatusAuthenticated,
		Principal:  scope.PrincipalRef{Kind: identity.PrincipalUser, ID: info.UserID},
		Tenant:     tenant,
		Method:     MethodOIDCMCP,
		Assurances: []string{MethodOIDCMCP},
	}, nil
}

// NewTokenBridge creates a TokenBridge backed by a dedicated identity.Pipeline
// that installs verified OIDC MCP users while leaving KeyDelegation untouched.
func NewTokenBridge(resource string) (*TokenBridge, error) {
	resource = strings.TrimSpace(resource)
	pipe, err := identity.NewPipeline(bridgeVerifier{})
	if err != nil {
		return nil, err
	}
	return &TokenBridge{resource: resource, pipeline: pipe}, nil
}

// Install authenticates info through identity.Pipeline and records non-secret
// OAuthDelegation metadata in ctx.
func (b *TokenBridge) Install(ctx context.Context, info *auth.TokenInfo) (context.Context, error) {
	if b == nil || ctx == nil || info == nil || strings.TrimSpace(info.UserID) == "" {
		return nil, identity.ErrUnauthenticated
	}
	tenant, _ := info.Extra["tenant"].(string)
	if strings.TrimSpace(tenant) == "" {
		return nil, identity.ErrUnauthenticated
	}
	clientID, _ := info.Extra["client_id"].(string)
	grantID, _ := info.Extra["grant_id"].(string)
	var fixedOwner scope.ScopeRef
	if rawOwner, ok := info.Extra["owner"].(scope.ScopeRef); ok && rawOwner != (scope.ScopeRef{}) {
		if err := scope.Validate(rawOwner); err != nil || rawOwner.TenantID != tenant {
			return nil, identity.ErrUnauthenticated
		}
		fixedOwner = rawOwner
	}
	staged := verifiedTokenVar.With(ctx, info)
	authed, err := b.pipeline.AuthenticateCredential(staged, identity.Credential{Kind: CredentialKindOIDCMCP, Value: "verified"})
	if err != nil {
		return nil, err
	}
	// Clear temporary token handoff slot immediately after Pipeline completes.
	authed = verifiedTokenVar.Clear(authed)
	del := OAuthDelegation{
		ClientID:   clientID,
		GrantID:    grantID,
		Resource:   b.resource,
		Scopes:     slices.Clone(info.Scopes),
		FixedOwner: fixedOwner,
	}
	return oauthDelegationVar.With(authed, del), nil
}

// OAuthCeilingAuthorizer wraps policy.Authorizer so OAuth scopes and FixedOwner
// strictly narrow access and never grant permissions on their own.
type OAuthCeilingAuthorizer struct {
	Inner        policy.Authorizer
	AllowPerm    func(oauthScopes []string, permission string) bool
}

// Authorize enforces FixedOwner lock, OAuth scope ceiling, and inner panGOlin permission.
func (a OAuthCeilingAuthorizer) Authorize(ctx context.Context, permission string) error {
	if a.Inner == nil || strings.TrimSpace(permission) == "" {
		return scope.ErrDenied
	}
	if del, ok := oauthDelegationVar.Current(ctx); ok {
		if del.FixedOwner != (scope.ScopeRef{}) {
			cur, bound := scope.Current(ctx)
			if !bound || cur.Ref != del.FixedOwner {
				return scope.ErrDenied
			}
		}
		if a.AllowPerm != nil && !a.AllowPerm(slices.Clone(del.Scopes), permission) {
			return scope.ErrDenied
		}
	}
	return a.Inner.Authorize(ctx, permission)
}

// GrantRevalidator adapts oidcserver.MCPGrantChecker.CheckMCPGrant into
// aitools.AuthSourceRevalidator so revoked OAuth grants block approval resumes.
type GrantRevalidator struct {
	Resource string
	Check    func(ctx context.Context, tenant, clientID, grantID, subject, resource string) error
}

// RevalidateAuthSource verifies OIDC MCP grant liveness for deferred approval resumes.
func (r GrantRevalidator) RevalidateAuthSource(ctx context.Context, rec aitools.ApprovalRecord) error {
	if rec.AuthSource.Method != MethodOIDCMCP {
		return nil
	}
	if r.Check == nil {
		return fmt.Errorf("%w: missing MCP grant checker", aitools.ErrApprovalInvalidated)
	}
	resource := r.Resource
	if err := r.Check(ctx, rec.Owner.TenantID, rec.AuthSource.ClientID, rec.AuthSource.GrantID, rec.Initiator.ID, resource); err != nil {
		return errors.Join(aitools.ErrApprovalInvalidated, err)
	}
	return nil
}
