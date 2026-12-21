package oidcserver

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/platform/audit"
)

// AuditReader accepts the platform audit manager. Never expose the raw
// platform record or its user-defined extra properties to an OP caller.
type AuditReader interface {
	Query(context.Context, audit.QueryFilter) (audit.QueryPage, error)
}

type auditEvent struct {
	ID       string    `json:"id"`
	Action   string    `json:"action"`
	Resource string    `json:"resourceHash"`
	Actor    string    `json:"actor"`
	Result   string    `json:"result"`
	At       time.Time `json:"at"`
}

var actions = []string{
	"oidc.client.create", "oidc.client.edit", "oidc.client.disable", "oidc.client.enable", "oidc.client.rotate-secret", "oidc.client.register",
	"oidc.grant.change", "oidc.grant.revoke", "oidc.session.revoke", "oidc.consent.revoke", "oidc.consent.reuse", "oidc.login", "oidc.logout",
}

func (s *Server) auditEvents(c context.Context, r *http.Request, allowed func(string, string) bool) (any, error) {
	if s.cfg.AuditReader == nil {
		return nil, missing
	}
	if !allowed("audit.read", "") {
		return nil, denied
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, bad
	}
	for k, v := range query {
		if !slices.Contains([]string{"action", "after", "from", "to", "actor", "resourceHash", "result"}, k) || len(v) != 1 || strings.TrimSpace(v[0]) == "" || len(v[0]) > 128 {
			return nil, bad
		}
	}
	filter := audit.QueryFilter{Actions: slices.Clone(actions), Limit: 50, PrincipalID: query.Get("actor"), Resource: query.Get("resourceHash"), Result: query.Get("result")}
	if h := filter.Resource; h != "" {
		if _, e := hex.DecodeString(h); len(h) != 64 || e != nil {
			return nil, bad
		}
	}
	for key, dest := range map[string]**time.Time{"from": &filter.From, "to": &filter.To} {
		if query.Has(key) {
			at, e := time.Parse(time.RFC3339, query.Get(key))
			if e != nil {
				return nil, bad
			}
			*dest = &at
		}
	}
	if filter.From != nil && filter.To != nil && filter.From.After(*filter.To) {
		return nil, bad
	}
	if a := query.Get("action"); a != "" {
		if !slices.Contains(actions, a) {
			return nil, bad
		}
		filter.Actions = []string{a}
	}
	if raw := query.Get("after"); raw != "" {
		offset, e := strconv.ParseUint(raw, 10, 31)
		if e != nil {
			return nil, bad
		}
		filter.Offset = int(offset)
	}
	page, e := s.cfg.AuditReader.Query(c, filter)
	if e != nil {
		return nil, e
	}
	items := make([]auditEvent, 0, len(page.Records))
	for _, x := range page.Records {
		if x.TenantID != s.cfg.Tenant || x.ScopeKind != "tenant" || x.ScopeID != s.cfg.Tenant || !slices.Contains(filter.Actions, x.Action) {
			return nil, denied
		}
		if allowed("audit.read", x.ID) {
			items = append(items, auditEvent{x.ID, x.Action, x.Resource, x.PrincipalID, x.Result, x.At})
		}
	}
	next := ""
	if n := filter.Offset + len(page.Records); int64(n) < page.Total && len(page.Records) > 0 {
		next = strconv.Itoa(n)
	}
	return map[string]any{"items": items, "next": next}, nil
}
