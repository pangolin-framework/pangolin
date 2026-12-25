---
title: 最小限のログイン UI
sidebar_label: 最小ログイン UI
description: JSON クライアントを維持しながら、ホストでログイン、MFA、同意、ログアウトを処理します。
---

:::tip[New in v0.9.0]
本ガイドは **v0.10.0** を対象としています。OIDC Server サブモジュールは `go get github.com/pangolin-framework/pangolin/modules/oidcserver@v0.10.0` でインストールできます。
:::

## 次のリクエストの送り先

既定の応答は JSON です。Cookie を保持し、**最新の応答**にある同一オリジンの `action` に `application/x-www-form-urlencoded` で送信します。毎回新しい `csrf` を使います。

| `step` | フィールド | 処理 |
|---|---|---|
| `login` | `username`、`password`、`csrf` | 必要な追加認証をバックエンドが判定 |
| `mfa` | `code`、`csrf` | 登録済みの認証アプリまたは復旧コードを使用。パスワードや登録は不要 |
| `consent` | `decision=allow` または `decision=deny`、`csrf` | コードまたは `access_denied` を返す |

同一テナントのセッションが鮮度と強度の条件を満たす場合は認証情報の入力を省略できます。`prompt=login` は再認証を求めます。`prompt=none` で `login_required` または `consent_required` が返った場合は対話式の認可を開始します。認証アプリの登録はログイン後の[アカウント設定](../accounts.md)で行います。

## ホストでログインフォームを表示する

[サーバーの登録](host.md)を済ませ、ホストの `routes.go` と同じパッケージに `login.go` を作成します。Go 標準ライブラリで JSON をフォームに変換します。ブラウザーが OP の HttpOnly Cookie を送るため JavaScript は不要です。

`mount` の `mux.Handle(prefix, server)` だけを次の行に変更します。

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
<html lang="ja"><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Product}}</title>
<main>
<form method="post" action="{{.Action}}">
  <input type="hidden" name="csrf" value="{{.CSRF}}">
  {{if eq .Step "login"}}
    <h1>ログイン · {{.Client}}</h1>
    {{if .ShowPassword}}
      <label>アカウント <input name="username" autocomplete="username" required></label>
      <label>パスワード <input name="password" type="password" autocomplete="current-password" required></label>
      <button>ログイン</button>
    {{end}}
    {{range .Providers}}
      <button name="provider" value="{{.ID}}" formnovalidate>{{.Label}}</button>
    {{end}}
  {{else if eq .Step "mfa"}}
    <h1>確認</h1>
    {{if .InvalidFactor}}<p role="alert">コードを確認してください。</p>{{end}}
    <label>確認コードまたは復旧コード <input name="code" autocomplete="one-time-code" required></label>
    <button>確認</button>
  {{else if eq .Step "consent"}}
    <h1>アクセスの確認 · {{.Client}}</h1>
    <p>{{.Account}} → {{.RedirectHost}}</p>
    <p>Scope: {{.Scopes}}</p>
    {{if .Resource}}<p>Resource: {{.Resource}}</p>{{end}}
    {{if .Owner}}<p>Owner: {{.Owner}}</p>{{end}}
    {{if .IncludeTenantID}}<p>ID Token: tenant_id</p>{{end}}
    {{range .UserInfoClaims}}<p>UserInfo: {{.}}</p>{{end}}
    <button name="decision" value="allow">許可</button>
    <button name="decision" value="deny">拒否</button>
  {{else if eq .Step "logout"}}
    <button name="decision" value="logout">ログアウトを確認</button>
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

RP から認可を開始します。HTML を要求するブラウザーにはアカウント入力欄や利用可能な外部認証が表示されます。セッションが有効な場合は直接同意に進むことがあります。エラー、リダイレクト、204 応答はそのまま返します。CLI は JSON を要求するためフォームは開きません。

`Set-Cookie` と `Cache-Control: no-store` を維持します。送信先は OP が返した同一オリジンのパスです。`same-origin` により同一オリジンへの POST で送信元が保持されます。ホストと OP は同一の HTTPS オリジンで提供します。`html/template` はクライアント名をエスケープします。入力値や認可コード付き URL はログに残さないでください。

次へ　[SSO、拡張とトラブルシューティング](operations.md)
