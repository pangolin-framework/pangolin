---
title: HTTP ミドルウェアと DI バインディング
sidebar_label: Middleware と DI
description: transport/http の Application・BuildAround・BindService・BindHandler でネイティブ HTTP ミドルウェアチェーンを明示的に組み立て、公式順序規則と 5 モジュールのセキュリティヘッダー推奨事項を確認します。
---

:::tip[New in v0.9.0]
`transport/http` は **v0.9.0** でオプトインのネイティブ `func(http.Handler) http.Handler` アセンブラと DI バインディングを追加しました。既存モジュールの移行は不要で、**ミドルウェア・セキュリティヘッダー・パス除外リストは既定で一切マウントされません**。
:::

## 1. ホスト所有の順序と 2 つの組立パス

すべての `Use` 呼び出し・レイヤー・順序はホストが一元的に制御します。リクエストは次の順で入ります：

`グローバル Use（登録順） → 外側グループ → 内側グループ → ルート局所 → Handler`

レスポンスは逆順に戻ります。途中のミドルウェアが短絡応答を返した場合、内側のミドルウェアと終端ハンドラーは実行されません。

| パス | メソッド | 用途と境界 |
|---|---|---|
| 既存入口をラップ | `BuildAround(existing)` | 既存の `ServeMux`・`VersionedRouter`・プロトコルサーバーを直接ラップ。グローバル `Use` のみ許可し、グループやルート追加を拒否し、既存の `404`/`405`/redirect を保持 |
| 新規ルートを構築 | `Group()` / `Handle()` / `Build()` | `http.NewServeMux()` 上に新規ルートを構成。`Group()` はミドルウェアのみ継承し **URL プレフィックスは連結しません**。グローバルミドルウェアはルート照合前（`404`/`405` を含む）に実行 |

`Build()` と `BuildAround()` はどちらも一度だけ `Application` を封じ、失敗時に不完全なハンドラーを公開しません。

## 2. 完全な例：DI なしの組立（`BuildAround` と `Group` / `Build`）

次の例では、既存ハンドラーをラップする `BuildAround` と、グループ単位のヘッダーを付与する `Build` を両方示します：

```go
package example

import (
	"net/http"

	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

func WrapExisting(existing http.Handler, proxy *pghttp.ClientResolver) (http.Handler, error) {
	a := pghttp.NewApplication()
	if err := a.Use(pghttp.ClientMiddleware(proxy)); err != nil {
		return nil, err
	}
	return a.BuildAround(existing)
}

func BuildRoutes(command http.Handler, proxy *pghttp.ClientResolver, metrics pghttp.Middleware) (http.Handler, error) {
	a := pghttp.NewApplication()
	if err := a.Use(pghttp.ClientMiddleware(proxy)); err != nil {
		return nil, err
	}
	api := a.Group()
	if err := api.Use(pghttp.SecurityHeaders(pghttp.DefaultSecurityHeadersConfig())); err != nil {
		return nil, err
	}
	if err := api.Handle("POST /books", command, metrics); err != nil {
		return nil, err
	}
	return a.Build()
}
```

## 3. 完全な例：DI バインディング（`BindService` / `BindHandler`）

`transport/http` は誤バインド防止のため裸の `UseService[T]` を公開しません。モジュールの `Configure` で `BindService[Owner, T]` と `BindHandler[Owner, T]` を登録し（依存欠如は `Seal` 時に検出）、`Start` 内で `NewApplicationWithRuntime(rt)` と `ServerParticipant.Wrap` を使って明示的に接続します：

```go
package example

import (
	"context"
	"net/http"

	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/runtime"
	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

type AuditMiddleware struct{}

func (m *AuditMiddleware) Wrap(next http.Handler) http.Handler {
	return next
}

type BooksHandler struct{}

func (h *BooksHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

type ServerModule struct {
	useAudit    func(*pghttp.Application) error
	handleBooks func(*pghttp.Application, string, ...pghttp.Middleware) error
	Handler     http.Handler
}

func (m *ServerModule) Configure(b module.RootBuilder) error {
	if err := module.AddOperation(b.Services(), func() *AuditMiddleware {
		return &AuditMiddleware{}
	}); err != nil {
		return err
	}
	if err := module.AddOperation(b.Services(), func() *BooksHandler {
		return &BooksHandler{}
	}); err != nil {
		return err
	}
	var err error
	m.useAudit, err = pghttp.BindService[ServerModule, *AuditMiddleware](b)
	if err != nil {
		return err
	}
	m.handleBooks, err = pghttp.BindHandler[ServerModule, *BooksHandler](b)
	return err
}

func (m *ServerModule) Start(ctx context.Context, rt module.Runtime) error {
	p := pghttp.NewServerParticipant(nil)
	if err := runtime.RegisterParticipant(rt, p); err != nil {
		return err
	}
	a, err := pghttp.NewApplicationWithRuntime(rt)
	if err != nil {
		return err
	}
	if err := m.useAudit(a); err != nil {
		return err
	}
	if err := m.handleBooks(a, "GET /books"); err != nil {
		return err
	}
	h, err := a.Build()
	if err != nil {
		return err
	}
	m.Handler = p.Wrap(h)
	return nil
}
```

- `NewApplicationWithRuntime(rt)` は `rt.OpenScope` のみを保持し、`Runtime` や登録ハンドルを保持しません。
- DI バインディングが存在する場合、admission 通過後にリクエストあたり 1 つの `Operation` scope を開き（非公開 `ambient.Var[di.Scope]` 経由）、成功・短絡・キャンセル・panic のいずれでも `context.WithoutCancel(r.Context())` で defer クローズします。
- 別 Host へバインド済みクロージャを流用した場合はトークン検証で失敗し、安全な `500` 問題応答を返します。

## 4. セキュリティ不変条件と公式ミドルウェア順序

[HTTP リクエストパイプラインと Endpoints](http-and-audit.md) および [リバースプロキシ信頼解決とセキュリティヘッダー](http-hardening.md) と併用する場合、保護された `Pipeline`／`Endpoints` は `Authenticate → ResolveTenant → ResolveScope` の固定順序を維持し、コミット成功後にのみ `2xx` を返却し、結果不明時は `UOW_COMMIT_UNKNOWN` を返します。admission と drain のため `ServerParticipant.Wrap` は最外層に配置してください。

| ミドルウェア | 前提データ | 推奨レイヤー | 順序誤り／誤用の影響 |
|---|---|---|---|
| `ClientMiddleware` | 信頼プロキシ CIDR（`NewClientResolver`） | 最外層グローバルまたは対象入口 | 下流が信頼できる `ClientInfo`（実 IP／転送 HTTPS）を読めない |
| `ratelimit.Middleware` | `DimensionIP` は `ClientInfo`、テナント次元は `scope.Binding` | IP 規則は `ClientMiddleware` の後、テナント規則は信頼できる binding の後 | 前提データのない規則はスキップされ、残りの規則のみ実行される |
| `features.RequireFeatureMiddleware` | 有効な `scope.Binding` | 認証済みチェーン内（`propagation.Middleware` の後） | Scope 確立前に拒否（`403`）。公開エンドポイントは `WithEntry` 内で `RequireFeature` を呼ぶ |
| `propagation.Middleware` | 有効な署名鍵と `ScopeResolver` | 専用の内部サービスパスのみ | 欠落や未認可で短絡（`401`/`403`）。匿名・公開ルートには使わない |
| `i18n.Middleware` | ロケール交渉は前提不要、テナントタイムゾーンは `scope.Binding` | 外層でロケール交渉可能 | 外層からは後段で設定されるテナントタイムゾーンを参照できない |
| `SecurityHeaders` | 転送 HTTPS の HSTS には `ClientInfo` | 対象 API グループまたは単一ルート | 同名ヘッダーは内側の `Header.Set` が上書きし、グローバル適用は対話画面やプロトコル入口を壊す恐れがある |

## 5. 5 モジュールのセキュリティヘッダー推奨事項とロールバック

- **`objecttags`・`objectversioning`・`serialnumber`**：既定ではセキュリティヘッダーを付与しません。有効化する場合は対象 API グループまたは個別エンドポイントのみに限定してください。
- **`oidcserver`**：既定の CSP／`Referrer-Policy`／`X-Frame-Options` がプロトコルエンドポイントや対話ログイン画面を上書きしないよう、汎用ヘッダーチェーンの外側に保ちます。
- **`realtime`（SignalR）**：`OPTIONS`・negotiate・WebSocket アップグレードを汎用ヘッダーチェーンの外側に保ちます。
- **HSTS とロールバック**：エッジプロキシ側で HSTS を管理する場合は `SecurityHeadersConfig.HSTS` を明示的に空文字列へ設定してください。ロールバックはオプトインのラッパーを外すだけで完了しますが、ブラウザにキャッシュされた HSTS は有効期限切れまで残ります。

## 6. 静的順序チェックツール

開発時は `pangolin middleware-check -dir .` または `tools/archguard.CheckMiddlewareOrder` で静的に証明された順序競合を検出できます（警告のみなら終了コード `0`、コードの自動書き換えは行いません）。詳細は [アーキテクチャガードレール（archguard）と AI アンチパターン対策](../reference/archguard-and-anti-patterns.md) を参照してください。

型付き起動オプションについては [型付き起動オプション（Options）](../fundamentals/options.md) を参照してください。


---

## 7. CORS・Session CSRF・制御付きストリーミング端点（`transport/http`）

- **Fail-Closed CORS（`NewCORSMiddleware`）**：空設定と `*` + `AllowCredentials: true` の併用を拒否し、`Vary: Origin` を常時付与。非許可 Origin には `Access-Control-Allow-*` を一切返しません。
- **Session CSRF（`NewCSRFProtector` / `SessionCSRFCredentials`）**：`Sec-Fetch-Site`・`Origin`/`Referer` に加え、`security/keyring` HMAC トークン（`X-CSRF-Token` または `r.Body` 復元付き `_csrf` フォーム）を検証します。
- **ストリーミング端点**：`SSEEndpoint` は `200 OK` 前に認証／認可と UOW 不在を確認し、`SetWriteDeadline`・`clock.EffectiveTimer` ハートビート・`runtime.BeforeCancel` 終了イベントに対応。`StreamUploadEndpoint` と `StreamDownloadEndpoint` で安全にファイル入出力します。
