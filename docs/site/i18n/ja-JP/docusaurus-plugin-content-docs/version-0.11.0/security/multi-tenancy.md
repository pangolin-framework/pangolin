---
title: マルチテナンシーとデータ分離（Multi-Tenancy）
sidebar_label: マルチテナント分離
description: 外部からの Tenant ヒントを信頼できない候補値として扱い、権威ソースへリアルタイムに資格を確認し、Scope Binding と PostgreSQL RLS の組み合わせによってテナント間漏洩を完全に防ぐ仕組みを解説します。
---

> **アーキテクチャ上の位置づけ**：`Authenticate（認証済み ID）→` **`[ Resolve Tenant（現在の資格を照合）→ Bind ScopeRef ]`** `→ Permission → UOW（RLS 設定）→ Repository`
>
> **事前準備**：先に[拡張可能なログインと認証](authentication.md)をお読みください。

## なぜマルチテナントシステムは「JWT 内の `tenant_id` や `X-Tenant-ID` を信じるだけ」ではいけないのか？

マルチテナント SaaS システムの開発で最もよく見られる 2 つの重大なセキュリティ脆弱性は次のとおりです：
1. **リクエストヘッダー（`X-Tenant-ID`）への盲信**：攻撃者が A 社の正当な Token を使いながらヘッダーを `X-Tenant-ID: company-b` に書き換え、B 社のデータを盗み見る。
2. **静的 JWT のみを信じ、リアルタイム失効を確認しない**：従業員の退職や顧客の利用停止後も、古い JWT の有効期限が切れるまで（例えば残り 15 分間）会社の機密データを読み書きできてしまう。

panGOlin は 4 つの連続した関門でこれら 2 つの脆弱性を完全に塞ぎます：

```text
[1. ログイン認証]       検証済みの Principal（例：alice）と Token 内の tenant hint を取得
      │
      ▼
[2. Tenant Resolver]   ルートパラメータ／Header を「候補値」として検証済み ID と照合。
      │                同時に「現在の資格の権威（Authority）」へリアルタイム照会し、(alice, tenant-a) が依然有効か確認 + revision を取得
      ▼
[3. Scope Registry]    承認後、非公開の context key を通じて不変の ScopeBinding (TenantID, Kind="tenant", ID=TenantID) をインストール
      │
      ▼
[4. UOW + RLS]         トップレベル UOW を開く前にもう一度 revision を照合し、トランザクション内で transaction-local RLS を設定。
                       さらに Repository SQL が database.CurrentOwner(ctx) 条件を強制付与
```

---

## 1. 信頼済み Tenant Scope context の構築

以下のコードスニペットは、前ページの[認証](authentication.md)が成功して `authenticated` context を取得した直後に実行します。`security/scope` と `tenancy` を import してください：

```go title="HTTP エントリーでの信頼済み Tenant Scope の解決とバインド ✅"
// ステップ 1：Tenant Resolver を作成。
// - authn.Identity（または identity.Identity）：検証済み ID を読み取る
// - currentAuthority：コンストラクタ注入される「現在の資格ソース」。Check(ctx, principal, tenant) (revision, error) を実装
tenantResolver, err := tenancy.NewResolver(authn.Identity, currentAuthority)
if err != nil {
	return
}

// ステップ 2：候補値（routeTenant、headerTenant。無い場合は空文字列）を渡す。
// Resolver はクロステナント偽装や矛盾する候補値を拒否し、currentAuthority に対して失効していないかを確認する。
tenantCtx, err := tenantResolver.Resolve(authenticated, routeTenant, headerTenant)
if err != nil {
	return
}

// ステップ 3：Scope Registry を作成し、組み込みの tenancy.Provider を登録（権限チェック関数を注入）。
registry, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
	Authority:  currentAuthority,
	Permission: checkPermission,
})
if err != nil {
	return
}

// ステップ 4：承認済みの tenantCtx から唯一の信頼済み tenantID を読み取り、不変の ScopeBinding にバインド。
// 注意：tenant Scope では、Ref の TenantID と ID は常に同一であり、Kind は "tenant" となる。
_, tenantID, ok := tenancy.Identity(tenantCtx)
if !ok {
	return
}
bound, err := registry.Bind(tenantCtx, scope.ScopeRef{
	TenantID: tenantID,
	Kind:     "tenant",
	ID:       tenantID,
})
if err != nil {
	return
}

// ステップ 5：バインド完了済みの bound context を Application Service に渡す（サービス側で UOW を開始）。
```

> 単独で実行可能な完全な `main.go` を見たい場合は、次章 **[認可とリソースポリシー](authorization.mdx)** の `go run ./authorization` をそのまま実行してください。

---

## 2. `currentAuthority`（現在の資格ソース）とは？

- **組み込み PostgreSQL 実装**：`tenancy/postgres.Authority{Pool: authorityPool}`。デプロイ前に[マイグレーションのデプロイ](../data/migrations.md)を通じて `tenancy/postgres.Migrations` を適用し、信頼された同期エントリーからメンバーの `state` と `revision` を更新してください。
- **なぜ外部 IdP Token 内のロール claim や古いキャッシュを Authority にしてはいけないのか？**
  IdP が発行した JWT は過去のある時点のスナップショットに過ぎず、「5 秒前に管理者がこのユーザーをテナントから外した」という事実を即座に反映できないためです。
- **Bookstore 基本サンプルとの違い**：パッケージ内の基本 Bookstore デモでは入門を簡素化するため簡易な `NewTenantResolver` を使用しています。**リアルタイム失効に対応した**本番アプリケーションを開発する場合は、必ず本ページのように `tenancy.NewResolver` + `tenancy/postgres.Authority` を組み合わせてください。

---

## 3. Header とクロステナント防御の実証

クライアントから `X-Tenant-ID` の送信や `/tenants/{tenantId}/...` ルートを許可する場合、次の点を徹底してください：
- **HTTP から渡されるすべてのテナント情報は常に「候補値（Hint）」に過ぎず**、そのまま DB クエリの条件に使ってはなりません。
- 候補値が検証済み ID と一致しない（または該当テナントへのアクセス権がない）場合、フレームワークは一律拒否して **HTTP 403** を返します。
- [Bookstore チュートリアルのステップ 6](../tutorials/bookstore.md) で、`alice` の Token を使って `X-Tenant-ID: tenant-b` を指定し、リクエストが確実に `403` で遮断される様子を手元で確認できます。

---

## 4. よくある誤解

- **❌ 誤解：将来組織機能に対応するかもしれないから、`tenant-only` プロジェクトにダミーのデフォルト Organization を作っておく**
  まったく不要です！panGOlin のデフォルトはクリーンな `tenant-only` モードです。同一顧客（Tenant）配下で互いに分離された複数のチームや子会社を切り分ける必要が生じたときに、[リソース Scope と組織拡張](resource-scopes.md)および[組織ガバナンスガイド](organizations.md)に従ってスムーズに拡張できます。
- **❌ 誤解：`scope.ScopeBinding{...}` 構造体を自前で組み立てて検証をスキップする**
  `ScopeBinding` は非公開の context key によって厳格にインストールされるため、構造体を自前で作成しても認可は得られず、UOW や Repository のチェックも通過しません。

## 次のステップ

「誰がどのテナントを操作しているか」が確定したら、次は **[認可とリソースポリシー](authorization.mdx)** に進み、「その操作を今実行してよいか」を判定する方法を学びましょう。
