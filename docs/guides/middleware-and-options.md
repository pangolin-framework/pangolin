# Middleware 與 Options 使用指南

本指南說明 panGOlin 0.9.0-dev 新增的兩項純選配組裝能力：`transport/http` 原生中介鏈（含 DI 綁定）與 `kernel/options` Root 強型別啟動設定。15 個既有模組維持零強制遷移，預設不掛載任何中介或安全標頭。

## 1. HTTP Middleware 組裝與順序規則

宿主擁有 `Use` 的完整控制權與執行次序：先註冊先進入、返回反序；跨層依「全域 → 外群組 → 內群組 → 單路由 → Handler」執行。若任一中介短路回應，內層中介與終端不會執行，控制權回到外層。

### 保留既有入口（`BuildAround`）

```go
package main

import (
	"net/http"

	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

func wrapExisting(existing http.Handler, proxy *pghttp.ClientResolver) (http.Handler, error) {
	a := pghttp.NewApplication()
	if err := a.Use(pghttp.ClientMiddleware(proxy)); err != nil {
		return nil, err
	}
	return a.BuildAround(existing)
}
```

### 建立新路由（`Group` / `Handle` / `Build`）

```go
package main

import (
	"net/http"

	pghttp "github.com/pangolin-framework/pangolin/transport/http"
)

func buildRoutes(command http.Handler, proxy *pghttp.ClientResolver, metrics pghttp.Middleware) (http.Handler, error) {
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

### 官方中介前置資料與錯序後果

| 中介 | 需要的前置資料 | 適用層級 | 錯序／誤用後果 |
|---|---|---|---|
| `ClientMiddleware` | 可信代理 CIDR（`NewClientResolver`） | 全域或指定入口 | 未先執行時，下游無法讀取可信 `ClientInfo`（來源 IP 與轉送 HTTPS）。 |
| `ratelimit.Middleware` | `DimensionIP` 需 `ClientInfo`；租戶維度需 `scope.Binding` | IP 規則於 `ClientMiddleware` 後；租戶規則於可信 binding 後 | 缺少維度資料時該規則會略過，其餘有效規則仍執行；建議於已驗證入口呼叫。 |
| `features.RequireFeatureMiddleware` | 有效 `scope.Binding` | 內部已驗證鏈（`propagation.Middleware` 後） | 在取得 Scope 前已拒絕（403）；公開端點應改於 `WithEntry` 呼叫 `RequireFeature`。 |
| `propagation.Middleware` | 合法簽章金鑰與 `ScopeResolver` | 僅限指定內部服務路徑 | 缺值或未授權會直接短路（401／403）；不可誤用於匿名或公開端點。 |
| `i18n.Middleware` | 無（語言協商）；租戶時區需 `scope.Binding` | 外層可協商語言 | 外層讀不到內層稍後安裝的租戶時區。 |
| `SecurityHeaders` | 若需轉送 HTTPS HSTS 則需 `ClientInfo` | 目標 API 群組或單一路由 | 同名標頭內層 `Header.Set` 覆寫外層；全域套用會連帶覆蓋互動頁／協定入口。 |

受保護 `Pipeline`／`Endpoints` 維持 `Authenticate → ResolveTenant → ResolveScope` 固定順序，且 `ServerParticipant.Wrap` 維持最外層負責 admission/drain。

### 五個模組的安全標頭相容建議與 HSTS

- `objecttags`、`objectversioning`、`serialnumber`：預設不掛安全標頭；若宿主明確採用，建議僅掛在目標 API 群組或單一終端。
- `oidcserver`：保留於通用標頭鏈之外，避免預設 CSP／Referrer-Policy／X-Frame-Options 覆蓋協定端點與互動頁面。
- `realtime`（SignalR）：讓 OPTIONS、negotiate 與 WebSocket 升級保留於通用標頭鏈之外。
- **HSTS 與回退**：若僅需 CSP／Referrer-Policy／nosniff／DENY 而由站台代理負責 HSTS，須明確將 HSTS 欄位清空。回退時移除選配包裝即可；瀏覽器已快取的 HSTS 須待到期後才失效。

## 2. 靜態順序警告（開發工具）

```powershell
pangolin middleware-check -dir .
```

或於程式呼叫 `tools/archguard.CheckMiddlewareOrder`。與 `archguard.Check` 的 `Violation` 分流：單獨出現順序警告時結束碼為 0，不自動改寫程式碼，也不進入啟動或請求執行期。首版規則為：

- `MW_ORDER_RATELIMIT_BEFORE_CLIENT`
- `MW_ORDER_FEATURE_BEFORE_PROPAGATION`

不確定的動態規則、條件分支、兄弟群組或未知外層包裝一律略過；無法解析或型別資訊不足的套件列為 `Unanalyzed`。

## 3. Root 強型別啟動設定（`kernel/options`）

```go
package quota

import (
	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/kernel/module"
	"github.com/pangolin-framework/pangolin/kernel/options"
)

type Config struct {
	Limit int
}

type Module struct {
	ConfigureDefaults []options.Configure[Config]
}

func (m *Module) Configure(b module.RootBuilder) error {
	return options.Add(b, options.Spec[Config]{
		Defaults:  func() Config { return Config{Limit: 10} },
		Configure: m.ConfigureDefaults,
		Bind: func(r config.Reader, v *Config) error {
			return nil
		},
		Validate: func(v Config) error {
			if v.Limit < 1 {
				return options.NewFieldError("quota.limit", "non_positive")
			}
			return nil
		},
		Clone: func(v Config) Config { return v },
	})
}
```

- **執行時機**：`StartRoot` 內 `readerWithDefaults` 成功後、`comp.seal` 之前同步執行一次。
- **優先序**：`Defaults() < Configure 委派 < SetDefault < defaults < file < environment < cli`。
- **隔離與可見性**：owner 提供無副作用的 `Clone` 隔離可變欄位；預設私有 Singleton，跨模組須顯式 `Export` 與直接相依。
- **安全錯誤**：錯誤與 panic 不洩漏原設定值或 panic payload；需要欄位資訊請回傳 `options.NewFieldError(field, code)`。
- **首版排除**：綁定後通用 `PostConfigure`、新的 `Named` Options API、每請求 `Snapshot` 重綁、熱更新 `Monitor`。
- **回退**：移除 `options.Add` 與消費端轉接、恢復原 `Config` 與來源映射後重建 Host，無需資料回填或遷移。
