package oidcserver

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// OwnerPolicy fixes one trusted owner per interactive client. Membership
// revisions must change on removal and re-entry. The host also enforces
// governance restrictions for owner.access using the supplied subject.
type OwnerPolicy struct {
	Ref         scope.ScopeRef
	Membership  scope.MembershipChecker
	Permissions policy.PrincipalAuthorizer
	Permission  string
}

func (s *Server) ownerStamp(ctx context.Context, client, subject string) (string, error) {
	p, ok := s.cfg.Owners[client]
	if !ok {
		return "", nil
	}
	user := scope.PrincipalRef{ID: subject, Kind: "user"}
	if subject == "" {
		return "", denied
	}
	rev, e := p.Membership.CheckMembership(ctx, user, p.Ref)
	if e != nil {
		return "", e
	}
	if strings.TrimSpace(rev) == "" {
		return "", denied
	}
	if e = p.Permissions.AuthorizePrincipal(ctx, p.Ref, user, p.Permission); e != nil {
		return "", e
	}
	if e = s.cfg.Authorize(ctx, Access{Action: "owner.access", Owner: p.Ref, Subject: subject, ClientID: client, Resource: p.Permission}); e != nil {
		return "", e
	}
	raw, e := json.Marshal([]string{p.Ref.TenantID, p.Ref.Kind, p.Ref.ID, p.Permission, rev})
	if e != nil {
		return "", e
	}
	return digest(string(raw)), nil
}

func (s *Server) ownerMatches(ctx context.Context, client, subject string, store map[string]any) bool {
	stamp, e := s.ownerStamp(ctx, client, subject)
	if e != nil {
		return false
	}
	saved, ok := store["owner_stamp"]
	if !ok {
		return stamp == ""
	}
	return stamp != "" && stamp == saved
}
