---
title: API Key 認証（modules/apikey）
sidebar_label: API Key 認証
description: panGOlin の modules/apikey を完全解説：3DB マイグレーション、identity.Pipeline と X-API-Key 抽出器の接続、Authorizer による作成者権限上限の適用、ゼロダウンタイム輪換、即時失効フック、期限通知ジョブ。
---

> **アーキテクチャ上の位置づけ**：`外部システム / CI / Webhook（X-API-Key: pgak_...）→` **`[ modules/apikey（Verifier + 権限シーリング Authorizer）]`** `→ PrincipalService として業務 Endpoints へ`
>
> **前提のおすすめ**：先に[組み込み認証モジュール概要](overview.md)と[認可とリソースポリシー](../authorization.mdx)をお読みください。

:::tip[New in v0.3.0]
`modules/apikey` と `modules/apikey/database` は **v0.3.0** で追加されたシステム間（S2S）認証モジュールです。100% Go 標準ライブラリ実装で **PostgreSQL・MySQL 8.4・SQLite** に対応しています。
:::

## なぜ外部システムに人間アカウントのパスワードや長命 JWT を使わせてはいけないのか？

1. **権限範囲が広すぎる**：人間アカウントの資格情報が漏えいすると、その担当者が持つすべての権限が乗っ取られます。
2. **監査と独立失効が容易**：外部システムには独立した `PrincipalService`（ID 形式 `apikey:<id>`）が割り当てられ、他の人間ユーザーに影響せず単独で輪換・失効できます。
3. **権限昇格（Privilege Escalation）の防止**：`modules/apikey` は発行時に作成者自身が要求権限をすべて保持しているかを検査し、未保有権限の付与を `ErrPermissionEscalation` で即拒否します。

---

## ステップ 1：マイグレーション（`4500001_apikey.sql`）と権限定義の登録

```go title="API Key マイグレーション適用と apikeys.read / apikeys.manage 登録 ✅"
package main

import (
	"context"
	"database/sql"
	"io/fs"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/migration"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func bootstrapAPIKeySchema(ctx context.Context, adminDB *sql.DB, dialect dbport.Dialect) (*policy.Registry, error) {
	sources := migration.JoinFS(map[string]fs.FS{
		"apikey": apikeydb.MigrationsFor(dialect.Engine),
	})
	runner, err := migration.New(adminDB, dialect, sources, 4500001, 5000000)
	if err != nil {
		return nil, err
	}
	if err := runner.Apply(ctx, []migration.ModuleMigrations{
		{Module: "apikey", Directory: "apikey"},
	}); err != nil {
		return nil, err
	}
	return policy.NewRegistry(
		policy.DefinitionProviderFunc(apikey.RegisterPermissions),
	)
}
```

---

## ステップ 2：`apikey.Service` を `identity.Pipeline` と `NewAuthorizer` へ接続する

`*apikey.Service` は **`security/identity.Verifier`** を直接実装しており、ベース認可（`Base`）・任意のサービスポリシー（`ServicePolicy`）・絞り込み制約（`Restrictions`）を明示的に分離する **`NewAuthorizer(apikey.AuthorizerConfig{...})`** を提供します（`CreatorAuthority` は `apikey.Config` に一元設定し、具体型アサーションや透過デコレーターによる判定変化を完全に排除）：

```go title="完全接続：Store → Service → Pipeline → X-API-Key 抽出器 → NewAuthorizer ✅"
package main

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func wireAPIKeyModule(
	db *sql.DB,
	dialect dbport.Dialect,
	jwtVerifier secid.Verifier,
	baseAuthz policy.Authorizer,
	restrictions policy.RestrictionChecker,
) (*apikey.Service, *secid.Pipeline, policy.Authorizer, transport.CredentialExtractor, error) {
	// 1. 3DB 対応 Store を作成
	store, err := apikeydb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 2. DefaultMode を明示し、失効・期限通知フック付きで API Key Service を作成
	svc, err := apikey.NewService(apikey.Config{
		Store:       store,
		DefaultMode: apikey.AuthorityModeIndependentService,
		OnRevoked: func(ctx context.Context, target scope.ScopeRef, keyID string) {
			// 例：modules/realtime のアクティブ接続を即座に切断
			slog.Info("api key revoked", "tenant", target.TenantID, "key_id", keyID)
		},
		OnExpiring: func(ctx context.Context, k apikey.APIKey) error {
			// 例：管理者へメール／Webhook 通知
			slog.Info("api key expiring soon", "key_id", k.ID, "name", k.Name, "expires_at", k.ExpiresAt)
			return nil
		},
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 3. JWT Verifier と並べて svc を直接 identity.Pipeline へ登録
	pipe, err := secid.NewPipeline(jwtVerifier, svc)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// 4. X-API-Key 抽出器を定義し、OneCredential で 1 リクエスト最大 1 資格情報を強制
	apiKeyExtractor := func(r *http.Request) (secid.Credential, bool, error) {
		raw := strings.TrimSpace(r.Header.Get("X-API-Key"))
		if raw == "" {
			return secid.Credential{}, false, nil
		}
		return secid.Credential{Kind: secid.APIKeyKind, Value: raw}, true, nil
	}
	creds := transport.OneCredential(transport.BearerCredentials(), apiKeyExtractor)

	// 5. Base と Restrictions を明示的に組み合わせて Authorizer を構築（*policy.GrantAuthorizer は両方を実装）。
	wrappedAuthz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{
		Base:         baseAuthz,
		Restrictions: restrictions,
	})
	if err != nil {
		return nil, nil, nil, nil, err
	}

	return svc, pipe, wrappedAuthz, creds, nil
}
```

---

## ステップ 2.5：Creator-bound リアルタイム作成者認可・ドメイン ResourcePolicy・ワーカー再検証

:::tip[New in v0.8.0]
**v0.8.0** より、3DB 追加マイグレーション **`4920001_apikey_authority_mode.sql`** により **`AuthorityModeIndependentService`**（独立サービス資格情報；既存データは明示的にこのモードへバックフィル）と **`AuthorityModeCreatorBound`**（作成者の現在権限連動モード）を明確に分離しました。`AuthorityModeCreatorBound` では `Verify`・`Authorize`・`Rotate`・`CurrentKey`・`Revalidate` のすべてで `KeyValid AND CreatorActiveAndAdmitted AND CreatorCurrentlyAuthorized(permission) AND KeyCeilingContains(permission) AND RestrictionsPermit` を評価し、作成者の Allow 付与削除やアカウント停止が即座に反映されます。必要プロバイダ欠落時は起動時に fail-closed で拒否されます。
:::

```go title="Creator-bound API Key・ResourcePolicy・トランザクション内ワーカー再検証 ✅"
package main

import (
	"context"
	"errors"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	modid "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	secid "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func wireCreatorBoundAPIKey(
	store apikey.Store,
	idSvc *modid.Service,
	scopeReg *scope.Registry,
	ga *policy.GrantAuthorizer,
) (*apikey.Service, policy.Authorizer, error) {
	creatorAuth, err := apikey.NewCreatorAuthority(apikey.CreatorAuthorityConfig{
		Liveness: apikey.PrincipalLivenessFunc(func(ctx context.Context, tenantID string, p scope.PrincipalRef) error {
			if p.Kind != secid.PrincipalUser {
				return errors.Join(scope.ErrDenied, apikey.ErrCreatorInactive)
			}
			return idSvc.CheckAccountActive(ctx, tenantID, p.ID)
		}),
		Membership:  scopeReg,
		Permissions: ga,
	})
	if err != nil {
		return nil, nil, err
	}
	svc, err := apikey.NewService(apikey.Config{
		Store:            store,
		DefaultMode:      apikey.AuthorityModeCreatorBound,
		AllowedModes:     []apikey.AuthorityMode{apikey.AuthorityModeCreatorBound, apikey.AuthorityModeIndependentService},
		CreatorAuthority: creatorAuth,
	})
	if err != nil {
		return nil, nil, err
	}
	authz, err := svc.NewAuthorizer(apikey.AuthorizerConfig{
		Base:         ga,
		Restrictions: ga,
	})
	if err != nil {
		return nil, nil, err
	}
	return svc, authz, nil
}

// ドメインユースケースでは policy.Require + svc.CurrentKey(ctx) でリソース所有権を検証します。
func checkDomainResource(ctx context.Context, svc *apikey.Service, authz policy.Authorizer, ownsResource func(userID string) bool) error {
	return policy.Require(ctx, authz, "deployments.write", func(rCtx context.Context) error {
		k, err := svc.CurrentKey(rCtx)
		if err != nil {
			return err
		}
		if !ownsResource(k.Creator.ID) {
			return scope.ErrDenied
		}
		return nil
	})
}

// 信頼済みバックグラウンドワーカーの最終 ReadWrite UOW 内で非機密 KeyID により行ロック付き再検証（LockRow: true）。
func revalidateBeforeActivate(
	ctx context.Context,
	mgr uow.UnitOfWorkManager,
	svc *apikey.Service,
	restrictions policy.RestrictionChecker,
	target scope.ScopeRef,
	keyID string,
) error {
	return mgr.Within(ctx, uow.Options{Mode: uow.ReadWrite}, func(txCtx context.Context) error {
		_, err := svc.Revalidate(txCtx, apikey.RevalidateRequest{
			Target:       target,
			KeyID:        keyID,
			Permission:   "deployments.write",
			LockRow:      true,
			Restrictions: restrictions,
		})
		return err
	})
}
```

---

## ステップ 3：API Key の発行（作成者権限上限チェック）

```go title="作成者の権限上限を超えない API Key を発行 ✅"
package main

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func createAPIKey(ctx context.Context, svc *apikey.Service, creatorAuthz policy.Authorizer) (apikey.IssuedKey, error) {
	exp := time.Now().UTC().Add(30 * 24 * time.Hour)
	issued, err := svc.Create(ctx, creatorAuthz, apikey.CreateRequest{
		Name:        "nightly-erp-sync",
		Permissions: []string{"books.read"},
		ExpiresAt:   &exp,
	})
	// 注意：issued.Secret（標準形式 <prefix><random>、既定 pgak_<32 Base62>）はこの 1 回だけ返却され、DB には SHA-256 ハッシュのみ保存！
	return issued, err
}
```

### Scope 範囲の絞り込み（`ScopePolicy`）

API Key 発行時に `CreateRequest.ScopePolicy`（`identity.KeyScopePolicy`）と `AllowedScopes` を指定することで、アクセス可能な対象 Scope を制限できます：

- **`exact`**（`identity.ScopePolicyExact`・既定）：キーが束縛された単一の `ScopeRef` のみに厳密制限します（`AllowedScopes` は空必須）。
- **`subtree`**（`identity.ScopePolicySubtree`）：束縛 Scope とその動的な子孫ノードを許可します（`apikey.Config.Ancestry` の設定が必須、`AllowedScopes` は空必須）。
- **`allowlist`**（`identity.ScopePolicyAllowlist`）：束縛 Scope および `AllowedScopes` に明記した同一テナントの子孫のみを許可し、チェックごとにライブの祖先チェーンを再検証するため、別親へ付け替え（re-parent）られた場合は即座に fail-closed で拒否されます。

API Key の `Permissions` と `ScopePolicy` は `permission_grants` に新たな `ProviderKind` を追加する代わりに、`Service.NewAuthorizer`（および `creator_bound` モード時のリアルタイム `CreatorAuthority`）を通じて 4 層 Grant と積集合を取る資格情報シーリングとして機能します。全体の設計境界は[権限定義とロール §5](../permissions/definitions-and-grants.md)を参照してください。

---

## ステップ 3.5：カスタムプレフィックス・鍵長調整と `platform/settings` 連動

:::tip[New in v0.7.0]
**v0.7.0** より `modules/apikey` は業界標準の **`<prefix><random>`** 純 Base62（`[0-9A-Za-z]`）形式を採用し、DB の `APIKey.Prefix` には非機密の表示ヒントとして `<prefix><random[:8]>` を保存します（既発行の旧形式キーもそのまま検証可能で `Rotate` によりゼロダウンタイム移行できます）。また 3DB 追加マイグレーション **`4910004_apikey_revoke_reason.sql`** と UOW 対応 `apikey/database` により、`RevokeWithReason`（`APIKey.RevokeReason` 記録）、`ListByCreator`（本人または管理者向け照会）、`Config.AllowEmptyName`、`Config.Permissions` を追加しました。
:::

- **プレフィックス規約（`ValidatePrefix`）**：既定は `"pgak_"`。1〜32 文字の ASCII で先頭は `[A-Za-z0-9]`、以降は `[A-Za-z0-9_-]` を許可します（例：`"acme_live_"`、`"sk-acme-"`）。
- **鍵長規約（`ValidateSecretLength`）**：ランダム Base62 本体の文字数を指定します（既定 `32`、上限 `128`、下限 **`30`** により 8 文字の表示ヒントを除いても 128-bit 以上の未公開エントロピーを保証）。
- **マルチテナント `platform/settings` 連動**：`apikey.SettingDefinitions()` で `apikeys.prefix` と `apikeys.secret_length` を登録し、`apikey.Config.Settings` へ `*settings.Service` を注入します：
  - 解決順：`Locked Config > Organization > Enterprise > Tenant > Global > Config > Default`（`DisallowUserLayer: true` により、`settings.write.user` を持つ一般ユーザーによるテナントポリシーの弱体化を防止）。
  - 設定ストア障害や未登録キーは **fail-closed** で拒否し、既定値へ暗黙フォールバックしません。
  - テナントがプレフィックスや鍵長を変更した後に `Rotate` を実行すると最新ポリシーで新シークレットが発行され、旧シークレットも `gracePeriod` 中は有効です。

```go title="platform/settings でテナントごとの API Key プレフィックスと鍵長を設定 ✅"
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	apikeydb "github.com/pangolin-framework/pangolin/modules/apikey/database"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/platform/settings"
	settingsdb "github.com/pangolin-framework/pangolin/platform/settings/database"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func wireTenantConfigurableAPIKeys(
	ctx context.Context,
	db *sql.DB,
	dialect dbport.Dialect,
	cfgReader config.Reader,
	tenantAdminAuthz policy.Authorizer,
) (*apikey.Service, *settings.Service, error) {
	// 1. apikeys.prefix / apikeys.secret_length の定義と Config コンバーターを登録
	defs, err := apikey.SettingDefinitions()
	if err != nil {
		return nil, nil, err
	}
	setStore, err := settingsdb.NewStore(db, dialect, nil)
	if err != nil {
		return nil, nil, err
	}
	prov, err := settings.WithConfiguration(setStore, cfgReader, apikey.SettingConverters())
	if err != nil {
		return nil, nil, err
	}
	memCache, err := cache.NewMemory("app", "v1", 256)
	if err != nil {
		return nil, nil, err
	}
	setSvc, err := settings.NewWithOptions(prov, memCache, nil, time.Minute, settings.WithDefinitions(defs...))
	if err != nil {
		return nil, nil, err
	}

	// 2. setSvc を apikey.Service に注入（静的設定の場合は Config.DefaultPrefix / DefaultSecretLength を使用）
	akStore, err := apikeydb.NewStore(db, dialect)
	if err != nil {
		return nil, nil, err
	}
	akSvc, err := apikey.NewService(apikey.Config{
		Store:       akStore,
		DefaultMode: apikey.AuthorityModeIndependentService,
		Settings:    setSvc,
	})
	if err != nil {
		return nil, nil, err
	}

	// 3. テナント管理者が実行時にプレフィックスと鍵長を更新（他テナントや既存キーには影響なし）
	if _, err := setSvc.Update(ctx, tenantAdminAuthz, apikey.SettingKeyPrefix, json.RawMessage(`"acme_live_"`)); err != nil {
		return nil, nil, err
	}
	if _, err := setSvc.Update(ctx, tenantAdminAuthz, apikey.SettingKeySecretLength, json.RawMessage(`48`)); err != nil {
		return nil, nil, err
	}
	return akSvc, setSvc, nil
}
```

---

## ステップ 4：輪換・失効・期限通知ジョブ

```go title="ゼロダウンタイム輪換・即時失効・期限リマインダージョブ ✅"
package main

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/modules/apikey"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// 1. ゼロダウンタイム輪換：新しい秘密を発行しつつ、旧秘密を 2 時間の猶予期間だけ有効維持
func rotateAPIKey(ctx context.Context, svc *apikey.Service, authz policy.Authorizer, keyID string) (apikey.IssuedKey, error) {
	return svc.Rotate(ctx, authz, keyID, 2*time.Hour)
}

// 2. 漏えい疑い・廃止時に即時失効（OnRevoked フックを同時発火）
func revokeAPIKey(ctx context.Context, svc *apikey.Service, authz policy.Authorizer, keyID string) error {
	return svc.Revoke(ctx, authz, keyID)
}

// 3. 7 日以内に期限切れとなる鍵を定期スキャン（expiry_notified_at で重複通知を防止）
func notifyExpiringKeysJob(ctx context.Context, svc *apikey.Service, target scope.ScopeRef) error {
	_, err := svc.NotifyExpiring(ctx, target, 7*24*time.Hour)
	return err
}
```

### v0.8.2 ページネーション一覧とフィルタリング（`ListPage` / `ListByCreatorPage`）

:::tip[New in v0.8.2]
`v0.8.2` では既存の `List`／`ListByCreator` を維持したまま、ページング API **`svc.ListPage(ctx, authz, req)`** と **`svc.ListByCreatorPage(ctx, authz, creator, req)`**（および 3DB 複合インデックスマイグレーション **`4930001_apikey_list_indexes.sql`**）を追加しました（ADR21 参照）：
:::

- **Keyset カーソルと有界 Offset**：`apikey.ListRequest` は `Limit`（既定 `50`・上限 `100`）、排他的な `Cursor`（`(created_at DESC, id DESC)` の不透明キーセットカーソル。対象 `ScopeRef`・任意の `Creator`・フィルタ条件を束縛して別スコープや別条件への再利用を拒否）および有界 `Offset`（上限 `10000`）、さらに `Status`／`Mode` フィルタに対応し、返却される `KeyPage.Items` は常にハッシュ除去済みです。

---

## よくある落とし穴

- **❌ 落とし穴：`apiKeySvc` を `identity.Pipeline` に入れたのに `apiKeySvc.NewAuthorizer(...)` でラップし忘れる**
  `svc.NewAuthorizer(apikey.AuthorizerConfig{Base: ..., Restrictions: ...})` を通さないと、API Key は認証を通過しても鍵固有の `Permissions` 上限や認可モードが適用されません。
- **❌ 落とし穴：発行時の権限上限だけで `independent_service` 鍵が作成者の権限剥奪に追従すると思い込む**
  `AuthorityModeIndependentService` は発行・輪換時のみ上限検査する独立サービス向けモードです。作成者の停止・スコープ離脱・Allow 付与削除に即時連動させる場合は、必ず **`AuthorityModeCreatorBound`** と `CreatorAuthority` を明示選択してください。
- **❌ 落とし穴：同一リクエストに `Authorization: Bearer ...` と `X-API-Key: ...` を両方送る**
  `transport.OneCredential` は fail-closed 設計のため `ErrAmbiguousCredential`（401）で即拒否します。
- **❌ 落とし穴：平文シークレットをログに出したり、一覧 API で再表示しようとする**
  `APIKey.SecretHash` と `PrevSecretHash` は `json:"-"` が付いており、一覧では識別用の `Prefix` ヒント（例：`pgak_7xK9mPqR`、`acme_live_7xK9mPqR`）のみ表示します。

## 作成者を操作の主体にする

:::tip[New in v0.9.0]
既定ではサービスが主体です。`Config.CreatorAsPrincipal` を有効にすると `creator_bound` の主体は作成者になり、監査には `delegated_key_id` が残ります。`NewAuthorizer` と `policy.Require` で現在の権限、キーの上限と元のスコープを確認します。委任されたキーで発行やローテーションはできません。

SQL 監査では、先に `audit.MigrationsFor` と `audit.ChainMigrationsFor` を `4900002_audit_v060.sql` まで適用し、`extra_properties` を追加します。
:::

## 次のステップ

- CLI ツールやデスクトップ向けにパスワードレスの Ed25519 公開鍵認証を組みたい場合は **[公開鍵アウトオブバンド認証（`modules/pubkeyauth`）](pubkey-auth.md)** へ進みましょう。
