---
title: 最小登入 UI
sidebar_label: 最小登入 UI
description: 在宿主用 Go 表單處理登入、MFA、同意與登出，保留 JSON 客戶端。
---

:::tip[New in v0.9.0]
本篇對應 **v0.10.0**。OIDC Server 為獨立 Go 子模組，可透過 `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0` 安裝。
:::

## 登入時，下一個請求要送到哪裡？

預設以 JSON 回傳互動步驟。瀏覽器保留 Cookie，依 **當次回應** 的 `action` 在 OP 同源以 `application/x-www-form-urlencoded` 送出表單。每次都帶最新的 `csrf`，不要把第一次的值沿用到第二步。

| `step` | 表單欄位 | 後續行為 |
|---|---|---|
| `login` | `username`、`password`、`csrf` | 後端依帳號及政策決定是否補驗 |
| `mfa` | `code`、`csrf` | 輸入已綁定驗證器的驗證碼或復原碼。此步驟不收密碼，也不註冊驗證器 |
| `consent` | `decision=allow` 或 `decision=deny`、`csrf` | 同意後回到登記的網址，拒絕則回傳 `access_denied` |

已有同租戶、有效且符合驗證強度與時間要求的 Session 時，可以跳過帳密步驟。`prompt=login` 會要求重新登入。`prompt=none` 遇到 `login_required` 或 `consent_required` 時，應重新發起可互動的授權請求。驗證器綁定屬於已登入使用者的[帳號設定](../accounts.md)。

## 宿主如何顯示登入表單

先完成[服務掛載](host.md)。只在自己的應用建立 `login.go`，與 `routes.go` 使用同一個 package。下例用 Go 標準庫把本機 OP 的互動 JSON 轉成原生表單，不需要 JavaScript。瀏覽器會自動帶回 OP 設定的 HttpOnly Cookie。

在 `mount` 將 `mux.Handle(prefix, server)` 這一行換成下列程式碼。其他路由維持原樣。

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
<html lang="zh-Hant"><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Product}}</title>
<main>
<form method="post" action="{{.Action}}">
  <input type="hidden" name="csrf" value="{{.CSRF}}">
  {{if eq .Step "login"}}
    <h1>登入 · {{.Client}}</h1>
    {{if .ShowPassword}}
      <label>帳號 <input name="username" autocomplete="username" required></label>
      <label>密碼 <input name="password" type="password" autocomplete="current-password" required></label>
      <button>登入</button>
    {{end}}
    {{range .Providers}}
      <button name="provider" value="{{.ID}}" formnovalidate>{{.Label}}</button>
    {{end}}
  {{else if eq .Step "mfa"}}
    <h1>驗證</h1>
    {{if .InvalidFactor}}<p role="alert">驗證碼不正確，請再試一次。</p>{{end}}
    <label>驗證碼或復原碼 <input name="code" autocomplete="one-time-code" required></label>
    <button>驗證</button>
  {{else if eq .Step "consent"}}
    <h1>確認授權 · {{.Client}}</h1>
    <p>{{.Account}} → {{.RedirectHost}}</p>
    <p>Scope: {{.Scopes}}</p>
    {{if .Resource}}<p>Resource: {{.Resource}}</p>{{end}}
    {{if .Owner}}<p>Owner: {{.Owner}}</p>{{end}}
    {{if .IncludeTenantID}}<p>ID Token: tenant_id</p>{{end}}
    {{range .UserInfoClaims}}<p>UserInfo: {{.}}</p>{{end}}
    <button name="decision" value="allow">同意</button>
    <button name="decision" value="deny">拒絕</button>
  {{else if eq .Step "logout"}}
    <button name="decision" value="logout">確認登出</button>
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

從報表系統發起授權，瀏覽器要求 HTML 時會看到帳密欄位或可用的外部登入方式。若已有有效的 Session，可能直接進入同意步驟。範例只處理互動回應，會原樣轉送協定錯誤、轉址和登出成功的 204。命令列範例指定 JSON，因此不會打開表單。

保留 `Set-Cookie` 與 `Cache-Control: no-store`。表單送到 OP 給的同源路徑，`same-origin` 讓瀏覽器在同源 POST 保留來源。主機和 OP 必須使用同一 HTTPS 來源。`html/template` 會跳脫 Client 名稱等動態內容。請勿記錄表單內容或帶授權碼的回呼網址。

下一篇　[SSO、擴充與排錯](operations.md)
