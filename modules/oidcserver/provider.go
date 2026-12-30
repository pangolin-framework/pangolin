package oidcserver

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	g "github.com/luikyv/go-oidc/pkg/goidc"
	p "github.com/luikyv/go-oidc/pkg/provider"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	"golang.org/x/oauth2"
)

// adapter is confined to one HTTP request and one root transaction.
// Nothing in the server caches a grant, a request or an executor.
type adapter struct {
	factorEndpoint bool
	*Server
	resume                            continuation
	route, caller, verifier, redirect string
	claims                            map[string]any
	clients                           map[string]Client
	versions                          map[string]int64
	failure                           error
	changed                           string
	incident                          string
}

func (a *adapter) fail(e error) error {
	if e != nil {
		a.failure = errors.Join(a.failure, e)
	}
	return e
}

func (s *Server) keys(ctx context.Context) (g.JSONWebKeySet, error) {
	var keys g.JSONWebKeySet
	purpose := "oidc." + s.cfg.Tenant
	key, e := s.cfg.Keys.Active(ctx, purpose)
	if e != nil {
		return keys, e
	}
	if key.Purpose != purpose || key.Algorithm != keyring.AlgRS256 || key.State != keyring.StateActive || key.ID == "" || key.ExpiresAt != nil && !key.ExpiresAt.After(s.cfg.Clock.Now()) {
		return keys, invalid
	}
	signer, e := key.Signer()
	if e != nil {
		return keys, e
	}
	keys.Keys = append(keys.Keys, g.JSONWebKey{KeyID: key.ID, Key: signer, Algorithm: "RS256", Use: "sig"})
	list, e := s.cfg.Keys.List(ctx, purpose)
	if e != nil {
		return keys, e
	}
	for _, k := range list {
		if k.Purpose != purpose || k.ID == "" {
			return keys, invalid
		}
		if k.ID == key.ID || k.State != keyring.StateRetiring || k.Algorithm != keyring.AlgRS256 || k.ExpiresAt != nil && !k.ExpiresAt.After(s.cfg.Clock.Now()) {
			continue
		}
		old, e := s.cfg.Keys.Get(ctx, purpose, k.ID)
		if e != nil {
			return keys, e
		}
		if old.Purpose != purpose || old.ID != k.ID || old.State != keyring.StateRetiring || old.Algorithm != keyring.AlgRS256 || old.ExpiresAt != nil && !old.ExpiresAt.After(s.cfg.Clock.Now()) {
			return keys, invalid
		}
		priv, e := old.Signer()
		if e != nil {
			return keys, e
		}
		keys.Keys = append(keys.Keys, g.JSONWebKey{KeyID: k.ID, Key: priv.Public(), Algorithm: "RS256", Use: "sig"})
	}
	return keys, nil
}

// A JWT payload here is only an untrusted client lookup hint. The provider
// still verifies the signature, issuer, grant and endpoint-specific binding.
func clientHint(token string, logout bool) string {
	if len(token) > 16384 {
		return ""
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, e := base64.RawURLEncoding.DecodeString(parts[1])
	if e != nil {
		return ""
	}
	var v struct {
		Client   string          `json:"client_id"`
		Audience json.RawMessage `json:"aud"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	if !logout {
		return v.Client
	}
	var id string
	if json.Unmarshal(v.Audience, &id) != nil {
		return ""
	}
	return id
}

func (a *adapter) lookup(ctx context.Context, r *http.Request) (string, error) {
	id := r.Form.Get("client_id")
	switch a.route {
	case "/.well-known/openid-configuration", "/jwks":
		return "", nil
	case "/authorize/":
		x, e := a.Session(ctx, strings.TrimPrefix(r.URL.Path, a.route))
		if e != nil {
			return "", e
		}
		return x.ClientID, nil
	case "/logout/":
		x, e := a.LogoutSession(ctx, strings.TrimPrefix(r.URL.Path, a.route))
		if e != nil {
			return "", e
		}
		return x.ClientID, nil
	case "/logout":
		if id == "" {
			id = clientHint(r.Form.Get("id_token_hint"), true)
		}
	case "/userinfo":
		_, tok, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		id = clientHint(tok, false)
	case "/token", "/revoke", "/introspect":
		if user, _, ok := r.BasicAuth(); ok {
			id = user
		}
		if a.route == "/token" {
			kind, param := "code", "code"
			if r.PostForm.Get("grant_type") == "refresh_token" {
				kind, param = "refresh", "refresh_token"
			}
			if val := r.PostForm.Get(param); val != "" {
				if e := a.cfg.Store.Lock(ctx, kind, digest(val)); e != nil {
					return "", e
				}
			}
		}
	}
	return id, nil
}

func (a *adapter) handle(ctx context.Context, w *response, r *http.Request) error {
	a.clients = map[string]Client{}
	if a.route == "/logout" && r.Form.Get("id_token_hint") == "" && r.Form.Get("post_logout_redirect_uri") != "" {
		protocolError(w, 400, "invalid_request")
		return nil
	}
	if a.route == "/authorize" && r.Form.Has("claims") {
		var requested *g.ClaimsObject
		if json.Unmarshal([]byte(r.Form.Get("claims")), &requested) != nil || requested == nil || invalidConstraint(requested.IDToken["acr"]) || invalidConstraint(requested.UserInfo["name"]) {
			protocolError(w, 400, "invalid_request")
			return nil
		}
	}
	var clients []*g.Client
	id, e := a.lookup(ctx, r)
	if e != nil && !errors.Is(e, g.ErrNotFound) {
		return e
	}
	a.caller = id
	if identifier.MatchString(id) {
		rec, v, e := load[clientRecord](ctx, a.cfg.Store, "client", id)
		if e != nil {
			return e
		}
		c := rec.Client
		if v != 0 && !c.Disabled {
			if c.ID != id || v != c.Revision || !a.validClient(c) {
				return invalid
			}
			if a.route == "/authorize" || a.route == "/token" {
				target := r.Form.Get("resource")
				if target != c.Resource && !(target == "" && r.Form.Get("grant_type") == "refresh_token" && a.route == "/token") {
					protocolError(w, 400, "invalid_target")
					return nil
				}
			}
			a.clients[id] = c
			if c.Kind == "public" && a.route == "/token" && r.PostForm.Has("client_secret") {
				protocolError(w, http.StatusUnauthorized, "invalid_client")
				return nil
			}
			method := g.AuthnMethodSecretBasic
			grants := []g.GrantType{g.GrantAuthorizationCode, g.GrantRefreshToken}
			if c.CodeOnly {
				grants = []g.GrantType{g.GrantAuthorizationCode}
			}
			responses := []g.ResponseType{g.ResponseTypeCode}
			if c.Kind == "public" {
				method = g.AuthnMethodNone
			}
			if c.Kind == "service" {
				grants = []g.GrantType{g.GrantClientCredentials}
				responses = nil
			}
			tokenMethod := method
			if c.TokenEndpointAuthMethod == "client_secret_post" {
				tokenMethod = g.AuthnMethodSecretPost
			}
			clients = append(clients, &g.Client{ID: id, Secret: rec.Digest, ClientMeta: g.ClientMeta{ScopeIDs: strings.Join(c.Scopes, " "), RedirectURIs: c.RedirectURIs, PostLogoutRedirectURIs: c.LogoutURIs, GrantTypes: grants, ResponseTypes: responses, TokenAuthnMethod: tokenMethod, TokenIntrospectionAuthnMethod: method, TokenRevocationAuthnMethod: method}})
		}
	}
	if a.route == "/authorize" && (r.Form.Has("request") || r.Form.Has("request_uri")) {
		return a.rejectObject(w, r, a.clients[id])
	}
	a.verifier = r.PostForm.Get("code_verifier")
	a.redirect = r.PostForm.Get("redirect_uri")
	// go-oidc requires PKCE for public clients. MCP requires it for
	// confidential clients too. Other confidential RPs may omit it.
	var pkce []p.PKCEOption
	if a.clients[id].Resource != "" {
		pkce = append(pkce, p.WithPKCERequired())
	}
	scopes := []g.Scope{g.ScopeOpenID}
	for _, v := range a.cfg.Scopes {
		scopes = append(scopes, g.NewScope(v))
	}
	login := g.NewPolicy("interaction", func(*http.Request, *g.AuthnSession, *g.Client) bool { return true }, a.interact)
	logout := g.NewLogoutPolicy("logout", func(*http.Request, *g.LogoutSession) bool { return true }, a.logout)
	ttl := a.cfg.Lifetimes
	supported := append([]string{"iss", "sub", "aud", "exp", "iat", "nonce", "auth_time", "sid", "tenant_id"}, slices.Sorted(maps.Keys(a.cfg.Mappings))...)
	if len(a.acrs) > 0 {
		supported = append(supported, "acr")
	}
	if a.nameEnabled {
		supported = append(supported, "name")
	}
	options := []p.Option{
		p.WithClaims(supported...), p.WithUserInfoClaims(a.userInfoClaims),
		p.WithAuthSessionLifetime(ttl.Interaction), p.WithIDTokenLifetime(ttl.ID),
		p.WithTokenOptions(func(context.Context, *g.Grant, *g.Client) g.TokenOptions {
			return g.NewJWTTokenOptions(g.SigAlgRS256, ttl.Access)
		}),
		p.WithSecretBasicAuthn(), p.WithNoneAuthn(), p.WithSecretPostAuthn(),
		p.WithDisplayValues(g.DisplayValuePage, g.DisplayValuePopup, g.DisplayValueTouch, g.DisplayValueWAP),
		p.WithClientSecretVerifier(func(_ context.Context, stored, raw string) error {
			if raw == "" || subtle.ConstantTimeCompare([]byte(stored), []byte(digest(raw))) != 1 {
				return invalid
			}
			return nil
		}),
		p.WithScopes(scopes...), p.WithJTIConsumer(a.jti),
		p.WithAuthCodeGrant(p.AuthCodeGrantConfig{Manager: a, ResponseTypes: []g.ResponseType{g.ResponseTypeCode}}, p.WithClaimsParameter(), p.WithAuthCodeLifetime(ttl.Code), p.WithIssuerResponseParameter(), p.WithAuthPolicies(login), p.WithPKCE([]g.CodeChallengeMethod{g.CodeChallengeMethodSHA256}, pkce...)),
		p.WithClientCredentialsGrant(), p.WithRefreshTokenGrant(a, p.WithRefreshTokenRotation(), p.WithRefreshTokenLifetime(ttl.Refresh)),
		p.WithTokenIntrospection(func(_ context.Context, c *g.Client, i g.TokenInfo) bool {
			return c.ID == i.ClientID && a.clients[c.ID].Kind != "public"
		}),
		p.WithTokenRevocation(func(_ context.Context, c *g.Client) bool { return a.clients[c.ID].Kind != "public" }, p.WithTokenRevocationRevokeGrantOnAccessToken()),
		p.WithTokenClaims(func(_ context.Context, _ *g.Token, x *g.Grant) map[string]any {
			aud, kind := a.cfg.UserAudience, "user"
			if resource := a.clients[x.ClientID].Resource; resource != "" {
				aud = resource
			}
			if a.clients[x.ClientID].Kind == "service" {
				aud, kind = a.cfg.ServiceAudience, "service"
			}
			return map[string]any{"aud": aud, "tenant_id": a.cfg.Tenant, "principal_kind": kind}
		}),
		p.WithTokenHandler(a.prepareIDClaims),
		p.WithIDTokenClaims(func(_ context.Context, x *g.Grant) map[string]any {
			// A persisted map decodes numbers as float64. The provider's
			// logout parser expects integer NumericDate, not exponent form.
			claims := map[string]any{}
			if a.clients[x.ClientID].IncludeTenantID {
				claims["tenant_id"] = a.cfg.Tenant
			}
			if v, ok := x.Store["acr"].(string); ok && slices.Contains(a.acrs, v) {
				claims["acr"] = v
			}
			if sid, ok := x.Store["sid"].(string); ok && sid != "" {
				claims["sid"] = a.sessionHint(x.ClientID, sid)
			}
			switch t := x.Store["auth_time"].(type) {
			case int64:
				claims["auth_time"] = t
			case float64:
				claims["auth_time"] = int64(t)
			}
			maps.Copy(claims, a.claims)
			return claims
		}),
		p.WithLogout(p.LogoutConfig{Manager: a, HandleFunc: a.signedOut}, p.WithLogoutPolicies(logout)),
	}
	if len(a.acrs) > 0 {
		acrs := make([]g.ACR, len(a.acrs))
		for i, v := range a.acrs {
			acrs[i] = g.ACR(v)
		}
		options = append(options, p.WithACRs(acrs...))
	}
	if a.cfg.MCP != nil {
		options = append(options, p.WithResourceIndicators([]g.ResourceIndicator{a.cfg.MCP.Resource}))
	}
	if len(clients) > 0 {
		options = append(options, p.WithStaticClients(clients...))
	}
	op, e := p.New(p.Config{Issuer: a.cfg.Issuer, Manager: a, JWKS: a.keys, IDTokenAlgs: []g.SignatureAlgorithm{g.SigAlgRS256}}, options...)
	if e != nil {
		return e
	}
	// Unknown voluntary preferences cannot grant assurance or reject login.
	if a.route == "/authorize" && r.Form.Has("acr_values") {
		delete(r.Form, "acr_values")
		delete(r.PostForm, "acr_values")
		q := r.URL.Query()
		q.Del("acr_values")
		r.URL.RawQuery = q.Encode()
	}
	op.Handler().ServeHTTP(w, r)
	if a.changed != "" {
		return a.record(ctx, "grant.change", a.changed)
	}
	return nil
}

// prepareIDClaims runs after scope validation and before signing the ID token.
// The IDTokenClaims callback cannot return an error. Resolve here so a failed
// membership check aborts issuance, including any pending refresh rotation.
func (a *adapter) prepareIDClaims(ctx context.Context, token *g.Token, x *g.Grant) error {
	scopes := strings.Fields(token.Scopes)
	if !slices.Contains(scopes, "openid") {
		return nil
	}
	// Never upgrade a refresh to new assurance or silently drop an
	// essential attestation when nodes have different configurations.
	if v, ok := x.Store["acr"].(string); ok && !slices.Contains(a.acrs, v) {
		return a.fail(denied)
	}
	a.claims = make(map[string]any)
	for _, key := range a.clients[x.ClientID].Claims {
		m := a.cfg.Mappings[key]
		if !slices.Contains(scopes, m.Scope) {
			continue
		}
		values, err := m.Resolve(ctx, Access{Action: "claim.issue", Owner: a.cfg.Owners[x.ClientID].Ref, Resource: key, Subject: x.Subject, ClientID: x.ClientID, Scopes: m.Scope})
		if err != nil {
			return a.fail(err)
		}
		a.claims[key] = slices.Clone(values)
	}
	return nil
}

func (a *adapter) jti(ctx context.Context, v string) error {
	if v == "" {
		return invalid
	}
	return a.fail(save(ctx, a.cfg.Store, "jti", digest(v), 0, a.cfg.Clock.Now().Unix()))
}

func read[T any](ctx context.Context, a *adapter, kind, id string) (*T, error) {
	v, n, e := load[T](ctx, a.cfg.Store, kind, id)
	if e != nil {
		return nil, a.fail(e)
	}
	if n == 0 {
		return nil, g.ErrNotFound
	}
	a.versions[kind+":"+id] = n
	return &v, nil
}

func (a *adapter) write(ctx context.Context, kind, id string, v any) error {
	k := kind + ":" + id
	if e := save(ctx, a.cfg.Store, kind, id, a.versions[k], v); e != nil {
		return a.fail(e)
	}
	a.versions[k]++
	return nil
}

func (a *adapter) SaveSession(c context.Context, x *g.AuthnSession) error {
	return a.write(c, "interaction", x.ID, x)
}

func (a *adapter) Session(c context.Context, id string) (*g.AuthnSession, error) {
	x, e := read[g.AuthnSession](c, a, "interaction", id)
	if e == nil && x.Status != g.StatusPending {
		return nil, g.ErrNotFound
	}
	return x, e
}

func (a *adapter) SaveLogoutSession(c context.Context, x *g.LogoutSession) error {
	return a.write(c, "logout", x.ID, x)
}

func (a *adapter) LogoutSession(c context.Context, id string) (*g.LogoutSession, error) {
	return read[g.LogoutSession](c, a, "logout", id)
}

func (a *adapter) SaveGrant(c context.Context, x *g.Grant) error {
	cl, ok := a.clients[x.ClientID]
	if !ok {
		return a.fail(invalid)
	}
	if x.Store == nil {
		x.Store = map[string]any{}
	}
	if cl.Kind == "service" {
		x.Store["revision"] = fmt.Sprint(cl.Revision)
	}
	if x.Store["revision"] != fmt.Sprint(cl.Revision) {
		return a.fail(invalid)
	}
	if cl.Kind != "service" && a.versions["grant:"+x.ID] == 0 {
		if err := a.saveConsent(c, x, cl); err != nil {
			return a.fail(err)
		}
	}
	if x.RevokedAt == 0 && a.cfg.Authorize(c, Access{Action: "grant.issue", Owner: a.cfg.Owners[x.ClientID].Ref, Resource: x.ID, ClientID: cl.ID, Subject: x.Subject, Scopes: x.Scopes}) != nil {
		return a.fail(denied)
	}
	// Keep each historical refresh reference until the family expires.
	for kind, val := range map[string]string{"code": x.AuthCode, "refresh": x.RefreshToken} {
		if val == "" {
			continue
		}
		key := digest(val)
		id, v, e := load[string](c, a.cfg.Store, kind, key)
		if e != nil {
			return a.fail(e)
		}
		if v == 0 {
			if e = save(c, a.cfg.Store, kind, key, 0, x.ID); e != nil {
				return a.fail(e)
			}
		} else if id != x.ID {
			return a.fail(invalid)
		}
	}
	end := x.CreatedAt + 86400
	if a.versions["grant:"+x.ID] == 0 {
		end = x.CreatedAt + a.cfg.Lifetimes.Family
		x.Store["family_end"] = end
	} else if stored, ok := x.Store["family_end"].(float64); ok {
		end = int(stored)
	}
	if x.RefreshTokenExpiresAt > end {
		x.RefreshTokenExpiresAt = end
	}
	if x.Subject != "" {
		if x.RevokedAt == 0 {
			if _, err := a.putSubjectIndex(c, a.cfg.Store, "sub_grant", x.Subject, x.ID); err != nil {
				return a.fail(err)
			}
		} else if err := dropSubjectIndex(c, a.cfg.Store, "sub_grant", x.Subject, x.ID); err != nil {
			return a.fail(err)
		}
	}
	a.changed = x.ID
	return a.write(c, "grant", x.ID, x)
}

func (a *adapter) Grant(c context.Context, id string) (*g.Grant, error) {
	x, e := read[g.Grant](c, a, "grant", id)
	if e != nil {
		return nil, e
	}
	cl, ok := a.clients[x.ClientID]
	if !ok || x.Store["revision"] != fmt.Sprint(cl.Revision) {
		return nil, g.ErrNotFound
	}
	if cl.Kind != "service" {
		con, v, e := a.currentConsent(c, x)
		if e != nil {
			return nil, a.fail(e)
		}
		if v == 0 || con.Revoked || con.Owner != a.cfg.Owners[x.ClientID].Ref || !a.ownerMatches(c, x.ClientID, x.Subject, x.Store) || con.Subject != x.Subject || con.Client != x.ClientID || con.Scopes != x.Scopes {
			return nil, g.ErrNotFound
		}
		sid, _ := x.Store["sid"].(string)
		if a.cfg.RequireMFA && x.Store["mfa"] != true || sid == "" || a.cfg.Identity.CheckSession(c, a.cfg.Tenant, x.Subject, sid) != nil {
			return nil, g.ErrNotFound
		}
	}
	if a.cfg.Authorize(c, Access{Action: "grant.use", Owner: a.cfg.Owners[x.ClientID].Ref, Resource: id, ClientID: cl.ID, Subject: x.Subject, Scopes: x.Scopes}) != nil {
		return nil, g.ErrNotFound
	}
	return x, nil
}

func (a *adapter) byToken(c context.Context, kind, value string) (*g.Grant, error) {
	if value == "" {
		return nil, g.ErrNotFound
	}
	id, e := read[string](c, a, kind, digest(value))
	if e != nil {
		return nil, e
	}
	x, e := a.Grant(c, *id)
	if e != nil {
		return nil, e
	}
	if x.ClientID != a.caller {
		return nil, g.ErrNotFound
	}
	return x, nil
}

func (a *adapter) GrantByAuthCode(c context.Context, code string) (*g.Grant, error) {
	x, e := a.byToken(c, "code", code)
	if e != nil {
		return nil, e
	}
	if x.AuthCode != code || x.AuthParams.RedirectURI != a.redirect {
		return nil, g.ErrNotFound
	}
	// Check the original binding before consuming the code, including
	// unsolicited verifiers (RFC 9700 §2.1.1).
	if challenge := x.AuthParams.CodeChallenge; challenge != "" {
		if a.verifier == "" || oauth2.S256ChallengeFromVerifier(a.verifier) != challenge {
			return nil, g.ErrNotFound
		}
	} else if client := a.clients[x.ClientID]; a.verifier != "" || client.Kind != "confidential" || client.Resource != "" {
		return nil, g.ErrNotFound
	}
	return x, nil
}

func (a *adapter) GrantByRefreshToken(c context.Context, raw string) (*g.Grant, error) {
	x, e := a.byToken(c, "refresh", raw)
	if e != nil {
		return nil, e
	}
	if x.RefreshToken != raw {
		if a.route == "/token" && x.RevokedAt == 0 {
			a.incident = "refresh.replay"
			x.RevokedAt = int(a.cfg.Clock.Now().Unix())
			if e = a.SaveGrant(c, x); e != nil {
				return nil, e
			}
		}
		return nil, g.ErrNotFound
	}
	return x, nil
}

func (s *Server) grantSummary(ctx context.Context, id string) (any, error) {
	x, v, e := load[g.Grant](ctx, s.cfg.Store, "grant", id)
	if e != nil {
		return nil, e
	}
	return map[string]any{"id": id, "clientId": x.ClientID, "revision": v, "revoked": x.RevokedAt != 0, "scope": x.Scopes}, nil
}

func (s *Server) revoke(ctx context.Context, id string, rev int64, action string) error {
	if action == "session.revoke" {
		return s.endSession(ctx, id, rev)
	}
	if action == "consent.revoke" {
		item, v, e := load[consent](ctx, s.cfg.Store, "consent", id)
		if e != nil {
			return e
		}
		if v == 0 {
			return missing
		}
		if rev != v || item.Revoked {
			return conflict
		}
		item.Revoked = true
		if e = save(ctx, s.cfg.Store, "consent", id, v, item); e != nil {
			return e
		}
		if e = dropSubjectIndex(ctx, s.cfg.Store, "sub_consent", item.Subject, id); e != nil {
			return e
		}
	}
	x, v, e := load[g.Grant](ctx, s.cfg.Store, "grant", id)
	if e != nil {
		return e
	}
	if v == 0 {
		return missing
	}
	if action == "grant.revoke" && rev != v {
		return conflict
	}
	x.RevokedAt = int(s.cfg.Clock.Now().Unix())
	if e = save(ctx, s.cfg.Store, "grant", id, v, x); e != nil {
		return e
	}
	return dropSubjectIndex(ctx, s.cfg.Store, "sub_grant", x.Subject, id)
}

// RevokeSubjectGrants revokes every active grant, consent, and linked session
// belonging to subject inside the server's tenant. Once the encrypted active
// subject index is ready, revocation runs in O(K) over subject entries; before
// that (legacy upgrades), it scans and progressively backfills up to a bounded
// budget, sealing the index when complete. When ctx already carries a writable
// UOW it joins that transaction so callers achieve atomic full-chain revocation;
// otherwise it opens a short writable UOW.
func (s *Server) RevokeSubjectGrants(ctx context.Context, subject, reason string) (int, error) {
	subject = strings.TrimSpace(subject)
	if s == nil || ctx == nil || subject == "" {
		return 0, invalid
	}
	run := func(c context.Context) (int, error) {
		db := s.cfg.Store
		revoked := 0
		nowUnix := int(s.cfg.Clock.Now().Unix())
		revokeGrant := func(id string) (bool, error) {
			x, v, err := load[g.Grant](c, db, "grant", id)
			if err != nil || v == 0 || x.Subject != subject || x.RevokedAt != 0 {
				return false, err
			}
			x.RevokedAt = nowUnix
			if err := save(c, db, "grant", id, v, x); err != nil {
				return false, err
			}
			if err := dropSubjectIndex(c, db, "sub_grant", x.Subject, id); err != nil {
				return false, err
			}
			return true, nil
		}
		revokeConsent := func(id string) (bool, error) {
			item, v, err := load[consent](c, db, "consent", id)
			if err != nil || v == 0 || item.Subject != subject || item.Revoked {
				return false, err
			}
			item.Revoked = true
			if err := save(c, db, "consent", id, v, item); err != nil {
				return false, err
			}
			if err := dropSubjectIndex(c, db, "sub_consent", item.Subject, id); err != nil {
				return false, err
			}
			return true, nil
		}
		revokeSession := func(id string) (bool, error) {
			link, v, err := load[sessionLink](c, db, "session", id)
			if err != nil || v == 0 || link.Subject != subject || link.Revoked {
				return false, err
			}
			if err := s.cfg.Identity.RevokeSession(c, s.cfg.Tenant, link.Subject, link.Session); err != nil {
				classifier, ok := s.cfg.Identity.(interface{ IsSessionNotFound(error) bool })
				if !ok || !classifier.IsSessionNotFound(err) {
					return false, err
				}
			}
			link.Revoked = true
			if err := save(c, db, "session", id, v, link); err != nil {
				return false, err
			}
			if err := dropSubjectIndex(c, db, "sub_session", link.Subject, id); err != nil {
				return false, err
			}
			return true, nil
		}

		idxState, stateRev, err := load[subjectIndexState](c, db, subjectIndexCategory, subjectIndexName)
		if err != nil {
			return 0, err
		}
		if stateRev == 0 || !idxState.Ready {
			if err := db.Lock(c, subjectIndexCategory, subjectIndexName); err != nil {
				return 0, err
			}
			idxState, stateRev, err = load[subjectIndexState](c, db, subjectIndexCategory, subjectIndexName)
			if err != nil {
				return 0, err
			}
		}
		if stateRev > 0 && idxState.Ready {
			prefix := subjectIndexPrefix(subject)
			scanIndex := func(subKind string, handle func(id string) (bool, error)) error {
				after := prefix
				for {
					ids, err := db.IDs(c, subKind, after, 100)
					if err != nil {
						return err
					}
					if len(ids) == 0 {
						return nil
					}
					done := false
					for _, idxKey := range ids {
						if !strings.HasPrefix(idxKey, prefix) {
							done = true
							break
						}
						ref, idxRev, err := load[subjectRef](c, db, subKind, idxKey)
						if err != nil {
							return err
						}
						if idxRev == 0 {
							continue
						}
						if ref.Subject == subject {
							changed, err := handle(ref.ID)
							if err != nil {
								return err
							}
							if changed {
								revoked++
							} else if _, err := db.Delete(c, subKind, idxKey, idxRev); err != nil {
								return err
							}
						}
					}
					if done || len(ids) < 100 {
						return nil
					}
					after = ids[len(ids)-1]
				}
			}
			for _, step := range []struct {
				subKind string
				handle  func(string) (bool, error)
			}{
				{"sub_grant", revokeGrant},
				{"sub_consent", revokeConsent},
				{"sub_session", revokeSession},
			} {
				if err := scanIndex(step.subKind, step.handle); err != nil {
					return 0, err
				}
			}
		} else {
			backfilled := 0
			savepointAttempts := 0
			complete := true
			var pending []pendingSubjectIndex
			maybeBackfill := func(subKind, recSubject, id string) error {
				if recSubject == "" || recSubject == subject || !complete {
					return nil
				}
				key := subjectIndexKey(recSubject, id)
				_, rev, err := db.Read(c, subKind, key)
				if err != nil || rev > 0 {
					return err
				}
				if backfilled >= maxBackfillPerCall {
					complete = false
					return nil
				}
				backfilled++
				pending = append(pending, pendingSubjectIndex{
					subKind: subKind,
					key:     key,
					ref:     subjectRef{ID: id, Subject: recSubject},
				})
				if len(pending) >= backfillSavepointBatch {
					def, err := s.flushSubjectIndexBatch(c, db, pending, &savepointAttempts)
					pending = pending[:0]
					if err != nil {
						return err
					}
					if def {
						complete = false
					}
				}
				return nil
			}
			scan := func(kind string, handle func(id string) (bool, error)) error {
				after := ""
				for {
					ids, err := db.IDs(c, kind, after, 100)
					if err != nil {
						return err
					}
					if len(ids) == 0 {
						return nil
					}
					for _, id := range ids {
						changed, err := handle(id)
						if err != nil {
							return err
						}
						if changed {
							revoked++
						}
					}
					if len(ids) < 100 {
						return nil
					}
					after = ids[len(ids)-1]
				}
			}
			if err := scan("grant", func(id string) (bool, error) {
				x, v, err := load[g.Grant](c, db, "grant", id)
				if err != nil || v == 0 || x.RevokedAt != 0 {
					return false, err
				}
				if x.Subject != subject {
					return false, maybeBackfill("sub_grant", x.Subject, id)
				}
				return revokeGrant(id)
			}); err != nil {
				return 0, err
			}
			if err := scan("consent", func(id string) (bool, error) {
				item, v, err := load[consent](c, db, "consent", id)
				if err != nil || v == 0 || item.Revoked {
					return false, err
				}
				if item.Subject != subject {
					return false, maybeBackfill("sub_consent", item.Subject, id)
				}
				return revokeConsent(id)
			}); err != nil {
				return 0, err
			}
			if err := scan("session", func(id string) (bool, error) {
				link, v, err := load[sessionLink](c, db, "session", id)
				if err != nil || v == 0 || link.Revoked {
					return false, err
				}
				if link.Subject != subject {
					return false, maybeBackfill("sub_session", link.Subject, id)
				}
				return revokeSession(id)
			}); err != nil {
				return 0, err
			}
			if len(pending) > 0 {
				def, err := s.flushSubjectIndexBatch(c, db, pending, &savepointAttempts)
				if err != nil {
					return 0, err
				}
				if def {
					complete = false
				}
			}
			if complete {
				if err := s.saveSubjectIndexState(c, db, stateRev, subjectIndexState{Ready: true}); err != nil {
					return 0, err
				}
			}
		}
		if revoked > 0 {
			if err := s.record(c, "subject.revoke", subject+":"+strings.TrimSpace(reason)); err != nil {
				return 0, err
			}
		}
		return revoked, nil
	}
	if sc, ok := uow.Current(ctx); ok && sc.Options().Mode == uow.ReadWrite {
		b, hasScope := scope.Current(ctx)
		if !hasScope || b.Ref.Kind != "tenant" || b.Ref.TenantID != s.cfg.Tenant || b.Ref.ID != s.cfg.Tenant {
			return 0, invalid
		}
		n, err := run(ctx)
		return n, uow.Fail(ctx, err)
	}
	bound, err := s.bind(ctx)
	if err != nil {
		return 0, err
	}
	var count int
	if err := s.cfg.UOW.Within(bound, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		n, e := run(c)
		count = n
		return e
	}); err != nil {
		return 0, err
	}
	return count, nil
}

// Only the outer, registered callback is trusted. Never parse an unsupported
// Request Object to obtain a redirect URI, a state value or client identity.
func (a *adapter) rejectObject(w http.ResponseWriter, r *http.Request, cl Client) error {
	raw := r.Form.Get("redirect_uri")
	if !slices.Contains(cl.RedirectURIs, raw) || r.Form.Has("request") && r.Form.Has("request_uri") {
		protocolError(w, 400, "invalid_request")
		return nil
	}
	dest, e := url.Parse(raw)
	if e != nil {
		return e
	}
	code := "request_not_supported"
	if r.Form.Has("request_uri") {
		code = "request_uri_not_supported"
	}
	q := url.Values{"error": {code}, "iss": {a.cfg.Issuer}}
	if state := r.Form.Get("state"); state != "" {
		q.Set("state", state)
	}
	if dest.RawQuery != "" {
		dest.RawQuery += "&"
	}
	dest.RawQuery += q.Encode()
	w.Header().Set("Location", dest.String())
	w.WriteHeader(http.StatusSeeOther)
	return nil
}
