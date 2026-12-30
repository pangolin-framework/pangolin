package oidcserver

import (
	"context"
	"encoding/json"
	"fmt"

	g "github.com/luikyv/go-oidc/pkg/goidc"
)

// The lookup is a pointer, never proof of an active consent. Silent grants
// share the original approval and cannot renew its expiry or replace it.
type consentIndex struct {
	Source    string `json:"source"`
	ExpiresAt int64  `json:"expires_at"`
}

func (s *Server) consentBinding(cl Client, subject, redirect, scopes string, store map[string]any) string {
	// All values are trusted strings or a boolean. Preserve exact scope order.
	binding := []any{s.cfg.Issuer, cl.ID, cl.Revision, subject, store["sid"], store["mfa"], store["owner_stamp"], redirect, scopes, cl.Resource, cl.Claims}
	// Preserve bindings of existing clients with no new disclosure policy.
	if cl.IncludeTenantID || len(cl.UserInfoClaims) > 0 || store["acr"] != nil {
		binding = append(binding, cl.IncludeTenantID, cl.UserInfoClaims, store["userinfo_name"], store["acr"])
	}
	raw, _ := json.Marshal(binding)
	return digest(string(raw))
}

func (a *adapter) saveConsent(ctx context.Context, x *g.Grant, cl Client) error {
	if _, ok := x.Store["consent_source"]; ok {
		// The active approval was checked during the same authorization UOW.
		return nil
	}
	con := consent{Owner: a.cfg.Owners[x.ClientID].Ref, Client: x.ClientID, Subject: x.Subject, Scopes: x.Scopes}
	con.IncludeTenantID = cl.IncludeTenantID
	if x.Store["userinfo_name"] == true {
		con.UserInfoClaims = []string{"name"}
	}
	if cl.ReuseConsent {
		con.Binding = a.consentBinding(cl, x.Subject, x.AuthParams.RedirectURI, x.Scopes, x.Store)
		con.ExpiresAt = int64(x.CreatedAt) + int64(a.cfg.Lifetimes.Family)
		_, rev, err := a.cfg.Store.Read(ctx, "approval", con.Binding)
		if err != nil {
			return err
		}
		if err = save(ctx, a.cfg.Store, "approval", con.Binding, rev, consentIndex{x.ID, con.ExpiresAt}); err != nil {
			return err
		}
	}
	if err := save(ctx, a.cfg.Store, "consent", x.ID, 0, con); err != nil {
		return err
	}
	if con.Subject != "" && !con.Revoked {
		_, err := a.putSubjectIndex(ctx, a.cfg.Store, "sub_consent", con.Subject, x.ID)
		return err
	}
	return nil
}

func (a *adapter) sourceActive(ctx context.Context, id, key string) (consent, int64, error) {
	db := a.cfg.Store
	con, v, e := load[consent](ctx, db, "consent", id)
	if e != nil || v == 0 || con.Revoked || key == "" || con.Binding != key || con.ExpiresAt <= a.cfg.Clock.Now().Unix() {
		return consent{}, 0, e
	}
	grant, n, e := load[g.Grant](ctx, db, "grant", id)
	if e != nil || n == 0 || grant.RevokedAt != 0 || grant.ID != id || grant.Subject != con.Subject || grant.ClientID != con.Client || grant.Scopes != con.Scopes {
		return consent{}, 0, e
	}
	return con, v, nil
}

func (a *adapter) currentConsent(ctx context.Context, x *g.Grant) (consent, int64, error) {
	id, derived := x.Store["consent_source"]
	if !derived {
		return load[consent](ctx, a.cfg.Store, "consent", x.ID)
	}
	source, ok := id.(string)
	cl := a.clients[x.ClientID]
	if !ok || source == "" || !cl.ReuseConsent {
		return consent{}, 0, nil
	}
	key := a.consentBinding(cl, x.Subject, x.AuthParams.RedirectURI, x.Scopes, x.Store)
	return a.sourceActive(ctx, source, key)
}

func (a *adapter) silent(ctx context.Context, x *g.AuthnSession, cl Client, subject string) (g.Status, error) {
	required := func() (g.Status, error) {
		return g.StatusFailure, g.WrapError(g.ErrorCode("consent_required"), "consent required", denied)
	}
	if !cl.ReuseConsent {
		return required()
	}
	key := a.consentBinding(cl, subject, x.RedirectURI, x.Scopes, x.Store)
	link, v, e := load[consentIndex](ctx, a.cfg.Store, "approval", key)
	if e != nil {
		return g.StatusFailure, a.fail(e)
	}
	if v == 0 || link.Source == "" || link.ExpiresAt <= a.cfg.Clock.Now().Unix() {
		return required()
	}
	con, n, e := a.sourceActive(ctx, link.Source, key)
	if e != nil {
		return g.StatusFailure, a.fail(e)
	}
	if n == 0 || link.ExpiresAt != con.ExpiresAt || con.Owner != a.cfg.Owners[cl.ID].Ref || con.Client != cl.ID || con.Subject != subject || con.Scopes != x.Scopes ||
		a.cfg.Authorize(ctx, Access{Action: "grant.use", Owner: con.Owner, ClientID: cl.ID, Resource: link.Source, Subject: subject, Scopes: x.Scopes}) != nil {
		return required()
	}
	if err := a.record(ctx, "consent.reuse", link.Source); err != nil {
		return g.StatusFailure, a.fail(err)
	}
	x.Store["consent_source"] = link.Source
	x.Store["revision"] = fmt.Sprint(cl.Revision)
	x.Subject = subject
	x.GrantedScopes = x.Scopes
	x.GrantedResources = x.Resources
	return g.StatusSuccess, nil
}
