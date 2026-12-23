package oidcserver

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	g "github.com/luikyv/go-oidc/pkg/goidc"
)

// ACRProvider attests the actual assurance of a verified local session.
// Requested acr_values are never evidence. Empty means no attestation.
type ACRProvider interface {
	SupportedACRs(tenant string) []string
	ResolveACR(context.Context, ACRRequest) (string, error)
}

type ACRRequest struct {
	Tenant, ClientID, Subject, SessionID string
	AuthTime                             time.Time
	MFAVerified                          bool
}

// UserInfoClaimsProvider resolves only locally approved profile data.
// An empty name means unavailable. Errors abort the buffered response.
type UserInfoClaimsProvider interface {
	SupportedUserInfoClaims(tenant string) []string
	UserInfoClaims(context.Context, UserInfoRequest) (UserInfoClaims, error)
}

type UserInfoRequest struct {
	Tenant string
	Access
}

// Typed output prevents overriding sub or protocol and tenant claims.
type UserInfoClaims struct{ Name string }

// Each disabled provider exports a distinct singleton.
type NoACR struct{}
type NoUserInfoClaims struct{}

func (*NoACR) SupportedACRs(string) []string                          { return nil }
func (*NoACR) ResolveACR(context.Context, ACRRequest) (string, error) { return "", nil }
func (*NoUserInfoClaims) SupportedUserInfoClaims(string) []string     { return nil }
func (*NoUserInfoClaims) UserInfoClaims(context.Context, UserInfoRequest) (UserInfoClaims, error) {
	return UserInfoClaims{}, nil
}

func (s *Server) initClaims() error {
	if p := s.cfg.ACR; p != nil {
		s.acrs = slices.Clone(p.SupportedACRs(s.cfg.Tenant))
		for i, v := range s.acrs {
			if len(v) == 0 || len(v) > 256 || slices.Contains(s.acrs[:i], v) || strings.IndexFunc(v, func(r rune) bool { return r < 0x21 || r > 0x7e }) >= 0 {
				return invalid
			}
		}
	}
	if p := s.cfg.UserInfo; p != nil {
		names := p.SupportedUserInfoClaims(s.cfg.Tenant)
		if len(names) > 0 && !slices.Equal(names, []string{"name"}) {
			return invalid
		}
		s.nameEnabled = len(names) > 0
	}
	return nil
}

func invalidConstraint(v g.ClaimObjectInfo) bool {
	return v.Values != nil && (len(v.Values) == 0 || v.Value != "")
}

func matchesClaim(v g.ClaimObjectInfo, actual string) bool {
	return actual != "" && (v.Value == "" || v.Value == actual) && (len(v.Values) == 0 || slices.Contains(v.Values, actual))
}

func (a *adapter) attest(ctx context.Context, x *g.AuthnSession, req ACRRequest) error {
	var value string
	if len(a.acrs) > 0 {
		v, err := a.cfg.ACR.ResolveACR(ctx, req)
		if err != nil {
			return a.fail(err)
		}
		if v != "" && !slices.Contains(a.acrs, v) {
			return a.fail(invalid)
		}
		value = v
	}
	if x.Claims != nil {
		if claim, ok := x.Claims.IDTokenClaim("acr"); ok && claim.IsEssential && !matchesClaim(claim, value) {
			return denied
		}
	}
	if value != "" {
		x.Store["acr"] = value
	}
	return nil
}

func (a *adapter) userInfoClaims(ctx context.Context, x *g.Grant) map[string]any {
	if x.Store["userinfo_name"] != true || !a.nameEnabled || x.AuthParams.Claims == nil || !slices.Contains(a.clients[x.ClientID].UserInfoClaims, "name") {
		return nil
	}
	claim, ok := x.AuthParams.Claims.UserInfoClaim("name")
	if !ok {
		return nil
	}
	access := Access{Action: "claim.issue", ClientID: x.ClientID, Subject: x.Subject, Owner: a.cfg.Owners[x.ClientID].Ref, Resource: "name", Scopes: x.Scopes}
	if err := a.cfg.Authorize(ctx, access); err != nil {
		a.fail(err)
		return nil
	}
	data, err := a.cfg.UserInfo.UserInfoClaims(ctx, UserInfoRequest{Tenant: a.cfg.Tenant, Access: access})
	if err != nil {
		a.fail(err)
		return nil
	}
	if !matchesClaim(claim, data.Name) || strings.TrimSpace(data.Name) == "" {
		return nil
	}
	if len(data.Name) > 512 || !utf8.ValidString(data.Name) {
		a.fail(invalid)
		return nil
	}
	return map[string]any{"name": data.Name}
}
