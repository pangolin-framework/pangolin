---
title: 権限定義・ロール・4 層 Grant・多由来同期
sidebar_label: 権限定義とロール
description: DefinitionBuilder による権限階層と Scope 制限の宣言、tools/archguard による静的タイプミス検出、カスタムロールと 4 層 Grant の運用、および Origin による外部 IdP ロール同期の分離を解説します。
---

> **アーキテクチャ上の位置づけ**：`Composition Root & モジュール宣言 →` **`[ policy.Registry + GrantStore + GrantAuthorizer + scope.Registry ]`**
>
> **前提のおすすめ**：先に[権限と認可の概要](../authorization.mdx)をお読みください。

---

## 1. `DefinitionProvider` で権限定義と階層を宣言する

panGOlin では権限コードを各所に直書きせず、起動時の組み立て段階で各業務モジュールが `policy.DefinitionProvider` を通じて宣言し、`policy.NewRegistry` によって**不変の権限定義カタログ（`*policy.Registry`）**へ封入します。

`DefinitionBuilder.Build()` はトラフィックを受け付ける前に次の構造的不変条件を自動検証します：
- **必須項目と一意性**：`Code` と `Group` は空不可。重複コードや矛盾するグループ定義は `ErrConflict` で失敗します。
- **親子階層と循環検出**：`Parent` を指定した場合、親権限が存在しなければならず（未登録なら `ErrUndefinedPermission`）、自己参照や循環依存は `ErrInvalid` で失敗します。
- **`AllowedScopeKinds` は縮小のみ許可**：親権限に `AllowedScopeKinds`（例：`["tenant", "org.organization"]`）が設定されている場合、子権限は必ず親の許可種別の部分集合を明示しなければなりません。空欄のままにする、あるいは親より広い Scope 種別を追加すると `Build()` が失敗します。

| 組み込み管理権限定数 | 権限コード文字列 | 用途 |
|---|---|---|
| `policy.PermissionPermissionsRead` | `"permissions.read"` | 権限定義・ロール・割当・Grant の参照 |
| `policy.PermissionPermissionsManage` | `"permissions.manage"` | カスタムロールの作成／更新／削除、ロール割当、Grant 更新（親：`permissions.read`） |

`policy.NewRegistry` に `policy.DefinitionProviderFunc(policy.RegisterManagementPermissions)` を渡すだけで、上記の管理グループとコードを一括登録できます。

### `tools/archguard` による未宣言権限コードの静的検出

テスト内の `archguard.Config.DefinedPermissions` に `reg.Codes()` を渡すと（[アーキテクチャガードレール参照](../../reference/archguard-and-anti-patterns.md)）、`go test` がすべての `policy.Require` と `.Authorize` 呼び出しを静的解析し、`"books.write"` を `"book.write"` とタイプミスした瞬間に `PERMISSION_UNDEFINED` として検出します（意図的な動的指定に限り `//archguard:allow-dynamic-permission reason=...` で除外可能）。

---

## 2. 4 層 Grant と `GrantAuthorizer`

### 権限レイヤー（`ProviderKind`）とキー規約

各 `policy.Grant` は `(Scope, Provider, ProviderKey, Permission)` に対して `policy.Decision`（`Allow` / `Deny` / `Abstain`）を記録します。**`Decision` に `policy.Abstain` を設定すると、その Grant 行は削除されます。**

| `ProviderKind` 定数 | `ProviderKey` 規約 | `Scope` 制約 | 意味 |
|---|---|---|---|
| `policy.ProviderUser` | `policy.PrincipalKey(p)` 推奨（`"user:<id>"` または `"service:<id>"`。従来の素のユーザー ID も互換） | 有効な非空 `ScopeRef` が必須 | 個別ユーザー／サービス主体の上書き設定（ロール・テナント・システム層より優先） |
| `policy.ProviderRole` | `role_id`（同一 `ScopeRef` 内に存在必須） | 有効な非空 `ScopeRef` が必須 | カスタムロール／静的ロールへの権限付与 |
| `policy.ProviderTenant` | `TenantID`（`Manager.SetGrant` が現在のテナント ID へ自動正規化） | 有効な非空 `ScopeRef` が必須 | スコープ単位のベースライン判定 |
| `policy.ProviderSystem` | 固定 `"system"` | **空の `scope.ScopeRef{}` が必須** | システム全体の既定値／キルスイッチ（`GrantStore` または Host 制御面から設定。テナント管理 API からは不可） |

### `GrantAuthorizer` が実装する 3 つの評価インターフェース

`*policy.GrantAuthorizer{Store, Registry}` は次の 3 インターフェースを実装します：
1. **`policy.Authorizer`**（`Authorize(ctx, permission)`）：現在の `scope.Current(ctx)` に基づき呼び出し元を評価します。
2. **`policy.PrincipalAuthorizer`**（`AuthorizePrincipal(ctx, target, principal, permission)`）：コンテキストの主体を書き換えずに任意の `(target, principal)` ペアを評価します。
3. **`policy.RestrictionChecker`**（`CheckRestrictions(ctx, target, principal, permission)`）：縮小専用の制約チェック（Scope 種別の妥当性および全 4 層での対象権限・祖先の明示的 `Deny` の有無）を行い、単独でアクセスを許可することはありません。

### `GrantAuthorizer` を `scope.Registry` と `policy.Manager` に接続する

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tenancy"
)

func setupAuthorizerAndScopeRegistry(
	store policy.GrantStore,
	authority tenancy.Authority,
) (*policy.Registry, *policy.GrantAuthorizer, *scope.Registry, *policy.Manager, error) {
	// 1. 不変の権限定義レジストリを構築
	reg, err := policy.NewRegistry(
		policy.DefinitionProviderFunc(policy.RegisterManagementPermissions),
		policy.DefinitionProviderFunc(func(b *policy.DefinitionBuilder) error {
			b.AddGroup(policy.PermissionGroup{
				Name:        "books",
				DisplayName: "書籍管理",
			}).
				Add(policy.PermissionDefinition{
					Code:              "books.read",
					Group:             "books",
					DisplayName:       "書籍を閲覧",
					AllowedScopeKinds: []string{"tenant", "org.organization"},
				}).
				Add(policy.PermissionDefinition{
					Code:              "books.write",
					Group:             "books",
					Parent:            "books.read", // books.read への明示的 Deny は子権限 books.write も遮断する
					DisplayName:       "書籍を編集",
					AllowedScopeKinds: []string{"org.organization"},
				})
			return nil
		}),
	)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 起動時にアプリが必要とする権限コードが登録済みか検証
	if err := reg.ValidateCodes("books.read", "books.write"); err != nil {
		return nil, nil, nil, nil, err
	}

	// 2. GrantAuthorizer を tenancy.Provider.Permission と scope.Registry に接続
	authz := &policy.GrantAuthorizer{
		Store:    store,
		Registry: reg,
	}
	scopeReg, err := scope.NewRegistry(tenancy.Identity, tenancy.Provider{
		Authority: authority,
		Permission: func(ctx context.Context, _ scope.ScopeBinding, permission string) error {
			return authz.Authorize(ctx, permission)
		},
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 3. scopeReg 上で組織ガバナンス制約が効く場合は nil ではなく scopeReg を渡し、
	//    Manager.EffectivePermissions に上位制約を反映させる
	mgr, err := policy.NewManager(store, reg, scopeReg)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return reg, authz, scopeReg, mgr, nil
}
```

> **`EffectivePermissions(ctx)` の読み方（v0.8.5 の挙動）**：`mgr.EffectivePermissions(ctx)` は現在の `ScopeBinding.Ref.Kind` に適用可能かつ `policy.Require(ctx, mgr.Authorizer(), code, nil)` を通過した登録済み権限コードのみを返します。たとえばテナントが `permissions.read` を拒否している場合、一覧 API 自体は `200` を返しつつ該当コードを除外し、定義取得（`ListDefinitions`）は `403` を返します。認可元の障害時はクエリ全体が失敗します。実操作時にはリソース所有権と Resource Policy も必ず別途確認してください。

---

## 3. カスタムロールのライフサイクルと監査クエリ

各 `policy.Role` は単一の正確な `ScopeRef` に属し、以下の不変条件で保護されます：
- **Scope 内の大文字・小文字を区別しない名前の一意性**：`CreateRole` と `UpdateRole` は正規化名（`name_norm`）で一意性を検証します。
- **楽観ロック**：新規作成時は `Version = 1` から始まり、更新時は `expectedVersion > 0` が必須で、不一致なら `policy.ErrConflict` を返します。
- **静的ロール保護**：`IsStatic: true` の組み込みロールはリネームおよび削除（`DeleteRole` / `DeleteRoleCascade` の両方）が禁止され、`policy.ErrStaticRole` を返します。
- **通常削除 vs カスケード削除**：
  - `DeleteRole`：1 人でも主体に割り当てられていれば `policy.ErrRoleInUse` で拒否します。
  - `DeleteRoleCascade`：同一トランザクション内で「全ロール割当 + 全ロール Grant + ロール本体」を原子削除します（静的ロール保護は維持）。
- **大文字・小文字を区別しない名前検索と N+1 回避**：
  - `GetRoleByName(ctx, target, name)`：`target` 内のロールを**大文字・小文字を区別せず**検索します。
  - `RoleHolderCounts(ctx, target)`：1 回の集計クエリで全由来のユニーク保有者数 `map[roleID]int` を取得し、一覧画面の N+1 クエリを解消します。
  - `RoleHolders(ctx, target, roleID)` / `ListRoleAssignments(ctx, target)`：特定ロールの保有者および `Origin` を含む全割当明細を取得します。

---

## 4. 由来別ロール所有権（`Origin`）

エンタープライズシステムでは、管理画面からの手動ロール付与と、OIDC / SAML / SCIM などの外部 IdP からの自動グループ同期が共存します。由来を区別しない場合、OIDC ログイン時の同期処理が手動付与済みのロールを誤って削除してしまう事故が起きます。

`v0.8.0` から `policy.RoleAssignment` には **`Origin`** フィールド（最大 `policy.MaxOriginLength = 128` バイト、空文字は `policy.NormalizeOrigin` により `policy.OriginManual = "manual"` へ正規化）が組み込まれました：
- `AssignRole` と `UnassignRole` は `OriginManual` のみを対象にします。
- `UnassignRoleByOrigin` は指定された `origin` に属する割当だけを削除します。
- `SyncOriginRoles(ctx, target, principal, origin, desiredRoleIDs)` は該当 `origin` の現在のロール集合との最小差分を原子適用し（変更のない割当の `AssignedAt` を維持しつつ `role_origin_locks` 行ロックで空集合の競合を防止）、`manual` や他 IdP 由来の割当には一切触れません。
- `PrincipalRoleIDs(ctx, target, principal)` はすべての有効な `Origin` の重複排除済み和集合をソートして返します。

> IdP グループクレームと `SyncOriginRoles` の連携については [OIDC 外部ログイン](../auth-modules/oidc.md) も参照してください。

### 完全サンプル：ロール管理・4 層 Grant・多由来ロール同期

```go
package example

import (
	"context"
	"fmt"

	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func manageRolesGrantsAndOrigins(ctx context.Context) error {
	store := policy.NewMemoryGrantStore()
	tenantScope := scope.ScopeRef{TenantID: "tenant-a", Kind: "tenant", ID: "tenant-a"}
	alice := scope.PrincipalRef{Kind: "user", ID: "alice"}

	// 1. カスタムロールを作成（Version=1）し、楽観ロック付きで更新
	editor, err := store.CreateRole(ctx, policy.Role{
		Scope:       tenantScope,
		ID:          "editor",
		Name:        "Editor",
		Description: "Catalog editor",
	})
	if err != nil {
		return err
	}
	editor, err = store.UpdateRole(ctx, policy.Role{
		Scope:       tenantScope,
		ID:          editor.ID,
		Name:        "Senior Editor",
		Description: "Catalog senior editor",
	}, editor.Version)
	if err != nil {
		return err
	}

	// GetRoleByName は大文字・小文字を区別しない
	if _, err := store.GetRoleByName(ctx, tenantScope, "senior editor"); err != nil {
		return err
	}

	// 2. 外部 IdP 同期用の別ロールも作成
	if _, err := store.CreateRole(ctx, policy.Role{
		Scope: tenantScope,
		ID:    "auditor",
		Name:  "Auditor",
	}); err != nil {
		return err
	}

	// 3. 4 層 Grant の設定：
	//    - System 層（空の ScopeRef{} が必須）
	//    - Role 層（editor ロールへの許可）
	//    - User 層（alice に対する books.delete の明示的 Deny は全下位 Allow に勝つ）
	for _, g := range []policy.Grant{
		{
			Scope:       scope.ScopeRef{},
			Provider:    policy.ProviderSystem,
			ProviderKey: "system",
			Permission:  "books.read",
			Decision:    policy.Allow,
		},
		{
			Scope:       tenantScope,
			Provider:    policy.ProviderRole,
			ProviderKey: editor.ID,
			Permission:  "books.write",
			Decision:    policy.Allow,
		},
		{
			Scope:       tenantScope,
			Provider:    policy.ProviderUser,
			ProviderKey: policy.PrincipalKey(alice),
			Permission:  "books.delete",
			Decision:    policy.Deny,
		},
	} {
		if err := store.SetGrant(ctx, g); err != nil {
			return err
		}
	}

	// 4. 手動で editor を割り当て（Origin は既定の "manual"）
	if err := store.AssignRole(ctx, policy.RoleAssignment{
		Scope:     tenantScope,
		Principal: alice,
		RoleID:    "editor",
	}); err != nil {
		return err
	}

	// 5. OIDC IdP 由来のロールを同期：後から OIDC 側で editor を外しても manual の editor は残る
	idpOrigin := "oidc:okta:sha256:issuerhash:s:alice-sub"
	if err := store.SyncOriginRoles(ctx, tenantScope, alice, idpOrigin, []string{"editor", "auditor"}); err != nil {
		return err
	}
	if err := store.SyncOriginRoles(ctx, tenantScope, alice, idpOrigin, []string{"auditor"}); err != nil {
		return err
	}

	// 6. 有効ロール和集合とロール別保有者数（N+1 回避）を取得
	roleIDs, err := store.PrincipalRoleIDs(ctx, tenantScope, alice)
	if err != nil {
		return err
	}
	counts, err := store.RoleHolderCounts(ctx, tenantScope)
	if err != nil {
		return err
	}
	fmt.Printf("roles=%v counts=%v\n", roleIDs, counts)

	// 7. 特定 Origin の割当解除または未使用ロールの原子的カスケード削除
	if err := store.UnassignRoleByOrigin(ctx, tenantScope, alice, "auditor", idpOrigin); err != nil {
		return err
	}
	return store.DeleteRoleCascade(ctx, tenantScope, "auditor")
}
```

---

## 5. 認可モデルの設計境界：エンティティ分担・固定 4 層 Grant・資格情報シーリング

### 5.1 エンティティ階層と周辺テーブルの境界

panGOlin は「起動時の不変権限定義カタログ」「実行時の認可エンティティ」「メンバーシップ／ガバナンス構造」を明確に分離しています。

```text
[起動時の不変カタログ (In-Memory)]      [実行時の認可エンティティ (Schema: pangolin_security)]
  PermissionGroup                        ┌─ roles ◀──(同一 Scope FK)── role_assignments
  PermissionDefinition                   │                               │ (origin + ロック表)
       │ (階層 / ScopeKind を起動時検証)  │                         role_origin_locks
       ▼                                 └─ permission_grants (user / role / tenant / system)
  *policy.Registry
       │ (マルチサービスで任意にスナップショット公開)
       ▼
  pangolin_definitions.entries (platform/definitions)
```

- **起動時の不変カタログ（メモリ内）**：`PermissionGroup` と `PermissionDefinition` は `DefinitionBuilder.Build()` で `*policy.Registry` に封入され、`pangolin_security` テーブルには保存されません。マルチサービス構成では、必要に応じて `platform/definitions` から `pangolin_definitions.entries` にスナップショットを公開できます。
- **実行時の認可エンティティ（Schema：`pangolin_security`）**：`roles`、`role_assignments`（複合主キーに `origin` を含み、同一 Scope 外部キーで `roles` を参照）、`role_origin_locks`（`SyncOriginRoles` が空集合の並行同期で安定行ロックを取得するための補助表）、および `permission_grants`（`Abstain` を書き込むと該当行を削除、`ProviderSystem` は空の `ScopeRef{}` が必須）で構成されます。システム以外の全行は `ScopeRef = (tenant_id, scope_kind, scope_id)` を複合キー先頭に持ちます。
- **直交する周辺テーブル**（`scope.Registry` と `GrantAuthorizer.Ancestry` で合成し、Grant 行には混在させません）：
  - `pangolin_security.tenant_memberships`：テナント参加資格と `revision`。
  - `pangolin.resource_scopes`：中立な Scope の存在とライフサイクル状態のカタログ。
  - オプションの `pangolin_organization.*` / `pangolin_scopes.*`：組織ガバナンスおよび宣言的階層のノード／メンバーシップ。
  - `platform/features` と `platform/settings`：`policy.Rules` には含まれず、常に Permission と AND 条件になり、単独で権限を付与することはありません。

### 5.2 なぜ `ProviderKind` はオープンな Value Provider ではなく固定 4 層なのか

`permission_grants` は `(provider, provider_key, permission, decision)` という多態的な保存構造ですが、`ProviderKind` は Go（`ProviderKind.Valid()`）と SQL（`CHECK` 制約）の両方で **`user`・`role`・`tenant`・`system` の 4 層に意図的に限定**されており、純粋関数 `policy.Allowed(Rules)` が固定順序で評価します。

これにより「デフォルト拒否」「明示的 `Deny` 優先」「Feature／Settings が決して権限を付与しない」という 3 つの安全不変条件を、カスタムプラグインによる事故から守ります。panGOlin で実際に開放されている Provider／拡張ポイントは次の 3 つです：

1. **`policy.DefinitionProvider`**：起動時に権限コード・グループ・親子階層・`AllowedScopeKinds` を宣言します。
2. **`scope.ScopeProvider`／`scope.HierarchyProvider`**：新しい分離軸（組織・プロジェクト・環境など）を追加します。各 Scope 内では同じ固定 4 層 Grant を再利用し、階層間の伝播は `Ancestry` が制御します。
3. **`policy.GrantStore` と `policy.Authorizer`**：ストレージやキャッシュ（メモリ・3DB SQL・`CachedGrantStore`）の差し替え、および絞り込み専用デコレーターによるラップを行います。
4. **動的ロール・ルール拡張 SPI（`RoleResolver`・`RuleEvaluator`／`BatchRuleEvaluator`・`RoleTemplateStore`）**：固定 4 層 `ProviderKind` を維持したまま、動的ロールは `role` 層で `インスタンス permission_grants > テナント role_template_grants > システム role_template_grants` の優先順位で評価されます。`RuleEvaluator` の `Deny` は明示的拒否となり、動的 `Allow` がハード境界やローカル `User Deny` を上書きすることはありません（詳細は[動的・外部権限認可](../dynamic-and-external-authorization.md)を参照）。

### 5.3 Grant ∩ 資格情報シーリング：拡張ポイント早見表

資格情報（API Key や OAuth／OIDC アクセストークン）はアクセスを**狭める**ことのみ可能で、単独で権限を付与しません。

`実効アクセス = 固定 4 層 Grant ∩ 資格情報シーリング（ScopeConstraint / Authorizer デコレーター）`

| ユースケース | 適切な拡張ポイント | 参照先 |
|---|---|---|
| 新しい分離軸の追加（組織／プロジェクト／環境） | `scope.ScopeProvider` を実装するか `security/scope/hierarchy` を使い、各 Scope で同じ 4 層 Grant を再利用する | [リソース Scope](../resource-scopes.md)、[カスタム権限分離階層](../custom-scope-hierarchy.md) |
| API Key（独立サービスまたは作成者委任） | `modules/apikey` を使用する。`APIKey.Permissions` が権限上限、`ScopePolicy` が対象 Scope 制約となり、`Service.NewAuthorizer` で合成する。独立キーは `PrincipalRef{Kind: "service", ID: "apikey:<id>"}`（既存の `ProviderUser`／`ProviderRole` を再利用）、`creator_bound` で `CreatorAsPrincipal` を有効にすると `policy.Require` が `identity.KeyDelegation` を検証する | [API Key 認証](../auth-modules/api-keys.md) |
| OIDC サービスクライアント（`client_credentials`） | `modules/oidcserver` の `kind: "service"` クライアントは認証後に `PrincipalRef{Kind: "service", ID: "<clientID>"}` となり、既存の `ProviderUser`（`service:<clientID>`）または `ProviderRole` で直接制御できる | [OIDC Server](../auth-modules/oidcserver.md) |
| OIDC 対話型クライアント／OAuth `scope` 絞り込み | OP 側では `oidcserver.OwnerPolicy` で単一の `ScopeRef` と権限に固定できる。リソース側では、パッケージ非公開の `ambient.Var` に検証済みトークンメタデータを保持し、絞り込み専用の `policy.Authorizer` デコレーターでラップする（`mcp.OAuthCeilingAuthorizer` を参照） | [MCP 連携](../../ai/mcp.md) |

:::note[現在の実装境界]
`security/identity` 組み込みの `KeyDelegation` と `KeyScopeConstraint` は現在 `MethodAPIKey` のみに制限されており、コアの JWT 検証器（`security/authn`）は OAuth `scope` による絞り込みを自動実行しません。MCP 以外の一般的な REST API で OAuth `scope` の上限を強制する場合は、`mcp.OAuthCeilingAuthorizer` と同じパターン（カスタム `Verifier` が検証済み `client_id`／`scopes` を非公開 `ambient.Var` に保存し、絞り込み専用の `policy.Authorizer` デコレーターで内側をラップする）を採用してください。
:::

---

## 次のステップ

**[3DB 永続化・FORCE RLS・管理 HTTP API](storage-and-http.md)** へ進み、PostgreSQL / MySQL 8.4 / SQLite への永続化と管理エンドポイントのマウント方法を学びましょう。
