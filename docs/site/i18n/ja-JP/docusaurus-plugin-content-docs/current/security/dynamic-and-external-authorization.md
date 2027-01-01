---
title: 動的・外部権限認可（Mode C）
sidebar_label: 動的・外部権限認可
description: 4 段階の認可決定ラダーに従い security/scope/external、policy.RoleResolver、RoleTemplateStore、modules/externalcred、modules/decisions/policy を統合します。
---

# 動的・外部権限認可（Dynamic & External Authorization）

:::tip[New in v0.12.0]
本ページは Mode C 外部権威認可（`security/scope/external`）・3 層ロールテンプレート（`4980001`）・外部資格情報ストア（`modules/externalcred`、`4980002`–`4980003`）・CEL 決定ブリッジ（`modules/decisions/policy`）（ADR28）を紹介します。
:::

**Drone CI** のように外部 Git サーバーからライブで権限を取得する場合や、**Kubernetes** の `SubjectAccessReview`、**IAM / LDAP** グループ、時間帯・IP 条件に基づく動的認可を実装する場合は、`ScopeProvider.Authorize` へルールを直書きせず、panGOlin の **4 段階認可決定ラダー**に従ってください。

## 1. 4 段階認可決定ラダー

| 順位 | 適用シナリオ | 標準選択 | `*policy.GrantAuthorizer` 経由 |
|---|---|---|---|
| **第 1 順位（推奨）** | 外部システムがロール／権限レベルを決定（Git `pull`/`push`/`admin`、K8s `view`/`edit`/`admin`） | `security/scope/external` + `policy.RoleResolver` + `policy.RoleTemplateStore` | はい |
| **第 2 順位** | 動的属性・時間帯・決定テーブル規則 | `policy.RuleEvaluator`／`BatchRuleEvaluator` または `modules/decisions/policy`（CEL/DMN） | はい（`Undetermined` は fail-closed） |
| **第 3 順位** | 単一行の所有権・業務状態チェック | `policy.ResourcePolicy`（二重権限 `*.update` / `*.update.any`） | はい |
| **第 4 順位（最終手段）** | `policy.Registry` に表現できないレガシープロトコル | `external.ProviderConfig.CustomAuthorizeEscapeHatch`（`CustomAuthorizeReason` 必須） | 実行時に `identity.CheckDelegation` と `Restrictions` を強制 |

## 2. Mode C：`security/scope/external` と `RoleTemplateStore`

- **DB トランザクション非結合**：`uow.Within` 開始前に `FetchAuthority` で権限スナップショットを取得し、HMAC-SHA256 で `ScopeBinding.AuthorityRevision` に署名します。UOW 内では署名検証のみでネットワーク I/O は 0 回です。
- `CatalogRequireActive` はキャッシュを使う前にローカルの状態を確認します。UOW の前にスナップショットを取得してください。読み取り専用・書き込み可能のどちらの UOW でも、有効なスナップショットがなければ `scope.ErrAuthorityUnavailable` を返します。非推奨の `ForbidFetchInWriteTx` を false にしても再取得できません。共有認可器は `Kinds()` を参照し、対象外の種別では静的な優先順位を維持します。テナントはシステム既定値を参照でき、自分のテンプレートだけを変更できます。
- **厳格なエラー変換**：`401`／`403`／`404` は `scope.ErrDenied`（HTTP `403`）、`429`／`5xx`／タイムアウトは `scope.ErrAuthorityUnavailable`（HTTP `503`）。L2 キャッシュは `MaxStale = 0` です。
- **3 層テンプレート優先順位（マイグレーション `4980001_policy_role_templates.sql`）**：同一ロールは `インスタンス permission_grants > テナント role_template_grants > システム role_template_grants (tenant_id='')`。異ロール間では `Deny` が常に優先します。

### 最小構成の配線例

実行可能な完全サンプルは `examples/basics/external-authz/main.go`（`go -C examples/basics run ./external-authz` で実行）を参照してください：

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/security/scope/external"
)

func wireExternalScope(
	idFn scope.IdentityReader,
	store policy.GrantStore,
	polReg *policy.Registry,
	clk clock.Clock,
) (*external.Provider, *policy.GrantAuthorizer, error) {
	ga := &policy.GrantAuthorizer{Store: store, Registry: polReg}
	prov, err := external.NewProvider(external.ProviderConfig{
		Kind:        "git.repo",
		Parents:     []scope.ParentEdge{{ParentKind: "tenant", Mode: scope.GovernanceOnly}},
		Identity:    idFn,
		Permissions: ga,
		Clock:       clk,
		FetchAuthority: func(ctx context.Context, p scope.PrincipalRef, ref scope.ScopeRef) (external.ExternalSnapshot, error) {
			return external.ExternalSnapshot{Ref: ref, State: "active", Roles: []string{"git.repo.writer"}}, nil
		},
	})
	if err != nil {
		return nil, nil, err
	}
	ga.RoleResolvers = []policy.RoleResolver{prov}
	ga.RuleEvaluators = []policy.RuleEvaluator{prov}
	return prov, ga, nil
}
```

## 3. CLI テンプレート・非ブロック診断・関連モジュール

- **スキャフォールド**：`pangolin module add gitrepo --preset scope --kind git.repo --parent tenant --authority external`（`AuthorizeFunc` なし）。
- **非ブロック診断**：`pangolin check` および `pangolin doctor` は `archguard.CheckAuthzDesign` を実行し、`[ADVISORY][AUTHZ_CUSTOM_SCOPE_AUTHORIZE_ADVISORY]` を出力しても既定の終了コードは `0` のままです（`pangolin.json` の `"strictAuthzDesign": true` で厳格化可能）。
- **外部資格情報ストア（`modules/externalcred`、`4980002`–`4980003`）**：純標準ライブラリの S256 PKCE OAuth2（`id_token` 不要）とマシントークン管理。`keyring.PurposeExternalCred`、`singleflight` + `platform/lock` リフレッシュ、`RevokeAccountTokensHook()` を提供します。
- **CEL 決定ブリッジ（`modules/decisions/policy`）**：`policy.BatchRuleEvaluator` への一方向ブリッジ。`RestrictOnly: true` と `Undetermined` の fail-closed を強制します。

動的認可では、対象権限や親権限に対するシステムまたはテナントの明示的な拒否を優先し、有効な権限一覧にも反映します。共有認可器の外部プロバイダーは、自身の kind にのみロールと判定を提供します。書き込み時に再利用できるのは同じリクエストで直接取得した有効期間内のスナップショットだけです。L2 のヒットで期間は延長されません。

`CustomAuthorizeEscapeHatch` には理由と有効な `RestrictionChecker` が必要です。`Restrictions` で指定するか、`Permissions` に実装してください。匿名のコールバックも検査対象です。スナップショットに明示的な拒否がある場合は呼び出しません。

`StartOAuth2` は PKCE verifier をサーバーに保存し、`CompleteOAuth2` はコード交換の直前に一度だけ取り出します。交換失敗時は最初からやり直してください。既定では Service ごとに最大 4096 件の認可を保持し、再起動時に失います。複数のレプリカでは `StateSigningKey` とアトミックに取り出せる `Config.StateStore` を共有してください。コード交換、トークン更新、マシン資格情報の交換は UOW の外で行います。読み取り専用 UOW でも送信前に拒否されます。資格情報へのアクセスはバインド済みテナントに限定されます。終了した UOW が独立した SQL トランザクションに切り替わることはありません。
`4980003_oauth_generations.sql` を適用してから全レプリカを同時に更新し、保留中の認可をやり直してください。独自の PKCE ストアには `OAuthFlowStore` が必要です。アカウントの資格情報の失効、接続の変更、同一 ID での再作成により既存のコールバックは無効になります。コード交換前と保存時に世代を照合します。`expires_in` は省略するか、表現可能な正の整数秒を指定してください。

## 次のステップ

- 決定テーブルや CEL ルールと組み合わせる：**[決定エンジンと時間条件ルール](../modules/decisions-and-rules.md)**。
- 権限定義・Grant・ロールテンプレートを確認する：**[権限定義と付与](permissions/definitions-and-grants.md)**。
- CLI で外部権威 Scope モジュールを生成する：**[モジュール追加：`pangolin module add`](../reference/cli-module.md)**。
