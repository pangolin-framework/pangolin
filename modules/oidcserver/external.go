package oidcserver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	g "github.com/luikyv/go-oidc/pkg/goidc"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

// externalState binds one upstream state to one browser and one pending
// interaction. It never stores an upstream credential or a password.
type externalState struct {
	Interaction, Provider, Browser string
	Used                           bool
}

type continuation struct {
	id, token string
}

func (s *Server) pending(ctx context.Context, link externalState) (*g.AuthnSession, int64, ExternalMethod, error) {
	x, v, e := load[g.AuthnSession](ctx, s.cfg.Store, "interaction", link.Interaction)
	if e != nil || v == 0 || x.ID != link.Interaction || x.Status != g.StatusPending || int64(x.ExpiresAt) <= s.cfg.Clock.Now().Unix() {
		return nil, 0, ExternalMethod{}, denied
	}
	client, revision, e := load[clientRecord](ctx, s.cfg.Store, "client", x.ClientID)
	if e != nil || revision == 0 || client.Client.Disabled || x.Store["revision"] != fmt.Sprint(revision) || !s.validClient(client.Client) {
		return nil, 0, ExternalMethod{}, denied
	}
	methods, e := s.methods(ctx, &x)
	method, ok := methods.External[link.Provider]
	if e != nil || !ok || s.cfg.Authorize(ctx, Access{Action: "login.external", Resource: link.Provider, ClientID: x.ClientID, Scopes: x.Scopes}) != nil {
		return nil, 0, ExternalMethod{}, denied
	}
	return &x, v, method, nil
}

// Claim the login step before any network I/O. If an IdP or commit fails,
// restart authorization instead of replaying the original credentials.
func (s *Server) beginExternal(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/authorize/")
	link := externalState{Interaction: id, Provider: r.PostForm.Get("provider"), Browser: digest(cookie(r, id))}
	var method ExternalMethod
	e := s.cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		x, v, m, e := s.pending(c, link)
		if e != nil {
			return e
		}
		proof, _ := x.Store["proof"].(string)
		if x.Store["step"] != "login" || !validProof(r, id, proof) {
			return denied
		}
		method = m
		delete(x.Store, "proof")
		x.Store["step"] = "external"
		x.Store["provider"] = link.Provider
		return save(c, s.cfg.Store, "interaction", id, v, x)
	})
	if e != nil {
		w.WriteHeader(403)
		return
	}
	target, state, e := method.Begin(ctx)
	u, parseErr := url.Parse(target)
	if e != nil || parseErr != nil || !validRedirect(target) || state == "" || u.Query().Get("state") != state || u.Query().Get("redirect_uri") != s.cfg.Issuer+"/external/callback" {
		unavailable(w)
		return
	}
	e = s.cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		return save(c, s.cfg.Store, "external", digest(state), 0, link)
	})
	if e != nil {
		unavailable(w)
		return
	}
	if browserReturn(w, r, s.cfg.UI, target) {
		return
	}
	w.Header().Set("Location", target)
	w.WriteHeader(http.StatusSeeOther)
}

func (s *Server) completeExternal(ctx context.Context, r *http.Request) (continuation, error) {
	state, code := r.Form.Get("state"), r.Form.Get("code")
	if state == "" || code == "" || r.Form.Has("error") {
		return continuation{}, denied
	}
	var method ExternalMethod
	var result continuation
	key := digest(state)
	e := s.cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(c context.Context) error {
		if e := s.cfg.Store.Lock(c, "external", key); e != nil {
			return e
		}
		link, v, e := load[externalState](c, s.cfg.Store, "external", key)
		if e != nil || v == 0 || link.Used || cookie(r, link.Interaction) == "" || link.Browser != digest(cookie(r, link.Interaction)) {
			return denied
		}
		x, _, m, e := s.pending(c, link)
		if e != nil || x.Store["step"] != "external" || x.Store["provider"] != link.Provider {
			return denied
		}
		result.id, method = link.Interaction, m
		link.Used = true
		return save(c, s.cfg.Store, "external", key, v, link)
	})
	if e != nil {
		return continuation{}, e
	}
	result.token, e = method.Complete(ctx, state, code)
	if e != nil || result.token == "" {
		return continuation{}, denied
	}
	return result, nil
}
