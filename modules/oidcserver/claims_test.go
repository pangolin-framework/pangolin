package oidcserver

import (
	"context"
	"errors"
	"testing"

	g "github.com/luikyv/go-oidc/pkg/goidc"
)

type claimFixture struct {
	acrs, profile []string
	value         string
}

func (p claimFixture) SupportedACRs(string) []string                          { return p.acrs }
func (p claimFixture) ResolveACR(context.Context, ACRRequest) (string, error) { return p.value, nil }
func (p claimFixture) SupportedUserInfoClaims(string) []string                { return p.profile }
func (p claimFixture) UserInfoClaims(context.Context, UserInfoRequest) (UserInfoClaims, error) {
	return UserInfoClaims{Name: p.value}, nil
}

func TestClaimPolicyBoundaries(t *testing.T) {
	ctx := t.Context()
	for _, p := range []claimFixture{
		{acrs: []string{""}}, {acrs: []string{"dup", "dup"}}, {acrs: []string{"not one"}},
		{profile: []string{"sub"}}, {profile: []string{"name", "name"}},
	} {
		s := &Server{cfg: Config{ACR: p, UserInfo: p}}
		if s.initClaims() == nil {
			t.Fatal("unsafe discovery")
		}
	}
	if invalidConstraint(g.ClaimObjectInfo{}) || !invalidConstraint(g.ClaimObjectInfo{Values: []string{}}) || !invalidConstraint(g.ClaimObjectInfo{Value: "a", Values: []string{"b"}}) {
		t.Fatal("claim constraint")
	}
	s := &Server{cfg: Config{ACR: &NoACR{}, UserInfo: &NoUserInfoClaims{}}}
	if s.initClaims() != nil || len(s.acrs) > 0 || s.nameEnabled {
		t.Fatal("implicit disclosure")
	}
	if v, e := s.cfg.ACR.ResolveACR(ctx, ACRRequest{}); v != "" || e != nil {
		t.Fatal("unexpected assurance")
	}
	if v, e := s.cfg.UserInfo.UserInfoClaims(ctx, UserInfoRequest{}); v.Name != "" || e != nil {
		t.Fatal("unexpected name")
	}
	x := &g.AuthnSession{Store: map[string]any{}}
	x.Claims = &g.ClaimsObject{IDToken: map[string]g.ClaimObjectInfo{"acr": {IsEssential: true}}}
	a := &adapter{Server: s}
	if !errors.Is(a.attest(ctx, x, ACRRequest{}), denied) {
		t.Fatal("missing essential ACR")
	}
	p := claimFixture{acrs: []string{"one"}, profile: []string{"name"}, value: "other"}
	s.cfg.ACR, s.cfg.UserInfo = p, p
	if s.initClaims() != nil || a.attest(ctx, x, ACRRequest{}) == nil || a.failure == nil {
		t.Fatal("unadvertised assurance")
	}
	a.failure = nil
	a.clients = map[string]Client{"rp": {UserInfoClaims: []string{"name"}}}
	grant := &g.Grant{ClientID: "rp", Store: map[string]any{"userinfo_name": true}}
	grant.AuthParams.Claims = x.Claims
	if a.userInfoClaims(ctx, grant) != nil {
		t.Fatal("unrequested name")
	}
	grant.AuthParams.Claims.UserInfo = map[string]g.ClaimObjectInfo{"name": {}}
	s.cfg.Authorize = func(context.Context, Access) error { return denied }
	if a.userInfoClaims(ctx, grant) != nil || !errors.Is(a.failure, denied) {
		t.Fatal("denied authority")
	}
	a.failure = nil
	s.cfg.Authorize = func(context.Context, Access) error { return nil }
	s.cfg.UserInfo = claimFixture{value: string([]byte{0xff})}
	if a.userInfoClaims(ctx, grant) != nil || !errors.Is(a.failure, invalid) {
		t.Fatal("malformed profile")
	}
}
