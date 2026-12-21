package oidcserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
	store "github.com/pangolin-framework/pangolin/modules/oidcserver/database"
	ui "github.com/pangolin-framework/pangolin/modules/oidcserver/interactionui"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/scope"
	"golang.org/x/oauth2"
)

func webFixture(t *testing.T, issuer, tenant string) op.Config {
	kr := must(keyring.NewManager(must(keyring.NewMemoryStore()), keyring.WithAutoInit(map[string]keyring.Algorithm{keyring.PurposeJWTSigning: keyring.AlgHS256, keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM})))
	must(kr.Rotate(t.Context(), "oidc."+tenant, keyring.AlgRS256))
	n := openNode(t, "sqlite", t.TempDir()+"/web.db", kr)
	return op.Config{Tenant: tenant, Issuer: issuer, Product: "Example <Portal>", UserAudience: "reports", ServiceAudience: "workers", Clock: clock.System(), Identity: n.svc, UOW: n.mgr, Store: must(store.New(n.d, must(keyring.NewAESGCMEncryptor(kr, true)))), Keys: kr, Audit: audit.NewRecorder(n.d), Authorize: func(context.Context, op.Access) error { return nil }}
}

// The external suite reaches the real OP handler in an isolated test network.
// No management route is exposed. Only the optional Basic suite seeds clients.
func TestDiscoveryFixture(t *testing.T) {
	if os.Getenv("OIDC_DISCOVERY_FIXTURE") != "1" {
		return
	}
	cfg := webFixture(t, "https://oidcc-provider:3000/t/alpha", "alpha")
	cfg.Scopes = []string{"api.read"}
	cfg.UI = must(ui.New(nil))
	cfg.ACR, cfg.UserInfo = &assurance{}, &directory{}
	s := must(op.New(t.Context(), cfg))
	if path := os.Getenv("OIDC_BASIC_SECRET_FILE"); path != "" {
		must(cfg.Identity.(*identity.Service).Register(t.Context(), identity.RegisterRequest{TenantID: cfg.Tenant, Username: "demo", Email: "demo@example.org", Password: "Test-only-3xy!"}))
		const callback = "https://localhost.emobix.co.uk:8443/test/a/pangolingate/callback"
		secret := createRP(t, s, cfg.Issuer, cfg.Tenant, "demo", callback, func(c *op.Client) { c.ReuseConsent = true; c.UserInfoClaims = []string{"name"} })
		ok(os.WriteFile(path, []byte(secret), 0600))
		third := createRP(t, s, cfg.Issuer, cfg.Tenant, "formclient", callback, func(c *op.Client) { c.TokenEndpointAuthMethod = "client_secret_post" })
		ok(os.WriteFile(path+"3", []byte(third), 0600))
		second := createRP(t, s, cfg.Issuer, cfg.Tenant, "other", callback)
		ok(os.WriteFile(path+"2", []byte(second), 0600))
	}
	server := &http.Server{Addr: ":3000", Handler: s, ReadHeaderTimeout: 5 * time.Second}
	t.Fatal(server.ListenAndServeTLS("/cert", "/key"))
}

type branded struct{ ui.InteractionUI }

func (b branded) Render(ctx context.Context, v ui.View) ([]byte, error) {
	v.Product = "Replaced"
	return b.InteractionUI.Render(ctx, v)
}

func TestBrowserMatrix(t *testing.T) {
	if os.Getenv("OIDC_PLAYWRIGHT") == "" {
		return
	}
	ctx := t.Context()
	mux := http.NewServeMux()
	mux.HandleFunc("/oidc-brand/example.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		fmt.Fprint(w, `<svg xmlns="http://www.w3.org/2000/svg" width="12" height="12"/>`)
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	var fixtures []map[string]any
	for _, mode := range []string{"builtin", "override", "replaced", "headless"} {
		for _, management := range []bool{false, true} {
			tenant := fmt.Sprintf("%s-%t", mode, management)
			path := "/t/" + tenant
			issuer := srv.URL + path
			cfg := webFixture(t, issuer, tenant)
			cfg.Brand = ui.Brand{Language: "zh-Hant", Palette: "ocean", Background: "mist", Logo: "example"}
			switch mode {
			case "builtin":
				cfg.UI = must(ui.New(nil))
			case "override":
				cfg.UI = must(ui.New(fstest.MapFS{"login.html": {Data: []byte(`<h2>Custom</h2><input name="username"><input type="password" name="password"><button>Sign in</button>`)}}))
			case "replaced":
				cfg.UI = branded{must(ui.New(nil))}
			}
			id := cfg.Identity.(*identity.Service)
			user := must(id.Register(ctx, identity.RegisterRequest{TenantID: tenant, Username: "demo", Email: "demo@example.org", Password: "Test-only-3xy!"}))
			var recovery string
			if mode == "builtin" || mode == "headless" {
				enrollment := must(id.EnrollTOTP(ctx, tenant, user.ID, "Example"))
				otp, _, err := identity.GenerateTOTPCode(enrollment.Secret, cfg.Clock.Now())
				ok(err)
				recovery = must(id.ConfirmTOTP(ctx, tenant, user.ID, otp))[0]
			}
			svc := must(op.New(ctx, cfg))
			admin := must(svc.Admin(srv.URL, func(r *http.Request) (context.Context, error) {
				if r.Header.Get("X-Test") != "setup" {
					return nil, fmt.Errorf("not authenticated")
				}
				return scope.NewTenantResolver(func(context.Context) (scope.PrincipalRef, string, bool) {
					return scope.PrincipalRef{Kind: "user", ID: "fixture"}, tenant, true
				}).Bind(r.Context(), scope.ScopeRef{TenantID: tenant, Kind: "tenant", ID: tenant})
			}))
			for _, name := range []string{"one", "two"} {
				payload := must(json.Marshal(op.Client{ID: name, Name: "Test <RP>", Kind: "public", Scopes: []string{"openid"}, RedirectURIs: []string{"https://" + name + ".example.org/cb"}}))
				r := httptest.NewRequest("POST", issuer+"/api/v1/oidc-admin/clients", strings.NewReader(string(payload)))
				r.Header.Set("X-Test", "setup")
				r.Header.Set("Origin", srv.URL)
				r.Header.Set("Content-Type", "application/json")
				out := httptest.NewRecorder()
				admin.ServeHTTP(out, r)
				if out.Code != 201 {
					t.Fatal("fixture registration", out.Code)
				}
			}
			if management {
				mux.Handle(path+"/api/v1/oidc-admin/", admin)
			}
			mux.Handle(path+"/", svc)
			verifier := oauth2.GenerateVerifier()
			fixtures = append(fixtures, map[string]any{"issuer": issuer, "management": management, "mode": mode, "recovery": recovery, "verifier": verifier, "challenge": oauth2.S256ChallengeFromVerifier(verifier)})
		}
	}
	cmd := exec.CommandContext(ctx, "node", "testdata/browser.mjs")
	cmd.Stdin = strings.NewReader(string(must(json.Marshal(fixtures))))
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
