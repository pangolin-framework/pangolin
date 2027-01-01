---
title: 下游公開整合測試工具箱（pangolintest）
sidebar_label: 測試工具箱（pangolintest）
description: 以真實 SQLite、Goose 遷移、UOW、identity.Pipeline 與 GrantAuthorizer 取代手刻假 Stub 的公開測試夾具。
---

# 下游公開整合測試工具箱（`pangolintest`）

`github.com/pangolin-framework/pangolin/pangolintest` 解決框架內部 `internal/testkit` 無法被下游專案匯入的限制，讓業務模組在數行內啟動真實的核心堆疊完成整合測試。

## 內建真實組件

- **真實 SQLite（`MaxOpen: 4`）**：預設使用暫存檔資料庫（亦可傳入 `Options.Database` 或 `Options.SQLDB`）。
- **真實 Goose 遷移**：自動執行 `tenancy`、`scope`、`audit`、`events`、`idempotency` 核心表，並支援 `Options.Migrations` / `Options.MigrationFS`。
- **真實 UOW、Identity、Scope 與 Policy**：接通 `uow.UnitOfWorkManager`、`identity.Pipeline`、`scope.Registry`（預設 `tenant`、`org.enterprise`、`org.organization`，可透過 `Options.ScopeKinds` 擴充或覆寫）、`policy.MemoryGrantStore` 與 `policy.GrantAuthorizer`。
- **確定性時鐘與 UID**：預設注入 `clock.NewSentinelFake()` 與 `uid.NewSequentialFake(1)`。
- **選配 Root 模組啟動**：傳入 `Options.Modules` 時透過 `runtime.StartRoot` 啟動並於 `t.Cleanup` 有界停止。

## 常用輔助方法

- `ContextAs(t, ActorSpec{...})`：安裝真實身分、角色／Grant／Deny、選配 `APIKeyCeiling` 或匿名主體並綁定 `ScopeRef`。
- `BearerFor(t, actor)` + `Endpoints(overrides...)`：產生真實 `*transport/http.Endpoints`。
- `CallHTTP(t, handler, method, target, body, headers...)`：送出請求並自動解析 RFC 9457 `Problem` 回應。
- `AuditRecords(t)` / `OutboxEnvelopes(t)`：直接查詢資料庫驗證同一交易落盤的稽核與事件。

```go
h := pangolintest.New(t, pangolintest.Options{
    Permissions: []policy.PermissionDefinition{{Code: "items.write", Group: "items"}},
})
ctx := h.ContextAs(t, pangolintest.ActorSpec{
    PrincipalID: "alice",
    TenantID:    "t1",
    Grants:      []string{"items.write"},
})
```
