---
title: シングルテナント設定（Single-Tenant Preset）
sidebar_label: シングルテナント
description: tenancy.NewSingleTenant と transport.WithSingleTenant を使って、社内システムや単一顧客向けセルフホスト構成の定型コードを省きつつ、マルチテナントと 100% 同一のスキーマと安全境界を保つ手順を学びます。
---

> **アーキテクチャ上の位置づけ**：`HTTP 入口（X-Tenant-ID 解析不要）→` **`[ tenancy.NewSingleTenant + transport.WithSingleTenant ]`** `→ 固定 ScopeRef(host) で UOW と業務層へ`
>
> **前提のおすすめ**：先に[マルチテナンシーとデータ分離](multi-tenancy.md)で `Tenant` と `ScopeRef` の基本モデルを確認してください。

:::tip[New in v0.3.0]
`tenancy.NewSingleTenant`・`tenancy.StaticHostAuthority`・`transport/http.WithSingleTenant` は **v0.3.0** で追加されたシングルテナント用プリセットです。
:::

## シングルテナント設定を使うべき場面

社内管理ツール・単一企業セルフホスト製品・単一顧客専用サービスでは、リクエストごとに `X-Tenant-ID` を送ったりサブドメインを解決したりする必要はありません。

ただし、**テーブルから `tenant_id` カラムを消す必要もありません**：
- `tenancy.NewSingleTenant` が全リクエストを固定の `ScopeRef{TenantID: "host", Kind: "tenant", ID: "host"}`（または任意の `TenantID`）へ一貫してバインドします。
- DB スキーマ・Repository・UOW はマルチテナント構成と **100% 同一** のまま保たれるため、将来マルチテナント SaaS へ拡張する際も入口の Resolver を差し替えるだけで移行できます。
- **fail-closed 境界を維持**：トークンやヘッダーに `host` 以外の外部テナント ID が混入した場合は即座に拒否します。

---

## 1. `SingleTenant` と `transport.NewEndpoints` の組み立て

```go title="シングルテナント設定を有効化して HTTP Endpoints を構築 ✅"
package main

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildSingleTenantEndpoints(
	mgr uow.UnitOfWorkManager,
	pipe *secid.Pipeline,
	authz policy.Authorizer,
) (*transport.Endpoints, error) {
	// 1. シングルテナント Preset を作成：
	//    - TenantID 空欄時は "host"
	//    - Authority 空欄時は組み込み StaticHostAuthority（テナント表不要・SQLite とも好相性）
	preset, err := tenancy.NewSingleTenant(tenancy.SingleTenantOptions{
		Identity: secid.Identity,
		Permission: func(ctx context.Context, _ scope.ScopeBinding, perm string) error {
			return authz.Authorize(ctx, perm)
		},
	})
	if err != nil {
		return nil, err
	}

	// 2. transport.WithSingleTenant で EndpointConfig へ適用
	cfg := transport.WithSingleTenant(transport.EndpointConfig{
		Timeout:                5 * time.Second,
		MaxBodyBytes:           1 << 20,
		Manager:                mgr,
		AuthenticateCredential: pipe.AuthenticateCredential,
		Credentials:            transport.BearerCredentials(),
	}, preset)
	return transport.NewEndpoints(cfg)
}
```

---

## 2. `modules/identity`・ジョブ・データベースとの組み合わせ

- **`modules/identity` との連携**：登録・ログインの `tenant_id` には同じ固定値（既定 `"host"`）を渡し、必要に応じて `Uniqueness: modid.UniquenessGlobal` を設定します。
- **データベースとの連携**：PostgreSQL RLS・MySQL・SQLite すべてに `"host"` が自動設定され、`database.CurrentOwner(ctx)` や `EntityMeta[T]` は例外なくそのまま動作します。
- **カスタム `Authority`**：トップレベル UOW 開始ごとにリアルタイムな権限失効照合を行いたい場合は、`SingleTenantOptions.Authority` へ独自の `scope.Authority` を注入できます。

---

## 3. よくある落とし穴

- **❌ 落とし穴：シングルテナントなら権限チェックが不要だと思い込む**
  テナント境界を固定するだけであり、全ユーザーが管理者になるわけではありません。必ず `SingleTenantOptions.Permission` へ `policy.Authorizer` を接続してください。
- **❌ 落とし穴：Repository 内で `WHERE tenant_id = 'host'` をハードコードする**
  常に `database.CurrentOwner(ctx)` または `EntityMeta[T]` を使ってください。

## 次のステップ

- 続いて **[認可とリソースポリシー](authorization.mdx)** でロールと権限を設定するか、**[リバースプロキシ信頼解決とセキュリティヘッダー](http-hardening.md)** へ進みましょう。
