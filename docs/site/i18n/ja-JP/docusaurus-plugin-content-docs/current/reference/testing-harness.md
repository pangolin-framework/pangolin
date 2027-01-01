---
title: 公開統合テストハーネス（pangolintest）
sidebar_label: テストハーネス
description: 実 SQLite・Goose マイグレーション・UOW・identity.Pipeline・GrantAuthorizer を組み込む公開テストハーネス。
---

# 公開統合テストハーネス（`pangolintest`）

`github.com/pangolin-framework/pangolin/pangolintest` は、下流モジュールから利用できるリアルな統合テスト環境を数行で構築します。

## 自動構成されるコンポーネント

- **実 SQLite（`MaxOpen: 4`）**：既定で一時ファイル DB（`Options.Database` / `Options.SQLDB` で差替可能）。
- **実 Goose マイグレーション**：`tenancy`・`scope`・`audit`・`events`・`idempotency` と任意の `Options.Migrations` / `Options.MigrationFS` を適用。
- **実 UOW・Identity・Scope・Policy**：`uow.UnitOfWorkManager`・`identity.Pipeline`・`scope.Registry`・`policy.MemoryGrantStore`・`policy.GrantAuthorizer` を接続。
- **決定論的 Clock と UID**：既定で `clock.NewSentinelFake()` と `uid.NewSequentialFake(1)`。
- **任意のルートモジュール起動**：`Options.Modules` 指定時に `runtime.StartRoot` を実行し `t.Cleanup` で停止。

## 主なヘルパー

- `ContextAs(t, ActorSpec{...})`：認証・ロール／Grant／Deny・任意 `APIKeyCeiling`・匿名主体の `ScopeRef` を束縛。
- `BearerFor(t, actor)` + `Endpoints(overrides...)`：実 `*transport/http.Endpoints` を生成。
- `CallHTTP(t, handler, method, target, body, headers...)`：RFC 9457 `Problem` を自動デコード。
- `AuditRecords(t)` / `OutboxEnvelopes(t)`：DB に永続化された監査／Outbox を直接検証。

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
