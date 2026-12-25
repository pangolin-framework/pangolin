---
title: Minimal sign-in UI
sidebar_label: Minimal Login UI
description: Handle sign-in, MFA, consent and logout in your host while keeping JSON clients.
---

:::tip[New in v0.9.0]
This guide targets **v0.10.0**. Install the OIDC Server Go sub-module via `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0`.
:::

## Where to send the next request

The OP returns JSON by default. Retain cookies and submit `application/x-www-form-urlencoded` to the **latest** same-origin `action` with its current `csrf`.

| `step` | Fields | Result |
|---|---|---|
| `login` | `username`, `password`, `csrf` | The backend decides whether the account needs another factor |
| `mfa` | `code`, `csrf` | Use an existing authenticator or recovery code. No password or enrollment |
| `consent` | `decision=allow` or `decision=deny`, `csrf` | Return a code or `access_denied` |

A fresh same-tenant session with sufficient assurance can skip credentials. `prompt=login` requests reauthentication. After `login_required` or `consent_required` with `prompt=none`, start an interactive request. Enrollment belongs in authenticated [account settings](../accounts.md).

## Render a sign-in form in your host

First [mount the provider](host.md). Create `login.go` in your own application in the same package as `routes.go`. This standard library example converts interaction JSON into native forms. The browser returns the OP’s HttpOnly cookies without JavaScript.

In `mount` replace only `mux.Handle(prefix, server)` with the following line.

```go
mux.Handle(prefix, withLogin(server, prefix))
```

```go title="login.go"
package main

import (
	"bytes"
	"encoding/json"
	"html/template"
	"net/http"
	"strings"

	op "github.com/pangolin-framework/pangolin/modules/oidcserver"
)

var form = template.Must(template.New("interaction").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Product}}</title>
<main>
<form method="post" action="{{.Action}}">
  <input type="hidden" name="csrf" value="{{.CSRF}}">
  {{if eq .Step "login"}}
    <h1>Sign in · {{.Client}}</h1>
    {{if .ShowPassword}}
      <label>Account <input name="username" autocomplete="username" required></label>
      <label>Password <input name="password" type="password" autocomplete="current-password" required></label>
      <button>Sign in</button>
    {{end}}
    {{range .Providers}}
      <button name="provider" value="{{.ID}}" formnovalidate>{{.Label}}</button>
    {{end}}
  {{else if eq .Step "mfa"}}
    <h1>Verify</h1>
    {{if .InvalidFactor}}<p role="alert">Incorrect code. Try again.</p>{{end}}
    <label>Verification or recovery code <input name="code" autocomplete="one-time-code" required></label>
    <button>Verify</button>
  {{else if eq .Step "consent"}}
    <h1>Confirm access · {{.Client}}</h1>
    <p>{{.Account}} → {{.RedirectHost}}</p>
    <p>Scope: {{.Scopes}}</p>
    {{if .Resource}}<p>Resource: {{.Resource}}</p>{{end}}
    {{if .Owner}}<p>Owner: {{.Owner}}</p>{{end}}
    {{if .IncludeTenantID}}<p>ID Token: tenant_id</p>{{end}}
    {{range .UserInfoClaims}}<p>UserInfo: {{.}}</p>{{end}}
    <button name="decision" value="allow">Allow</button>
    <button name="decision" value="deny">Deny</button>
  {{else if eq .Step "logout"}}
    <button name="decision" value="logout">Confirm sign-out</button>
  {{end}}
</form>
</main></html>`))

type reply struct {
	bytes.Buffer
	header http.Header
	status int
}

func (r *reply) Header() http.Header    { return r.header }
func (r *reply) WriteHeader(status int) { r.status = status }

func withLogin(next http.Handler, prefix string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, prefix)
		interactive := path == "authorize" || strings.HasPrefix(path, "authorize/") ||
			path == "logout" || strings.HasPrefix(path, "logout/") || path == "external/callback"
		if !interactive || !strings.Contains(r.Header.Get("Accept"), "text/html") {
			next.ServeHTTP(w, r)
			return
		}

		res := &reply{header: w.Header(), status: http.StatusOK}
		next.ServeHTTP(res, r)
		if res.status != http.StatusOK || res.Header().Get("Content-Type") != "application/json" {
			w.WriteHeader(res.status)
			res.WriteTo(w)
			return
		}

		var step op.Interaction
		var page bytes.Buffer
		if json.Unmarshal(res.Bytes(), &step) != nil || step.CSRF == "" ||
			!strings.HasPrefix(step.Action, prefix) || form.Execute(&page, step) != nil {
			http.Error(w, "Invalid interaction", http.StatusBadGateway)
			return
		}
		w.Header().Del("Content-Length")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Referrer-Policy", "same-origin")
		page.WriteTo(w)
	})
}
```

Start authorization from the RP in a browser that accepts HTML. The form offers credentials or available upstream providers. An existing session may go straight to consent. Protocol errors, redirects and 204 responses pass through unchanged. The CLI requests JSON and will not open the form.

Keep `Set-Cookie` and `Cache-Control: no-store`. Submit to the same-origin path returned by the OP. The `same-origin` policy preserves the origin on same-origin POSTs. Serve both endpoints on the same HTTPS origin. `html/template` escapes dynamic client names. Never log form data or callback URLs containing codes.

Next　[SSO, extensions and troubleshooting](operations.md)
