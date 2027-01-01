---
title: HTTP Middleware 組裝與 DI 綁定
sidebar_label: Middleware 與 DI
description: 使用 transport/http 的 Application、BuildAround、BindService 與 BindHandler 顯式組裝原生 HTTP middleware 鏈，並掌握官方中介順序與五模組安全標頭建議。
---

:::tip[New in v0.9.0]
`transport/http` 於 **v0.9.0** 新增純選配的原生 `func(http.Handler) http.Handler` 組裝器與 DI 綁定 API。所有既有模組維持零強制遷移，預設**不掛載任何 middleware、安全標頭或路徑豁免清單**。
:::

## 1. 宿主獨佔順序與兩條組裝路徑

宿主對每一個 `Use` 呼叫、層級與順序擁有唯一控制權。進入順序為：

`全域 Use（註冊順序） → 外群組 → 內群組 → 單路由 local → Handler`

返回時依反向展開；任何 middleware 短路回應時，內層中介與終端不會執行，控制權直接回到外層。

| 路徑 | 方法 | 用途與邊界 |
|---|---|---|
| 包裝既有入口 | `BuildAround(existing)` | 直接包裹既有 `ServeMux`、`VersionedRouter` 或協定伺服器；僅允許全域 `Use`，拒絕註冊路由或群組，完整保留既有 `404`/`405`/redirect 行為 |
| 建立新路由 | `Group()` / `Handle()` / `Build()` | 透過 `http.NewServeMux()` 組裝新路由；`Group()` 僅繼承中介層、**不拼接 URL 前綴**；全域中介會在路由比對前執行（可觀測 `404`/`405`） |

`Build()` 與 `BuildAround()` 皆一次性封存 `Application`，失敗時不會發布半成品。

## 2. 完整範例：無 DI 組裝（`BuildAround` 與 `Group` / `Build`）

以下範例同時示範保留既有入口的 `BuildAround` 與使用 `Group` 掛載群組標頭的新路由 `Build`：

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

## 3. 完整範例：DI 綁定（`BindService` / `BindHandler`）

`transport/http` 不公開裸 `UseService[T]`，以避免跨模組或跨 Host 誤綁。模組在 `Configure` 內透過 `BindService[Owner, T]` 與 `BindHandler[Owner, T]` 註冊 `Operation` 級相依（缺少相依將於 `Seal` 階段即報錯），並於 `Start` 內透過 `NewApplicationWithRuntime(rt)` 與 `ServerParticipant.Wrap` 顯式掛載：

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

- `NewApplicationWithRuntime(rt)` 只擷取 `rt.OpenScope`，不保留 `Runtime` 或註冊把手。
- 若鏈上存在任一 DI 綁定，每個請求在 admission 通過後只開一個 `Operation` scope（經私有 `ambient.Var[di.Scope]` 傳遞），無論成功、短路、取消或 panic 皆以 `context.WithoutCancel(r.Context())` defer 關閉。
- 跨 Host 誤用綁定閉包時，私有 token 不符會回傳安全的 `500` 問題回應。

## 4. 安全不變量與官方中介順序

搭配 [HTTP 請求管線與 Endpoints](http-and-audit.md) 與 [反向代理信任與安全標頭](http-hardening.md) 時，受保護的 `Pipeline`／`Endpoints` 一律維持 `Authenticate → ResolveTenant → ResolveScope` 固定順序，且 commit 成功後才寫 `2xx`、未知提交結果回傳 `UOW_COMMIT_UNKNOWN`。`ServerParticipant.Wrap` 必須保持在最外層負責 admission 與 drain。

| 中介 | 需要的前置資料 | 建議位置 | 錯序／誤用後果 |
|---|---|---|---|
| `ClientMiddleware` | 可信代理 CIDR（`NewClientResolver`） | 全域或指定入口最外層 | 下游讀不到可信 `ClientInfo`（真實來源 IP 與轉送 HTTPS） |
| `ratelimit.Middleware` | `DimensionIP` 需 `ClientInfo`；租戶維度需 `scope.Binding` | IP 規則於 `ClientMiddleware` 後；租戶規則於可信 binding 後 | 缺維度資料時該規則被略過，其餘有效規則仍執行 |
| `features.RequireFeatureMiddleware` | 有效 `scope.Binding` | 已驗證鏈內（`propagation.Middleware` 後） | 尚未取得 Scope 即拒絕（`403`）；公開端點請改於 `WithEntry` 呼叫 `RequireFeature` |
| `propagation.Middleware` | 合法簽章金鑰與 `ScopeResolver` | 僅限指定內部服務路徑 | 缺值或未授權會短路（`401`/`403`）；不可用於匿名或公開端點 |
| `i18n.Middleware` | 語言協商無前置；租戶時區需 `scope.Binding` | 外層可先協商語言 | 外層讀不到內層才安裝的租戶時區 |
| `SecurityHeaders` | 轉送 HTTPS HSTS 需 `ClientInfo` | 目標 API 群組或單一路由 | 同名標頭內層會覆寫外層；全域套用會覆蓋互動頁／協定入口 |

## 5. 五個模組的安全標頭建議與回退

- **`objecttags`、`objectversioning`、`serialnumber`**：預設不掛安全標頭；若宿主明確採用，請僅掛在目標 API 群組或單一端點。
- **`oidcserver`**：保留於通用標頭鏈之外，避免預設 CSP／`Referrer-Policy`／`X-Frame-Options` 覆蓋協定端點與互動登入頁。
- **`realtime`（SignalR）**：讓 `OPTIONS`、negotiate 與 WebSocket 升級保留於通用標頭鏈之外。
- **HSTS 與回退**：若由反向代理統一送出 HSTS，請將 `SecurityHeadersConfig.HSTS` 明確設為空字串。回退時移除選配包裝即可；瀏覽器已快取的 HSTS 須待到期後才失效。

## 6. 靜態順序檢查工具

開發期間可執行 `pangolin middleware-check -dir .` 或呼叫 `tools/archguard.CheckMiddlewareOrder` 偵測已證明的中介錯序（單獨警告結束碼為 `0`，不會自動改寫程式）。詳見 [架構護欄（archguard）與 AI 防禦反模式](../reference/archguard-and-anti-patterns.md)。

強型別啟動設定搭配方式請見 [強型別啟動設定（Options）](../fundamentals/options.md)。


---

## 7. CORS、Session CSRF 與受控串流端點（`transport/http`）

- **Fail-Closed `CORS`（`NewCORSMiddleware`）**：拒絕空設定與 `*` 併用 `AllowCredentials: true`；Origin 須符合 `http(s)://host[:port]`；始終附加 `Vary: Origin`，非白名單 Origin 不回傳任何 `Access-Control-Allow-*` 標頭，預檢回 `204` 且 `MaxAge <= 24h`。
- **Session `CSRF`（`NewCSRFProtector` / `SessionCSRFCredentials`）**：檢查 `Sec-Fetch-Site` 與 `Origin`/`Referer`，並以 `security/keyring` HMAC 驗證 `<kid>.<base64url-hmac>` Token（支援 `X-CSRF-Token` 與有界 `_csrf` 表單並還原 `r.Body`）。
- **受控串流端點**：`SSEEndpoint` 於送出 `200` 前先執行完整 `admit` 與零 UOW 檢查，以 `ResponseController.SetWriteDeadline`、`clock.EffectiveTimer` 心跳與 `runtime.BeforeCancel` 優雅結束；`StreamUploadEndpoint` 使用 `MaxBytesReader` + `MultipartReader`；`StreamDownloadEndpoint` 強制 RFC 6266 安全檔名與 `nosniff`。
