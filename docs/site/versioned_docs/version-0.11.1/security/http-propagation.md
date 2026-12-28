---
title: 簽章跨服務 Context 傳遞（transport/http/propagation）
sidebar_label: 跨服務 Context 傳遞
description: 透過 X-Pangolin-Context 簽章標頭、短效 TTL 與呼叫端白名單，在微服務之間安全傳遞身分、Scope、語系與 Trace 資訊。
---

> **相關主題**：由多服務架構拆分而出；獨立資料庫路由請見[Per-Tenant 獨立資料庫與混合路由](../platform/multi-service-and-tenant-db.md)。

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` 新增 `transport/http/propagation`，支援模組化單體平滑演進為多服務架構。`v0.5.1` 修補 `propagation.Middleware` 預設 fail-closed 行為，拒絕未帶或重複標頭的請求。
:::

## 簽章跨服務 Context 傳遞（`transport/http/propagation`）

拆分微服務後，上游服務可透過 `propagation.NewSigner` 搭配 `&propagation.RoundTripper{Base, Signer}` 自動將當前請求的 `identity`（含管理員代入 `Actor`）、`scope`、`i18n` 語系與 `observability` Trace 資訊封裝為 `X-Pangolin-Context` 簽章標頭；下游服務透過 `propagation.Middleware`（預設 fail-closed 拒絕未帶或重複標頭的請求，並於驗證後清除原始標頭）驗證 `security/keyring`（`HS256`／`EdDSA`）簽章、60 秒短效 TTL、時鐘偏移容忍與呼叫端白名單後還原可信操作情境，杜絕偽造內部標頭。

```go
package example

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/transport/http/propagation"
)

func newInternalClient(ring keyring.KeyRing) (*http.Client, error) {
	signer, err := propagation.NewSigner(
		ring,
		"orders-api",
		propagation.WithPurpose(propagation.PurposePropagation),
	)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Transport: &propagation.RoundTripper{
			Base:   http.DefaultTransport,
			Signer: signer,
		},
	}, nil
}
```


---

## 出站 HTTP 韌性客戶端與 RFC 8693 換證

- **`github.com/pangolin-framework/pangolin/platform/httpclient`**：提供 Dial-time SSRF 守衛（防 DNS Rebinding 與雲端 Metadata）、預設阻擋 Redirect（啟用時跨網域剝離 `Authorization` / `Cookie`）、僅限冪等請求或含 `Idempotency-Key` 之有界重試（`clock.TimerClock` + `Retry-After`）、每主機熔斷器（`Closed` / `Open` / `HalfOpen`）、自動注入 `traceparent`，以及 `RedactURL` / `RedactHeaders`。
- **`github.com/pangolin-framework/pangolin/transport/http/propagation/tokenexchange`**：零外部依賴 RFC 8693 OAuth 2.0 Token Exchange `http.RoundTripper`，強制 HTTPS、禁用 Redirect、以 `SHA-256(subjectToken)` 為快取鍵並支援 Singleflight 合併，失敗時 fail-closed 絕不轉送原始 Token 且遮罩機敏資訊。
