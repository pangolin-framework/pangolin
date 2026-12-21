package oidcserver

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	g "github.com/luikyv/go-oidc/pkg/goidc"
	"github.com/pangolin-framework/pangolin/modules/oidcserver/interactionui"
	"golang.org/x/oauth2"
)

func (a *adapter) cookie(w http.ResponseWriter, name, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: "__Secure-op-" + name, Value: value, Path: a.path + "/", MaxAge: age, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func cookie(r *http.Request, name string) string {
	all := r.CookiesNamed("__Secure-op-" + name)
	if len(all) != 1 {
		return ""
	}
	return all[0].Value
}

func validProof(r *http.Request, id, proof string) bool {
	submitted := r.PostForm.Get("csrf")
	return r.Method == "POST" && submitted != "" && subtle.ConstantTimeCompare([]byte(proof), []byte(digest(cookie(r, id)+"."+submitted))) == 1
}

func (a *adapter) render(w http.ResponseWriter, r *http.Request, v interactionui.View, id string) (string, error) {
	browser := oauth2.GenerateVerifier()
	v.Product = a.cfg.Product
	v.Brand = a.cfg.Brand
	v.Style = a.path + "/login.css"
	v.CSRF = oauth2.GenerateVerifier()
	proof := digest(browser + "." + v.CSRF)
	var body []byte
	var e error
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	if a.cfg.UI == nil || r.Header.Get("Accept") == "application/json" {
		w.Header().Set("Content-Type", "application/json")
		body, e = json.Marshal(v)
	} else {
		// Native forms need the origin on the next same-origin POST.
		w.Header().Set("Referrer-Policy", "strict-origin")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		body, e = a.cfg.UI.Render(r.Context(), v)
	}
	if e != nil {
		return "", a.fail(e)
	}
	if len(body) == 0 || len(body) > maxResponse {
		return "", a.fail(invalid)
	}
	a.cookie(w, id, browser, a.cfg.Lifetimes.Interaction)
	_, e = w.Write(body)
	return proof, a.fail(e)
}

// Browsers apply form-action to redirects too. End a same-origin form
// submission before navigating to the validated RP or external provider.
func browserReturn(w http.ResponseWriter, r *http.Request, ui interactionui.InteractionUI, target string) bool {
	if r.Method != "POST" || r.Header.Get("Sec-Fetch-Mode") != "navigate" || target == "" {
		return false
	}
	if !validRedirect(target) && !loopback(target) {
		unavailable(w)
		return true
	}
	nav, ok := ui.(interactionui.Navigator)
	if !ok {
		return false
	}
	body, err := nav.Continue(target)
	if err != nil || len(body) == 0 || len(body) > maxResponse {
		unavailable(w)
		return true
	}
	h := w.Header()
	h.Del("Location")
	h.Del("Content-Length")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(body)
	return true
}

func rejected() (g.Status, error) {
	return g.StatusFailure, g.WrapError(g.ErrorCodeAccessDenied, "access denied", denied)
}

func (a *adapter) interact(w http.ResponseWriter, r *http.Request, x *g.AuthnSession, cl *g.Client) (g.Status, error) {
	c := r.Context()
	client := a.clients[cl.ID]
	revision := fmt.Sprint(client.Revision)
	if x.Status != g.StatusPending || client.Kind == "service" || client.Resource == "" && !slices.Contains(strings.Fields(x.Scopes), "openid") || client.Resource != "" && (len(x.Resources) != 1 || x.Resources[0] != client.Resource || x.Scopes == "") {
		return rejected()
	}
	var accountName string
	var invalidFactor bool
	show := func(step string) (g.Status, error) {
		view := interactionui.View{Step: step, Action: a.path + "/authorize/" + x.ID, Client: client.Name, Scopes: x.Scopes}
		if step == "mfa" {
			view.Action += "/mfa"
			view.InvalidFactor = invalidFactor
		}
		if step == "consent" {
			redirect, err := url.Parse(x.RedirectURI)
			if err != nil || redirect.Host == "" {
				return rejected()
			}
			view.IncludeTenantID = client.IncludeTenantID
			if x.Store["userinfo_name"] == true {
				view.UserInfoClaims = []string{"name"}
			}
			view.RedirectHost, view.Resource, view.Account = redirect.Host, client.Resource, accountName
			view.Owner = a.cfg.Owners[cl.ID].Ref.ID
		}
		if step == "login" {
			methods, e := a.methods(c, x)
			if e != nil {
				return g.StatusFailure, a.fail(e)
			}
			view.ShowPassword = methods.Password != nil || methods.MFA != nil
			for _, id := range slices.Sorted(maps.Keys(methods.External)) {
				if a.cfg.Authorize(c, Access{Action: "login.external", Resource: id, ClientID: x.ClientID, Scopes: x.Scopes}) == nil {
					view.Providers = append(view.Providers, interactionui.Provider{ID: id, Label: methods.External[id].Label})
				}
			}
			if !view.ShowPassword && len(view.Providers) == 0 {
				return rejected()
			}
		}
		proof, e := a.render(w, r, view, x.ID)
		if e != nil {
			return g.StatusFailure, e
		}
		x.Store["step"] = step
		x.Store["proof"] = proof
		x.Store["revision"] = revision
		return g.StatusPending, nil
	}
	step, _ := x.Store["step"].(string)
	if a.factorEndpoint != (step == "mfa") {
		return rejected()
	}
	if step != "" && step != "external" {
		proof, _ := x.Store["proof"].(string)
		if !validProof(r, x.ID, proof) || x.Store["revision"] != revision {
			return rejected()
		}
		delete(x.Store, "proof")
	}
	var sessionToken string
	switch step {
	case "login", "mfa":
		methods, e := a.methods(c, x)
		if e != nil {
			return g.StatusFailure, a.fail(e)
		}
		in := LoginRequest{TenantID: a.cfg.Tenant, TOTPCode: r.PostForm.Get("totp"), RecoveryCode: r.PostForm.Get("recovery")}
		if in.TOTPCode != "" && in.RecoveryCode != "" {
			return rejected()
		}
		if step == "mfa" {
			if r.PostForm.Has("code") {
				if r.PostForm.Has("totp") || r.PostForm.Has("recovery") {
					return rejected()
				}
				in.TOTPCode = r.PostForm.Get("code")
			}
			challenge, _ := x.Store["challenge"].(string)
			if methods.MFA == nil || challenge == "" || r.PostForm.Has("password") || r.PostForm.Has("username") || in.TOTPCode == "" && in.RecoveryCode == "" {
				return rejected()
			}
			sessionToken, e = methods.MFA.CompleteLogin(c, FactorRequest{TenantID: in.TenantID, Challenge: challenge, Code: in.TOTPCode, RecoveryCode: in.RecoveryCode})
			if errors.Is(e, ErrInvalidFactor) {
				a.incident = "login.failed"
				invalidFactor = true
				return show("mfa")
			}
			delete(x.Store, "challenge")
		} else {
			in.Identifier, in.Password = r.PostForm.Get("username"), r.PostForm.Get("password")
			var challenge string
			sessionToken, challenge, e = methods.begin(c, in)
			if e == nil && challenge != "" {
				if sessionToken != "" {
					return g.StatusFailure, a.fail(invalid)
				}
				x.Store["challenge"] = challenge
				return show("mfa")
			}
		}
		if e != nil {
			a.incident = "login.failed"
			return rejected()
		}
	case "external":
		if a.resume.id != x.ID || a.resume.token == "" || x.Store["revision"] != revision {
			return rejected()
		}
		sessionToken = a.resume.token
		delete(x.Store, "provider")
	case "", "consent":
		var err error
		sessionToken, err = a.cfg.Sessions.Resolve(c, SessionRequest{Tenant: a.cfg.Tenant, ClientID: cl.ID, Request: r})
		if err != nil {
			return g.StatusFailure, a.fail(err)
		}
	default:
		return rejected()
	}
	sess, valid := a.verify(c, sessionToken)
	if step == "mfa" && !sess.MFAVerified {
		valid = false
	}
	if step == "consent" && x.MaxAuthnAgeSecs != nil && *x.MaxAuthnAgeSecs > 0 && a.cfg.Clock.Now().Unix()-sess.CreatedAt.Unix() >= int64(*x.MaxAuthnAgeSecs) {
		return rejected()
	}
	if step == "" {
		fresh := slices.Contains(strings.Fields(string(x.Prompt)), "login")
		if age := x.MaxAuthnAgeSecs; age != nil {
			fresh = fresh || *age <= 0 || a.cfg.Clock.Now().Unix()-sess.CreatedAt.Unix() >= int64(*age)
		}
		if x.Prompt == g.PromptTypeNone {
			if !valid || fresh {
				return g.StatusFailure, g.WrapError(g.ErrorCodeLoginRequired, "login required", denied)
			}
			if hint := x.IDTokenHintClaims; x.IDTokenHint != "" && (hint == nil || hint.Subject != sess.AccountID || hint.AdditionalClaims["sid"] != a.sessionHint(cl.ID, sess.ID)) {
				return g.StatusFailure, g.WrapError(g.ErrorCodeLoginRequired, "login required", denied)
			}
		}
		if !valid || fresh {
			return show("login")
		}
	}
	if valid && step != "consent" {
		stamp, err := a.ownerStamp(c, cl.ID, sess.AccountID)
		if err != nil {
			valid = false
		} else if stamp != "" {
			x.Store["owner_stamp"] = stamp
		}
	}
	if !valid || step == "consent" && !a.ownerMatches(c, cl.ID, sess.AccountID, x.Store) || a.cfg.Authorize(c, Access{Action: "grant.consent", Owner: a.cfg.Owners[cl.ID].Ref, ClientID: cl.ID, Subject: sess.AccountID, Scopes: x.Scopes}) != nil {
		if step == "login" || step == "mfa" || step == "external" {
			// Roll back the newly created Identity session if the host
			// cannot admit this login to the consent step.
			a.fail(denied)
		}
		return rejected()
	}
	if step != "consent" {
		if err := a.attest(c, x, ACRRequest{Tenant: a.cfg.Tenant, ClientID: cl.ID, Subject: sess.AccountID, SessionID: sess.ID, AuthTime: sess.CreatedAt, MFAVerified: sess.MFAVerified}); err != nil {
			if a.failure != nil {
				return g.StatusFailure, err
			}
			return rejected()
		}
		if x.Claims != nil && slices.Contains(client.UserInfoClaims, "name") {
			if _, ok := x.Claims.UserInfoClaim("name"); ok {
				x.Store["userinfo_name"] = true
			}
		}
		link, v, e := load[sessionLink](c, a.cfg.Store, "session", digest(sess.ID))
		if e != nil {
			return g.StatusFailure, a.fail(e)
		}
		if v == 0 {
			if x.Prompt == g.PromptTypeNone {
				return g.StatusFailure, g.WrapError(g.ErrorCode("consent_required"), "consent required", denied)
			}
			if e = save(c, a.cfg.Store, "session", digest(sess.ID), 0, sessionLink{ExpiresAt: sess.ExpiresAt.Unix(), Subject: sess.AccountID, Session: sess.ID}); e != nil {
				return g.StatusFailure, a.fail(e)
			}
		} else if link.Subject != sess.AccountID || link.Session != sess.ID || link.Revoked {
			return rejected()
		}
		if step != "" {
			a.cookie(w, "sid", sessionToken, 0)
			if e = a.record(c, "login", sess.ID); e != nil {
				return g.StatusFailure, a.fail(e)
			}
		}
		x.Store["sid"] = sess.ID
		x.Store["auth_time"] = sess.CreatedAt.Unix()
		x.Store["mfa"] = sess.MFAVerified
		if x.Prompt == g.PromptTypeNone {
			if r.Form.Has("claims") || r.Form.Has("authorization_details") {
				return g.StatusFailure, g.WrapError(g.ErrorCode("consent_required"), "consent required", denied)
			}
			return a.silent(c, x, client, sess.AccountID)
		}
		accountName = sess.Username
		return show("consent")
	}
	a.cookie(w, x.ID, "", -1)
	if x.Store["sid"] != sess.ID || r.PostForm.Get("decision") != "allow" {
		a.incident = "consent.denied"
		return rejected()
	}
	delete(x.Store, "step")
	x.Subject = sess.AccountID
	x.GrantedScopes = x.Scopes
	x.GrantedResources = x.Resources
	return g.StatusSuccess, nil
}

func (s *Server) sessionHint(client, id string) string {
	return digest(s.cfg.Issuer + "\x00" + client + "\x00" + id)
}

func (a *adapter) logout(w http.ResponseWriter, r *http.Request, l *g.LogoutSession) (g.Status, error) {
	ctx := r.Context()
	token, e := a.cfg.Sessions.Resolve(ctx, SessionRequest{Tenant: a.cfg.Tenant, ClientID: l.ClientID, Request: r})
	if e != nil {
		return g.StatusFailure, a.fail(e)
	}
	sess, valid := a.verify(ctx, token)
	if !valid || l.Status != g.StatusPending || sess.TenantID != a.cfg.Tenant {
		return rejected()
	}
	if l.ClientID != "" {
		cl, found := a.clients[l.ClientID]
		if !found || l.PostLogoutRedirectURI != "" && !slices.Contains(cl.LogoutURIs, l.PostLogoutRedirectURI) {
			return rejected()
		}
	}
	// go-oidc does not serialize IDToken.AdditionalClaims (including sid).
	// Verify sid at entry, then bind the persisted proof to that session.
	if l.IDTokenHintClaims == nil {
		if l.IDTokenHint != "" || l.PostLogoutRedirectURI != "" {
			return rejected()
		}
	} else if l.ClientID == "" || l.IDTokenHintClaims.Subject != sess.AccountID || l.StepID == "" && l.IDTokenHintClaims.AdditionalClaims["sid"] != a.sessionHint(l.ClientID, sess.ID) {
		return rejected()
	}
	if l.StepID == "" {
		proof, e := a.render(w, r, interactionui.View{Step: "logout", Action: a.path + "/logout/" + l.ID}, l.ID)
		if e != nil {
			return g.StatusFailure, e
		}
		l.StepID = proof + "." + digest(sess.ID)
		return g.StatusPending, nil
	}
	proof, sid, ok := strings.Cut(l.StepID, ".")
	if !ok || sid != digest(sess.ID) || !validProof(r, l.ID, proof) || r.PostForm.Get("decision") != "logout" {
		return rejected()
	}
	if e = a.endSession(ctx, digest(sess.ID), 1); e != nil {
		return g.StatusFailure, a.fail(e)
	}
	if e = a.record(ctx, "logout", sess.ID); e != nil {
		return g.StatusFailure, a.fail(e)
	}
	a.cookie(w, "sid", "", -1)
	a.cookie(w, l.ID, "", -1)
	return g.StatusSuccess, nil
}

func (a *adapter) signedOut(w http.ResponseWriter, r *http.Request, _ *g.LogoutSession) error {
	if a.cfg.UI == nil || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	page, err := a.cfg.UI.Render(r.Context(), interactionui.View{Product: a.cfg.Product, Brand: a.cfg.Brand, Action: a.path + "/", Style: a.path + "/login.css", Step: "signed-out"})
	if err != nil {
		return a.fail(err)
	}
	if len(page) == 0 || len(page) > maxResponse {
		return a.fail(invalid)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	_, err = w.Write(page)
	return a.fail(err)
}
