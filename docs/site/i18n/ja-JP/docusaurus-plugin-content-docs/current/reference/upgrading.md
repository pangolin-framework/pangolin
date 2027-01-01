---
title: バージョン選定と安全なアップグレードガイド
sidebar_label: アップグレードガイド
description: panGOlin 依存バージョンの固定方法、アップグレード前の標準チェック項目、および pangolin upgrade による生成プロジェクトの安全なアップグレード手順を解説します。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **アーキテクチャ上の現在地**: `バージョンガバナンスとメンテナンス` **`[ 正式リリース Tag の固定 -> アップグレード影響プレビュー (upgrade plan) -> バックアップと移行 -> 検証とロールバック計画 ]`**

本ドキュメントは開発中の **panGOlin v0.12.0-dev** に対応しています（最新公開安定版は **`v0.11.1`**。公開済みの `v0.11.0`・`v0.10.0`・`v0.9.2`・`v0.9.1`・`v0.8.5`・`v0.8.3`・`v0.8.2`・`v0.8.1`・`v0.7.1`・`v0.6.0`・`v0.5.1`・`v0.4.0`・`v0.3.0`・`v0.2.0`・`v0.1.0` はヘッダーのバージョンメニューに凍結保存されており、`v0.7.0` と `v0.9.0` は `retract` されそれぞれ `v0.7.1` と `v0.9.1` 以降に置き換えられました）。今後の新バージョン公開後も、過去のドキュメントおよびサンプルコードは凍結・保存されます。

---

## `v0.11.1` から `v0.12.0-dev` へのアップグレード（プレビュー：決定エンジン・WebAuthn/Passkeys・SCIM 2.0・シークレット Builder・Mode C 外部認可・ページング DTO）

:::tip[New in v0.12.0-dev]
`v0.12.0-dev` は `v0.11.1` 上に構築され、5 つの柱を追加します：(1) 決定／ルールエンジン（`modules/decisions`・`modules/decisions/cel`・`modules/decisions/stateful`・`modules/decisions/ai`・`modules/workflow/cel`）；(2) WebAuthn/Passkeys（`modules/identity/webauthn`）および SCIM 2.0（`modules/scim`）；(3) 並べ替え可能 `config.Builder`・マルチソース `SecretStore`・純 Go `kernel/config/oskeyring`；(4) 動的・外部認可 Mode C（ADR28、`security/scope/external`・`modules/externalcred`・`modules/decisions/policy`）；(5) 統一ページング契約・Keyset SQL・型安全 Query DTO（ADR29、`application/paging`・`TypedQueryEndpoint`）。既存の `workflow.StepSpec` および `identity.Session` の構造体形状と比較可能性は、独立した `ConditionalDefinitionSpec`／`ConditionalStepSpec`／`ConditionalDefinitionStore` および `SessionAuthenticationStore` 契約により維持されます。**正式な `v0.12.0` タグは未公開のため、本番プロジェクトは引き続き `@v0.11.1` に固定してください。**
:::

1. **追加型マイグレーション（`4970001`–`4970006` および `4980001`–`4980003`、有効化モジュールのみ適用）**：
   - `4970001_decisions.sql`（`modules/decisions/database`、3 エンジン）
   - `4970002_decisions_cel.sql`（`modules/decisions/cel/database`、3 エンジン）
   - `4970003_decisions_stateful.sql`（`modules/decisions/stateful/database`、3 エンジン）
   - `4970004_identity_webauthn.sql`（`modules/identity/webauthn/database`、3 エンジン）
   - `4970005_scim.sql`（`modules/scim/database`、3 エンジン）
   - `4970006_identity_session_webauthn.sql`（`modules/identity/database`、3 エンジン；認証方式の証跡を同一トランザクションで保存する `session_authentications` テーブルを追加）
   - `4980001_policy_role_templates.sql`（`security/policy/database`、3 エンジン；3 層ロールテンプレート上書き）
   - `4980002_externalcred.sql`（`modules/externalcred/database`、3 エンジン；`id_token` 不要 S256 PKCE OAuth2 とマシン資格情報ストア）
   - `4980003_oauth_generations.sql` を適用してから全レプリカを同時に更新し、保留中の認可をやり直してください。独自の PKCE ストアには `OAuthFlowStore` が必要です。アカウントの資格情報の失効、接続の変更、同一 ID での再作成により既存のコールバックは無効になります。コード交換前と保存時に世代を照合します。`expires_in` は省略するか、表現可能な正の整数秒を指定してください。
2. **並べ替え可能設定・マルチソースシークレット・`oskeyring`**：
   - 後方互換の 5 層 `config.NewLoader`（`defaults < file < secrets < environment < cli`）を維持し、並べ替え可能な `config.Builder` と `app.WithConfigBuilder`（`app.Sources` とは排他）を追加しました。
   - 純標準ライブラリ `SecretStore` 群（`MapStore`・`ChainStore`・`RouterStore`・`DirStore`・`UserSecretsStore`・`KeyPerFileProvider`）および純 Go／CGO ゼロの `kernel/config/oskeyring`（Windows 上限 2560 bytes、ヘッドレス Linux では `ErrUnavailable`）を [`pangolin secrets`](cli-secrets.md) とともに提供します。詳細は [設定 Builder とマルチソースシークレット](../fundamentals/secrets.md) を参照してください。
3. **動的・外部認可（Mode C、ADR28）**：
   - `security/scope/external`（UOW 外でプリフェッチして HMAC-SHA256 で `ScopeBinding.AuthorityRevision` に署名、UOW 内での再取得は禁止）、`policy.RoleResolver`／`RuleEvaluator`／`BatchRuleEvaluator`／`RoleTemplateStore`、`modules/externalcred`（`keyring.PurposeExternalCred`）、および `modules/decisions/policy`（`RestrictOnly: true`、`Undetermined` は fail-closed）を追加しました。
   - CLI に `pangolin module add <name> --preset scope --kind <KIND> --parent <PARENT> --authority external` を追加しました。`pangolin check` と `pangolin doctor` は非ブロッキングの `archguard.CheckAuthzDesign` を実行します（`pangolin.json` の `"strictAuthzDesign": true` で厳格化可能）。詳細は [動的・外部認可](../security/dynamic-and-external-authorization.md) を参照してください。
4. **統一ページング契約と型安全 Query DTO（ADR29）**：
   - 純標準ライブラリの `application/paging`（`PAGING_CONTRACT_PURITY` 検査）、`persistence/database` の `WhereBuilder.KeysetAfter`／`EntitySelect.After`（`PERSISTENCE_NO_APPLICATION_IMPORT` 検査）、`transport/http` の `DecodeQuery`／`TypedQueryEndpoint`（`AUTHZ_ENDPOINT_REQUIRES_POLICY` 対象）、および `VersionedRouter` の OpenAPI 3.1 DTO スキーマ自動生成を追加しました。
   - 既存 Store 契約を維持したまま 5 モジュール（`modules/identity`・`modules/filemanagement`・`modules/objectversioning`・`security/policy`・`platform/features`）に任意の `Paged*Store` を追加し、`--preset crud` でページング DTO 垂直スライスを直接生成できます。詳細は [統一ページングと Query DTO](../data/paging-and-dto.md) を参照してください。
5. **認証キャッシュ契約と自動復旧**：
   - カスタムの `identity.Store`／`apikey.Store` ラッパーは `AuthSnapshotValidator`／`KeySnapshotValidator` を転送する必要があります。未転送の場合、`NewService` は警告を出力しキャッシュを無効化して Store を直接参照します。
   - キャッシュヒット時も、書き込み側がキャッシュ接続を失った場合に他インスタンスで即時失効させるため、軽量な `SELECT 1` ライブ検証（`ValidateAuthSnapshot`／`KeySnapshotCurrent`）を 1 回実行します。
   - エポックの削除と置換が両方失敗した場合、`modules/internal/authcache.Guard` は未反映キーを上限 4096 件まで記録して一時的にキャッシュをバイパスし、復旧後に `BypassOrRecover` が単一実行で補完して自動再開します（上限超過時のみメモリ保護のため永続バイパスへ移行）。
   - ゼロ値 `kernel/cache.Key` は JSON `null` としてシリアライズされ、トップレベルの `null` は何も変更せずスキップされるため、構造体の任意フィールドと互換性を保ちます。
6. **ライフサイクル・フック・クエリ強化**：
   - `identity.Service.ActivateAccountSystem` は `StateSuspended -> StateActive` のみを許可し（`StateActive` に対しては冪等、承認待ちや却下済みアカウントを `ErrInvalid` で拒否して承認フローのバイパスを防止）、SCIM の `CreateUser` は `InitialState: identity.StateActive` を明示します。
   - すべての `identity.Config.OnSessionRevoked` と `apikey.Config.OnRevoked` コールバックは `uow.AfterCommit` でコミット後へ遅延実行されます。`apikey/database.Store.RevokeCreatorBoundByUser` は書き込みロック付きの再読み取りループと `secret_hash` 条件更新を用い、並行作成・ローテーション下でも失効した全キーを確実に返却します。
   - `oidcserver.Server.RevokeSubjectGrants` は既存の暗号化 Store 内に有効主体インデックスを保持し（新規 SQL マイグレーション不要、定常時 `O(K)` 参照；新規テナントは初回クライアント／DCR 登録時に有効化、既存テナントは `RevokeSubjectGrants` 時に上限付きでバックフィル、`Cleanup` は孤立エントリの削除のみ担当）。
   - `persistence/database.WhereBuilder.Not` は `nil` または空グループに対して `1 = 0` を追加し、否定条件の省略時にフェイルクローズします。

---

## `v0.11.0` から `v0.11.1` へのアップグレード（権威スナップショット再利用とシングルテナントキャッシュ修正）

:::tip[New in v0.11.1]
`v0.11.1` は `main`（`v0.11.0`）からのホットフィックス版で、2 件の不具合を修正します：(1) `security/scope/hierarchy` が UOW 外での解決時に 2 本の `AuthorityDB` 接続を同時占有してデッドロック・スナップショット不整合を起こす問題（`internal/readsnapshot` を通じて `modules/organization` と `tenancy/database.Authority.Check` で単一の読み取り専用 `*sql.Tx` を再利用）；(2) `kernel/cache.NewKey` が予約パーティション `"host"` を拒否し既定シングルテナントの `tenancy.DefaultHostTenantID`（`"host"`）が失敗する問題（非公開 `host bool` フラグを分離し `:t:host:` と `:h:` の分離を維持）。**DB マイグレーション変更なし・新規サードパーティ依存なし。**
:::

1. **ルートおよび使用中のオプションサブモジュールを更新**：
   ```sh
   go get github.com/pangolin-framework/pangolin@v0.11.1
   # オプションサブモジュール（同一 v0.11.1 タグ）:
   # modules/ai/openai, modules/identity/oidc, modules/mcp, modules/oidcserver,
   # persistence/bob, persistence/ent, platform/blob/s3, platform/cache/redis,
   # platform/tabular/excel
   ```
2. **CLI 生成プロジェクト**: `go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1` を導入し、プロジェクトルートで [ランタイムの更新](cli-upgrade.md)（`pangolin upgrade`）を実行してください。
3. **互換性とマイグレーション**：データベースマイグレーションは不要です。`tenancy.DefaultHostTenantID` は `"host"` のまま後方互換を維持します。詳細: [v0.11.1 リリースノート](https://github.com/pangolin-framework/pangolin/blob/v0.11.1/docs/release-notes/0.11.1.md)。

---

## `v0.10.0` から `v0.11.0` へのアップグレード（コンプライアンス・業務協業・分散キャッシュ・運用コントロールプレーン）

:::tip[New in v0.11.0]
`v0.11.0` は `v0.10.0` 上に構築され、宣言的カスタム Scope 階層（`security/scope/hierarchy`・`persistence/scopecatalog`・`--preset scope`）、PII フィールド暗号化と監査差分（`security/pii`・`platform/audit`）、オブジェクトメタデータ／編集ロック／共有リンク v2、メールとアプリ内通知、ファイル管理と表形式 I/O（`platform/tabular` + 分離サブモジュール `platform/tabular/excel`）、承認と動的ワークフロー、Host／Events／Jobs HTTP コントロールプレーン、および統一分散キャッシュポート `kernel/cache`（ADR27、12 ホットパス、`platform/cache.NewScoped`、`platform/cache/redis.Module`、`platform/settings.ResolveTenant`）を提供します。**ルート `go.mod` への新規サードパーティ依存なし・履歴マイグレーション変更なし。**
:::

1. **ルートおよび使用中のオプションサブモジュールを更新**（`.xlsx` ストリーミング I/O は独立サブモジュール `platform/tabular/excel` に分離されています）：
   ```sh
   go get github.com/pangolin-framework/pangolin@v0.11.1
   # オプションサブモジュール（同一 v0.11.1 タグ）:
   # modules/ai/openai, modules/identity/oidc, modules/mcp, modules/oidcserver,
   # persistence/bob, persistence/ent, platform/blob/s3, platform/cache/redis,
   # platform/tabular/excel
   ```
2. **CLI 生成プロジェクト**: `go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1` を導入し、プロジェクトルートで [ランタイムの更新](cli-upgrade.md)（`pangolin upgrade`）を実行してください。
3. **追加型マイグレーション（`4959999` PG/MySQL および `4960001`–`4960018`、有効化モジュールのみ適用）**：
   - `4960001_scope_authority_open_catalog.sql`（`persistence/scopecatalog`、PostgreSQL 専用）
   - `4960002_aiworkspace_ancestry_rls.sql`（`modules/aiworkspace/database`、PostgreSQL 専用）
   - `4960003_declarative_scopes.sql`（`security/scope/hierarchy/database`、3 エンジン）
   - `4960004_objectmetadata.sql`（`modules/objectmetadata/database`、3 エンジン）
   - `4960005_objectlocking.sql`（`modules/objectlocking/database`、3 エンジン）
   - `4960006_sharelink_v2.sql`（`modules/sharelink/database`、3 エンジン）
   - `4960007_notification.sql`（`modules/notification/database`、3 エンジン）
   - `4960008_filemanagement.sql`・`4960015_filemanagement_scoped_parent.sql`・`4959999_filemanagement_recover_parents.sql`（PG/MySQL）・`4960017_filemanagement_recover_parents.sql`（SQLite）
   - `4960009_workflow_dynamic.sql`（`modules/workflow/database`、3 エンジン）
   - `4960010_approval.sql`・`4960014_approval_stage_round.sql`・`4960018_approval_pending_rounds.sql`（`modules/approval/database`、3 エンジン）
   - `4960011_tenantmanagement.sql`（`modules/tenantmanagement/database`、3 エンジン）
   - `4960012_jobs_cron_control.sql`・`4960013_jobs_cron_owner_controls.sql`・`4960016_jobs_cron_backfill.sql`（`platform/jobs/database`、3 エンジン）
4. **キャッシュ・コントロールプレーン・マイグレーションの注意**：
   - 新規オプション HTTP コントロールプレーンとミドルウェア：`modules/tenantmanagement/http`（`Host-only`）、`events/http`（trace 検証付きデッドレター再送）、`platform/jobs/http`（UOW 内キャンセル／再送および Cron 制御）、`modules/sharelink/http` 短縮コード API・`SuspendMiddleware()`。
   - 複数インスタンス構成では `platform/cache/redis.Module` と `cache.require_distributed=true` の設定を推奨します。外部から `pangolin_security.tenant_memberships` を更新する場合は `tenancy.InvalidateTenantMembership` を呼び出してください。
   - 未バックフィルまたは改ざんされた開発期 Cron マイグレーションは `migration.ErrIncompatible` で fail-closed 拒否されます。
   - 詳細: [v0.11.0 リリースノート](https://github.com/pangolin-framework/pangolin/blob/v0.11.0/docs/release-notes/0.11.0.md)。

---

## `v0.9.2` から `v0.10.0` へのアップグレード（AI 鉄籠・Scope DAG SPI・PG RLS 2 モード・`pangolintest`・ネットワーク境界）

:::tip[New in v0.10.0]
`v0.10.0` は `v0.9.2` の `modules/pubkeyauth` 修正をすべて包含し、AI 迂回防止と Permission 認可の鉄籠（`tools/archguard` + `pangolin check` + `--preset crud` + `modules/books/`）、カスタム／並列 Scope 階層コア SPI、PostgreSQL RLS 2 モード（`enforced | app_only` + `reconcile-rls`）、公開テストハーネス `pangolintest`、任意の `kernel/uid`、CORS／CSRF／全モード API バージョニング／SSE／ストリーミング、`platform/httpclient`・RFC 8693 トークン交換、および 3 言語《機能・パッケージ選定ガイド》を提供します。**ルート `go.mod` への新規サードパーティ依存なし・履歴 `.sql` 変更なし・新規 DB マイグレーションなし。**
:::

1. **ルートおよび使用中のオプションサブモジュールを更新**: 上記「`v0.11.0` から `v0.11.1` へのアップグレード」の手順に従い、最新の `v0.11.1` パッケージおよび CLI を導入してください。
2. **CLI 生成プロジェクト**: 上記の `v0.11.1` CLI を使用して [ランタイムの更新](cli-upgrade.md)（`pangolin upgrade`）を実行してください（`upgrade runtime` 時に `AGENTS.md`・`CLAUDE.md`・`.github/copilot-instructions.md`・`.cursor/rules/pangolin.mdc` の 4 種の AI ルールが同期更新されます）。
3. **設定・挙動の確認**:
   - 既存 PostgreSQL 環境は既定で `database.postgres.rls_mode = enforced`（`FORCE RLS` + 3 ロール分離）を維持します。単一 Owner マネージド PG や段階移行時のみ `PANGOLIN_POSTGRES_RLS_MODE=app_only` を明示指定してください。
   - `pangolin module add <name> --preset crud --depends persistence,authorization` が実装されました。`--preset crud` の失敗を検証していた既存テストは未知の preset（例: `--preset unknown`）へ更新してください。
   - 新規雛形は `modules/books/` に配置され、`CHECK(scope_kind='tenant')` は撤去されています。
   - 詳細: [v0.10.0 リリースノート](https://github.com/pangolin-framework/pangolin/blob/v0.10.0/docs/release-notes/0.10.0.md)。

---

## `v0.9.1` から `v0.9.2` へのアップグレード（`pubkeyauth` 所有者アカウント活性チェック修正）

:::tip[New in v0.9.2]
`v0.9.2` は `main` 向けのセキュリティパッチであり、停止・非アクティブアカウントが `modules/pubkeyauth` のデバイス鍵で認証通過・チャレンジ発行・登録／ローテーション完了を行えてしまう不具合を修正します（`v0.6.0` で非推奨化された `modules/deviceauth` は対象外）。**新規 DB マイグレーションなし・新規サードパーティ依存なし。**
:::

1. **ルートおよび使用中のオプションサブモジュールを更新**: 上記「`v0.11.0` から `v0.11.1` へのアップグレード」の手順に従い、最新の `v0.11.1` パッケージおよび CLI を導入してください。
2. **CLI 生成プロジェクト**: 上記の `v0.11.1` CLI を使用して [ランタイムの更新](cli-upgrade.md)（`pangolin upgrade`）を実行してください。
3. **設定変更（`modules/pubkeyauth` fail-closed 必須化）**:
   - `pubkeyauth.Config.Accounts`（`pubkeyauth.AccountChecker`）が**既定で必須**となりました。未指定または typed-nil の場合、`NewService` は `ErrAccountCheckerRequired` を返します。
   - `*modules/identity.Service` は `CheckAccountActive(ctx, tenantID, accountID) error` をそのまま満たすため、ラッパーやモジュール間 import なしで `Accounts: idSvc` を渡せます。任意で `Membership: scopeRegistry` を指定すると `Key.Scope` 所属も再検証します。
   - ローカルアカウント権威を持たない構成や単体テストに限り `pubkeyauth.WithoutAccountCheck()` を明示指定してください（空または前後空白付き ID は引き続き拒否されます）。
   ```go
   svc, err := pubkeyauth.NewService(pubkeyauth.Config{
       Store:      store,
       Accounts:   idSvc,         // *identity.Service directly satisfies AccountChecker
       Membership: scopeRegistry, // optional: revalidates Key.Scope membership
   })
   ```
4. **検証順序・エラーマッピング・一括失効**:
   - 検証順序は `!key.Revoked` → Ed25519 署名検証（未認証の状態プローブ防止）→ `Accounts`（および任意の `Membership`）活性チェック → `ConsumeChallenge`（拒否時は `last_used_at` を更新しません）で固定されています。
   - `Verify`（`security/identity.Verifier`）は非アクティブな所有者を `secid.ErrUnauthenticated` にマップし、権威障害時は `ErrAuthorityUnavailable`（および `scope.ErrAuthorityUnavailable`）を保持します。
   - `authorizeUserScope` は `authz != nil` の場合でも空でないトリム済み `PrincipalUser` を要求します。
   - `pubkeyauth.Store` を変更せず所有者配下の全有効鍵を失効させる `Service.RevokeOwnerKeys(ctx, authz, owner, reason) (int, error)` を追加しました。
   - 詳細: [v0.9.2 リリースノート](https://github.com/pangolin-framework/pangolin/blob/v0.9.2/docs/release-notes/0.9.2.md)。

---

## `v0.8.5` から `v0.9.1` へのアップグレード（`v0.9.0` を `retract`・置換）

:::tip[New in v0.9.1]
`v0.9.1` は `v0.9.0` を正式に置き換えます（`design/` 配下 2 ファイルに含まれていた読点 `、` により `go get @v0.9.0` のモジュール zip 生成が失敗した問題を修正し、ルートおよび全 8 公開サブモジュールで `retract v0.9.0` を宣言するとともに、CI・pre-push・リリースワークフローに実際の `go get` 検証ゲートを追加しました）。`v0.9` 世代の全機能として、Nested UOW と不変 `domain.ValueObject`（ADR22）、オプションのヘッドレス `modules/oidcserver` サブモジュール（ADR23）、オプションの `kernel/options` と HTTP ミドルウェア組み立て（ADR24）、オプションの MVC／Pages／静的ファイル／分離テンプレート／Web リソース（ADR25）、4 層分離 AI Agent／ツール／Workspace／マルチ組織単一インストール MCP（ADR26）、`persistence/ent` サブモジュールおよび下流導入強化を提供します。ルート `go.mod` への新規サードパーティパッケージ追加はゼロ（既存の `filippo.io/edwards25519 v1.2.0` を indirect から直接依存へ昇格）で、既存の 15 モジュールに強制移行はありません。
:::

1. **ルートおよび使用中のオプションサブモジュールを更新**: 上記「`v0.11.0` から `v0.11.1` へのアップグレード」の手順に従い、最新の `v0.11.1` パッケージおよび CLI を導入してください（取り下げ済みの `v0.9.0` は使用しないでください）。
2. **追加型 3 エンジンマイグレーション**（該当モジュールを有効化する場合のみ適用）:
   - `4930002_identity_username_policy.sql`（`modules/identity/database`；`CaseSensitiveUsername` の既定値は `false`、有効化前にオフライン照合を実施）
   - `4940001_oidc_records.sql`（`modules/oidcserver/database`、オプション）
   - `4950001_aitools_approvals.sql`（`modules/aitools/database`、オプション）
   - `4950002_aiagent.sql`（`modules/aiagent/database`、オプション）
   - `4950003_aiworkspace.sql`（`modules/aiworkspace/database`、オプション）
3. **設定と挙動の確認**:
   - `uow.max_nested_depth` と `uow.max_nested_count` は省略可能です（既定 `8`／`128`）。明示する場合は正の整数のみ許可されます。
   - `modules/oidcserver` を採用する場合、既存 RP が ID Token の `tenant_id` を参照していないか確認してください（既定では省略、Client 単位で `includeTenantID: true` を設定可能）。
   - `transport/http.ServerParticipant.Wrap` は Quiesce 後に `503` Problem Details（`SERVICE_DRAINING`、`Retry-After: 1`）を返します。
   - 履歴: [v0.9.1 リリースノート](https://github.com/pangolin-framework/pangolin/blob/v0.9.1/docs/release-notes/0.9.1.md)。

---

## `v0.8.3` から `v0.8.5` へのアップグレード

Go モジュールを更新するか、v0.8.5 の CLI で[同梱ランタイムを更新](cli-upgrade.md)してください。データベースのマイグレーションは不要です。[有効な権限一覧](../security/authorization.mdx)でボタンの表示を制御している場合は、一覧を再取得し、組織が制限した操作が非表示になることを確認してください。

## `v0.8.2` から `v0.8.3` へのアップグレード

1. データベースをバックアップし、Runner と有効なモジュールを一緒に更新します。既定の順不同適用を有効にしたまま、サービスの起動前にマイグレーションを実行します。厳密な昇順モードでは、番号の小さい未適用の処理が拒否されます。
2. **MySQL 8.4** では、[Organization と Jobs のマイグレーション](../data/migrations.md)の前に関連する書き込みを停止します。`3100000` と `4000000` は親テーブルがすでに `utf8mb4_bin` の場合に対応します。`3100002` がエラー 3780 で失敗した場合はデプロイを再実行してください。親子の ID の大文字と小文字が一致しない場合は、元のテーブルと履歴を保持し、先にデータを照合してください。
3. **PostgreSQL** では従来の Tenant マイグレーションのソースを維持し、`3100005` を適用します。[組織の権限設定](../security/organizations.md)に従って読み取り専用のログインを用意します。新しいテンプレートで `PANGOLIN_SCOPE_AUTHORITY_DSN` を省略すると従来の接続が使われます。
4. **既存の CLI プロジェクト** では[ランタイムの更新](cli-upgrade.md)後にルートの `go.mod` を確認します。専用ログインを使う場合は新しい組織テンプレートの `foundation/profile.go`、`compose.yaml`、`deploy/init/002-organization.sql` と比較し、既存のデータベースにロールを別途設定してください。これらのプロジェクトファイルは自動的には上書きされません。

---

## `v0.8.1` から `v0.8.2` へのアップグレード：実プロダクト導入ギャップ解消・行ロック・API Key ページング

:::tip[New in v0.8.2]
`v0.8.2` は下流プロダクトによる `v0.8.1` 導入フィードバックの 5 項目を解消するリリースです（ADR21 参照）。ルート `go.mod` への新規サードパーティ依存追加はゼロで、API Key ページング用の追加複合インデックスマイグレーション **`4930001_apikey_list_indexes.sql`** 1 本のみを含みます。
:::

| 領域 | `v0.8.2` の主な修正・拡張点 | アップグレード時の注意 |
|---|---|---|
| **Migration の名前空間横断バックフィルと完全性検査**（`persistence/migration`） | `New`／`NewPostgres` に `Option` を追加；SHA-256 検証付き `WithAllowOutOfOrder(true)` を既定で有効化し、共有台帳でのバックフィルを許可；読み取り専用 `CheckModulesCompatibility(ctx, modules)` と `WithRequiredModules`／`WithTableNames`／`WithLockKey` を追加 | DB マイグレーション不要；単一リポジトリで厳密な単調増加を強制する場合は `migration.WithAllowOutOfOrder(false)` を指定；起動時チェックは `CheckModulesCompatibility` を推奨 |
| **`application.Runner` の UOW 内認可タイミング**（`application`） | `AuthzTiming`（既定 `AuthzTimingInUOW`、UOW 開始後・冪等リプレイ前に評価）を追加し、`database.Current(txCtx)` や行ロックを使う DB バックエンド Authorizer に対応；`WithAuthzTiming` および `CommandSpec`/`QuerySpec.AuthzTiming` で指定可能 | DB マイグレーション不要；`Authorizer` は既定でトランザクション `context.Context` を受け取ります；接続取得前のステートレス拒否が必要な場合は `AuthzTimingBeforeUOW` または `AuthzTimingBeforeAndInUOW` を設定 |
| **3DB 中立の行ロックと PostgreSQL トランザクション Advisory Lock**（`persistence/database`、`persistence/postgres`、`persistence/bob`） | `database.RowLock`・`Dialect.RowLockClause`・`QuerySpec.Lock`・`EntitySelect[T].ForUpdate/ForShare/...`（`QueryWrite`/`QueryRowWrite` 経由で `ReadWrite` UOW を強制）、機能フラグ `RowLockWaitOptions`/`TransactionAdvisoryLock`、`postgres.AdvisoryXactLock`、`bob.RowLockGuardMod` を追加 | 追加のみの互換変更；SQLite は `NoWait`／`SkipLocked` に対して `ErrCapabilityRequired` を返却 |
| **API Key ページネーションと複合インデックス**（`modules/apikey`、`modules/apikey/database`） | 既存の `List`／`ListByCreator` を維持し、`Service.ListPage`／`ListByCreatorPage`（Scope／Creator／フィルタ束縛の keyset `Cursor` または有界 `Offset`）と `Store.ListPage` を追加 | `modules/apikey/database` 利用時は **`4930001_apikey_list_indexes.sql`** を適用；**独自の `apikey.Store` 実装は `ListPage(ctx, target, PageQuery)` の追加が必要** |
| **OIDC `subject` の厳密検証**（`modules/identity/oidc`） | `oidc.ValidateSubject`（`MaxSubjectLength = 255`）を追加し、リンク解除および `DBStore` における暗黙の `strings.TrimSpace` を廃止；前後空白や制御文字を `ErrInvalid` で拒否 | DB マイグレーション不要；前後空白付き `subject` の自動トリムに依存していた呼び出し側は正確な `subject` を渡してください |

---

## `v0.8.0` から `v0.8.1` へのアップグレード：認証境界の修正と CLI 雛形修正

:::tip[New in v0.8.1]
`v0.8.1` は `v0.8.0` に対する新規依存ゼロ・新規 DB マイグレーションゼロ・破壊的 API 変更ゼロのパッチリリースです。`modules/identity` のスライディングアイドルタイムアウト排他境界と全検証通過後のみのセッション更新、`modules/identity/oidc` の `IssuerURL` 末尾スラッシュ保持（OpenID Connect Discovery 1.0 §4.3 厳密一致）、および `pangolin new` 雛形 `README.md` への CLI バージョン出力を修正しています。
:::

| 領域 | `v0.8.1` の主な修正点 | アップグレード時の注意 |
|---|---|---|
| **Identity セッションのアイドルタイムアウトと更新タイミング**（`modules/identity`、`modules/identity/database`） | `isSessionIdleExpired` を排他期限（`now >= LastSeenAt + IdleTimeout`、絶対期限 `ExpiresAt` と統一）へ厳格化；`VerifySession`・`checkTokenAccountStatus`・`Refresh` に事前／更新前 `ctx.Err()` と所有者チェックを追加し、全検証（Refresh 時の Access Token 発行含む）通過後のみ `Store.TouchSession` を呼び出すよう修正 | DB マイグレーション不要；ちょうど `LastSeenAt + IdleTimeout` に到達したリクエストはタイムアウト判定になります。`VerifySession` 後に独自の拒否チェックを行う呼び出し側は、`ReadWrite` UOW 内で拒否時にロールバックするか、`ReadOnly` UOW 内で検証してください |
| **OIDC `IssuerURL` 末尾スラッシュの厳密保持**（`modules/identity/oidc`） | `normalizeAndSealProvider` で前後空白のみトリムし `IssuerURL` の末尾 `/` をそのまま保存；`HandleCallback` と `validateTicketAgainstProvider` も末尾 `/` を落とさず厳密一致で検証（Auth0・Entra ID・Keycloak など末尾 `/` 付き発行者に準拠） | DB マイグレーション不要；ディスカバリ文書の `issuer` に末尾 `/` が含まれる場合はそのまま `ProviderConfig.IssuerURL` に設定してください。末尾 `/` のない既存設定への影響はありません |
| **CLI 雛形 `README.md` と 3 言語ドキュメント同期**（`internal/scaffold`、`docs/site`） | `pangolin new` が生成する `README.md` の固定 `0.1.0` を `{{VERSION}}` 動的展開へ修正；3 言語の `v0.8` 強化解説および独立サブモジュール導入手順を同期 | `go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1` で CLI を更新すると反映されます |

---

## `v0.7.1` から `v0.8.0` へのアップグレード：Creator-bound API Key・多モジュール並行フェンス・RLS 全面強化

:::tip[New in v0.8.0]
`v0.8.0` では `modules/apikey`・`security/policy`・`security/scope`・`tenancy`・`modules/organization`・`modules/identity`・`platform/jobs` に対し計画的な破壊的セキュリティ強化を実施しました（ADR16 参照）：永続化モード `AuthorityModeIndependentService`／`AuthorityModeCreatorBound` の明確な分離、具体型アサーションに依存していた旧 `svc.Authorizer(base)` の廃止と `svc.NewAuthorizer(apikey.AuthorizerConfig) (policy.Authorizer, error)` への置換、公開契約 `policy.PrincipalAuthorizer`／`policy.RestrictionChecker`・`scope.MembershipChecker` の導入、および信頼済みワーカー向け `Revalidate` + `Store.GetForShare` 行ロックガードを提供します。スキーマは 3DB 追加マイグレーション **`4920001_apikey_authority_mode.sql`** で提供され、既存鍵は明示的に `'independent_service'` へバックフィルされます。
:::

| 領域 | `v0.8.0` の主な変更点 | アップグレード時の注意（破壊的変更を含む） |
|---|---|---|
| **2 モード API Key と明示的 Authorizer 合成**（`modules/apikey`、`modules/apikey/database`） | `AuthorityModeIndependentService`／`AuthorityModeCreatorBound`、`NewCreatorAuthority`、`CurrentKey`、`KeyPrincipalID`、`Revalidate`、`Store.GetForShare` を追加；旧 `svc.Authorizer(base)` を廃止し `svc.NewAuthorizer(apikey.AuthorizerConfig{...}) (policy.Authorizer, error)` へ置換 | **`4920001_apikey_authority_mode.sql`** を適用；`apikey.Config.DefaultMode` を明示設定（`CreatorBound` 有効時は `CreatorAuthority` 必須）；`svc.Authorizer(base)` を `svc.NewAuthorizer(...)` へ移行し `error` を処理；独自 `apikey.Store` 実装は `AuthorityMode` と `GetForShare` を追加 |
| **安定した Policy 合成と親権限 Deny 統一**（`security/policy`） | `PrincipalAuthorizer`、`RestrictionChecker`、`RulesExplicitlyDenied` を追加；`*policy.GrantAuthorizer` の親権限明示 Deny 伝播を User／Role／Tenant／System 全層で統一 | 透過 `Authorizer` デコレーターで判定が変わらなくなります；Role／Tenant 層の親 Deny が子権限を遮断しない前提の旧設定がある場合は見直してください |
| **中立メンバーシップ・活性照会ポート**（`security/scope`、`tenancy`、`modules/organization`、`modules/identity`） | `scope.MembershipChecker`（`scope.Registry`・`tenancy.Provider`・`organization.Provider`/`Store` が実装）と `identity.Service.CheckAccountActive` を追加 | 追加のみの互換変更 |
| **API Key 委任バックグラウンドジョブ**（`platform/jobs`、`platform/jobs/database`、`platform/jobs/postgres`） | 非機密 `jobs.Job.CredentialID` を追加し、`Actor.Kind == "service" && CredentialID != ""` での `Delegated: true` と `Enqueue` 時の紐付け検証に対応 | DB マイグレーション不要；ワーカーは `CheckActor` と最終 `uow.ReadWrite` 内で `apikey.Service.Revalidate(..., LockRow: true)` を呼び出してください |
| **OIDC 承認待ちアカウントと UOW コミット整合**（`modules/identity/oidc`） | `CompleteUnboundCreate` を `(CreateResult, error)`（`CreateAuthenticated`／`CreatePendingApproval`）へ進化させ、承認待ち時に `err == nil` を返して外層 `uow.Within` が `Account`＋`ExternalLink` を原子コミットできるように改善；事前検証失敗時に `LinkTicket` を消費しない | **破壊的シグネチャ変更**：`tokens, acc, err := oidcSvc.CompleteUnboundCreate(...)` を `res, err := oidcSvc.CompleteUnboundCreate(...)` に変更し `res.Status` で分岐してください |
| **Blob ハードクォータ・アップロードリース・UOW ガード**（`platform/blob`、`platform/blob/database`） | `QuotaReserveStore`・`CommittedTransitionStore`・`ExpiredStagedClaimStore` と新規 `StateUploading` リースフェンシング（`ReserveAndInsertUploading`／`RenewUploadLease`／`CompleteUpload`／`ClaimExpiredOrphan`）を `blob.MetadataStore` 必須契約へ統合；`Stage`／`Overwrite` はアクティブ UOW 内で fail-closed（UOW 内置換向けに `OverwriteFromStaged` を追加）；`QuotaFeature` 宣言時に `WithQuotaChecker` が未設定なら `Register` で拒否 | **`4920002_blob_quota.sql`** と **`4920003_blob_upload_lease.sql`**（SQLite 12-step 再構築含む）を適用；**破壊的インターフェース変更**：独自 `blob.MetadataStore` は統合された原子的契約を実装し、`Stage` は `uow.Within` 外で呼び出してください |
| **OIDC 信頼世代分離と多ソースロール所有権**（`modules/identity/oidc`、`security/policy`、`security/policy/database`） | `ProviderConfig.Generation`・`ExternalLink.IssuerURL`/`ProviderGeneration`・`RotateProviderTrust`・`ErrIssuerChangeDenied` を追加（既存リンクがある状態での `IssuerURL`/`ClientID` 書き換えを拒否）；`CompleteUnboundCreate`/`CompleteUnboundBindForAccount` で `AllowedGroups` と信頼世代を再検証；`policy.RoleAssignment` に第一級 `Origin`・原子的 `SyncOriginRoles`／`UnassignRoleByOrigin`・安定ロック行を導入し、手動割当と複数 IdP のロールを分離 | **`4920004_oidc_issuer_generation.sql`**・**`4920005_policy_role_assignment_origin.sql`**・**`4920006_policy_origin_lock.sql`** を適用（既存の旧ロール割当は明示的に照合）；**破壊的インターフェース変更**：`oidc.Store` のリンク操作に `generation` 引数と `CountProviderLinks` を追加、`policy.GrantStore` に `UnassignRoleByOrigin` と `SyncOriginRoles` を追加 |
| **OIDC 設定 revision・provider incarnation・インスタンス単位 link fence、Blob ハードリース・tombstone fence 再検証・クリーンアップ所有権、バージョンプルーニングのトランザクション tombstone**（`modules/identity/oidc`、`platform/blob`、`platform/blob/database`、`modules/objectversioning/blob`） | `ProviderConfig` に `Revision`（設定全体の楽観的並行制御トークン）と `Incarnation`（削除・再作成で再利用されない識別子）を追加し、`AuthState`／`LinkTicket` は `ProviderIncarnation` に束縛；`ExternalLink` に不変の `LinkID` と `RoleOrigin()` を追加し、`Config.LinkTx` で callback・create／bind・unbind を Store と RoleStore 共有のトランザクション内で実行、`RoleStore` の有無を問わず `(link_id, account_id)` のインスタンス単位 link fence（`UpdateLinkSyncedRoles`／`VerifyLink`／`DeleteLink`）を通過。Blob のアップロードリースはハードリースになり、`MarkDeleting` は `StateUploading` を拒否、`Stage` は `Provider.Delete` 前に `AbandonUpload` で所有権を検証し、GC は `FinalizeOrphan` で fence 未延長を再検証して tombstone を削除。`modules/objectversioning/blob.PruneCleanup` は書き込み可能 UOW 内で共有参照を保護しつつ `StateDeleting` tombstone を原子記録（コミット前の物理削除を廃止） | **`4920008_oidc_provider_revision.sql`** と **`4920009_oidc_link_id.sql`** を適用；**破壊的変更**：provider 更新は読み取った `Revision` と `Incarnation` を返送する必要あり（なければ `ErrConflict`）、`oidc.Store` は `CompareAndSwapProvider` 第 3 引数を期待 revision に変更し `VerifyLink(ctx, link)` を追加、`UpdateLinkSyncedRoles`／`DeleteLink` は `ExternalLink` を受け取る；`blob.MetadataStore.CompleteUpload` に `now`、`ClaimExpiredOrphan` に fence 時刻を追加し `AbandonUpload` と `FinalizeOrphan` を新設。アップグレード中の進行中 OIDC ログインは再開始が必要。`modules/objectversioning/blob` の `BeforeOverwrite` と `PruneCleanup` はどちらもアクティブな書き込み可能 UOW を必須とし（standalone の `Container.Overwrite` は `UOW_REQUIRED`、UOW 外で `Stage`＋UOW 内で `OverwriteFromStaged` を使用；プルーニング後の物理削除はバックグラウンドの `Registry.CollectOrphans` が実行）。`security/policy/database` の UOW 外のすべての読み書きは PostgreSQL で束縛スコープの RLS を設定した短いトランザクションで実行され、3 エンジンとも単一トランザクションでコミットされる。ADR18・ADR19・ADR20 参照 |
| **発番・Settings・Webhook・PubKeyAuth・APIKey・Router 強化**（`modules/{serialnumber,webhook,pubkeyauth,apikey}`、`platform/{settings,cache/redis}`、`kernel/clock`、`transport/http`、`tools/archguard`） | `pubkeyauth.Store.ConsumeChallenge` が `expectedFingerprint` を直接必須化（旧シグネチャと任意 `CheckedChallengeStore` を廃止）；`webhook.Store` を単一トランザクション `FinalizeDelivery`（`lease_until > now` 厳格検査＋配信更新＋サーキットブレーカー更新）へ統合；`settings/database.RunAtomic` がアクティブ UOW のエラー／panic 時に `SetRollbackOnly` を自動設定し、逸出 `WritableProvider` を `ErrTxClosed` で遮断；`serialnumber.SettingsStore` に `settings.AtomicProvider` を埋め込み `MigrateV050CountersStrict`（`DryRun`/`Strict`＋PG `BYPASSRLS` 事前検証）を追加；`VersionedRouter` が正規化 OpenAPI パス衝突を登録時に拒否（`RouteMeta.ExcludeFromOpenAPI`/`OpenAPIPath` 追加）；`apikey.NewWorkerRevalidateRequest`（既定 `LockRow: true`、鍵失効を直列化し作成者活性・ロールは操作内スナップショットとして明記）；`archguard` が `WHERE ... OR` 恒真式と未フィルタ `UNION` 分岐を検知 | **破壊的インターフェース変更**：独自 `pubkeyauth.Store`・`webhook.Store`・`serialnumber.SettingsStore` を統合契約へ更新；衝突する ServeMux OpenAPI パスは `ExcludeFromOpenAPI` または `OpenAPIPath` で明示分離；`v0.5.0` 発番移行は `MigrateV050CountersStrict(..., V050MigrationOptions{DryRun: true, Strict: true})` で事前検証してください |
| **PostgreSQL ロール起動検証・Outbox／Inbox・TenantDB・DI・ArchGuard 強化**（`persistence/{postgres,tenantdb}`、`events/{outbox,inbox,nats}`、`kernel/di`、`tools/archguard`） | `postgres.ValidateAppRole`／`(*Resource).ValidateAppRole`／`ErrUnsafeRole`／`WithOwnedSchemas`／`WithForceRLSTables` を追加（`NOSUPERUSER`・`NOBYPASSRLS`・`MEMBER` 権限昇格とテーブル所有権を検証し起動処理へ接続）；`outbox.Policy.Validate()` で `SendTimeout < Lease` を厳格化；`tenantdb.RouterConfig.RequireDedicated` を追加；`inbox.Receiver.ReceiveWithReject` と `nats.Delivery.Reject(ctx)` を追加；`kernel/di` で Singleton 生成をリクエストスコープのキャンセルおよび値から完全分離；`archguard` で `.Begin()`・`.Conn()`／`.Acquire()`・`pgx.Connect*` を検知対象に追加しルール別にファイル分割 | **検証厳格化**：`SendTimeout >= Lease` を設定している既存の `outbox.Policy` は起動時に `Policy.Validate()` で拒否されます。`SendTimeout < Lease` に調整してください；PostgreSQL 環境では **`4920007_jobs_worker_enqueue.sql`**（最小 worker 登録列権限）を適用 |

---

## `v0.7.1` へのアップグレード：統一 DI クロック（`kernel/clock`）・迂回防止ガードレール・`retract v0.7.0`

:::tip[New in v0.7.1]
`v0.7.1` は `v0.7.0` を正式に置き換えます（初期タグ移動による `sum.golang.org` 不整合解消のため、ルートおよび全 4 公開サブモジュールの `go.mod` に `retract v0.7.0` を記載）。統一 DI 注入クロック **`kernel/clock`**（`Clock`／`TimerClock`／`System()`／`*Fake`）とホスト組み込み Singleton 自動注入、`events/postgres`・`platform/jobs/postgres` の全 23 箇所の SQL `now()` パラメータ化、**`tools/archguard`** の 5 つのクロック迂回防止ルール、および厳格な 2 段階リリース pre-push ハードロックを追加しました。新規 DB マイグレーションはありません。
:::

| 領域 | `v0.7.1` の主な変更点 | アップグレード時の注意 |
|---|---|---|
| **統一 DI クロック**（`kernel/clock`、`kernel/di`、`kernel/module`、`kernel/runtime`、`kernel/app`） | 依存ゼロの `kernel/clock`（`Clock`／`TimerClock`／`System()`／`*Fake`／`NewSentinelFake()`／`clock.Func`）を新設。`kernel/runtime` が `ProvideBuiltIn` により `clock.Clock` と `clock.TimerClock` をホスト組み込み Singleton として自動登録（`app.WithClock`／`runtime.Options.Clock`）し、`DependsOn` 不要で全モジュールコンストラクタへ注入可能 | 従来 `WithClock(fn)` や `Config.Clock` に `func() time.Time` を渡していた箇所は、`clock.Clock` または `clock.Func(fn)` へ変更してください |
| **実時間直書き・SQL `now()` の全面撤廃**（`events/*`、`platform/*`、`persistence/*`、`security/*`、`modules/*`、`observability`） | 既存 30 箇所のクロックオプションを `clock.Clock` へ統一し、未対応だった 17 コンポーネントにもクロック注入を追加。`events/postgres`（14 箇所）・`platform/jobs/postgres`（9 箇所）の DML `now()` をすべて `s.clock.Now().UTC()` 引数化 | DB マイグレーション不要。`*clock.Fake`／`clock.NewSentinelFake()` により `time.Sleep` ゼロで期限・リースを検証可能 |
| **静的クロック迂回防止ルール**（`tools/archguard`、`internal/scaffold`） | 5 ルール（`CLOCK_NO_DIRECT_WALL_CLOCK`、`CLOCK_NO_DIRECT_SLEEP_OR_TIMER`、`CLOCK_NO_INLINE_SYSTEM_CLOCK`、`CLOCK_NO_SQL_WALL_CLOCK`、`TEST_NO_WALL_CLOCK_WAIT`）およびネストされた Go サブモジュールの動的検出を追加。`pangolin new` で既定有効 | 実 OS タイムアウトや実ブローカー I/O 待機には `//archguard:allow-wall-clock reason=...` または `//archguard:allow-test-wait reason=...` を明記 |
| **Go Module Retract と 2 段階リリースロック** | ルートおよび全 4 公開サブモジュールで `retract v0.7.0` を宣言。`.githooks/pre-push` でリリースタグの削除・移動、`main` とタグの同時 push、3 タグ超の同時 push を機械的に禁止 | 取り下げ済みの `v0.7.0` ではなく `@v0.7.1` を指定してください |

---

## `v0.6.0` から `v0.7.0` へのアップグレード：UOW 全ストア統一、エンタープライズ認証・認可とオフライン監査検証

:::tip[New in v0.7.0]
`v0.7.0` では OIDC `RequireApproval` 時の `ExternalLink` 未保存バグ修正と 6 つの主要 DB ストアの `persistence/uow` 対応（SQLite `MaxOpen(1)` デッドロック解消・原子的ロールバック対応）を実施し、`v1.0.0` 前に `identity.Store`・`policy.GrantStore`・`pubkeyauth.Store`・`apikey.Store` インターフェースを整理しました。既存の `3000001`–`4900002` マイグレーションは一切変更せず、追加マイグレーション **`4910001`–`4910004`** として提供します（アプリ独自マイグレーション基準は引き続き `5000000+`）。
:::

| 領域 | `v0.7.0` の主な変更点 | アップグレード時の注意 |
|---|---|---|
| **UOW 対応 DB ストア統一**（`identity/database`、`identity/oidc`、`pubkeyauth/database`、`apikey/database`、`keyring/database`、`settings/database`） | 6 ストアすべてが `persistence/database.Current(ctx)` の既存 UOW トランザクションへ自動参加し、SQLite `MaxOpen(1)` でもデッドロックせず原子的ロールバックを実現；`settings/database` は無効化通知を `uow.Committed` 後へ遅延 | `identity.Store`・`policy.GrantStore`・`pubkeyauth.Store`・`apikey.Store` の独自実装がある場合は追加メソッドの実装が必要 |
| **アカウントライフサイクルと任意 Email**（`modules/identity`、`modules/identity/database`） | `ChangePassword`／`RevokeAllOtherSessions` で保持した現在セッション（`KeepSessionID`）の既存アクセストークンが失効誤判定される不具合を修正；`AllowOptionalEmail`（空メール複数共存）、`UpdateProfile`／`AdminUpdateAccount`（`Revision` 維持）、`DeleteAccount` + `OnAccountDeleted`、`ResetPassword`／`ResetPasswordSystem`、`RegisterRequest.InitialState`、`CreateExternalAccountWithOptions`、動的 `TTLResolver`、`IdleTimeout`、`SessionTouchInterval`、カスタム `Permissions` を追加 | 導入時に **`4910001_identity_optional_email.sql`** を適用（SQLite は外部キー子表を保持する安全な 12-step 再構築を実行） |
| **エンタープライズ OIDC と連携管理**（`modules/identity/oidc`） | `RequireApproval` 下で `ExternalLink` を先保存するよう修正；`AllowPrivateNetworks`／`AllowLoopback`、Provider 別 `CAPEM`／`InsecureSkipVerify`／`HTTPClientForProvider`、`AllowedGroups`、`RegistrationMode`、差し替え可能 `StateStore`、`PeekLinkTicket`、`CompleteUnboundBindForAccount`、`ListAccountLinks`、`UnbindAccountLink` を追加 | 導入時に **`4910002_oidc_enterprise.sql`** を適用 |
| **ポリシー検索・集計とカスケード削除**（`security/policy`、`security/policy/database`） | `GetRoleByName`、`RoleHolderCounts`、`RoleHolders`、`ListRoleAssignments`、`DeleteRoleCascade`、`WithPermissionCodes` を追加 | DB マイグレーション不要 |
| **公開鍵認証・API Key・オフライン監査検証**（`modules/pubkeyauth`、`modules/apikey`、`platform/audit`） | `pubkeyauth` に `RevokeKeyWithReason`・`ListKeysForOwner`・`GetEnrollmentForViewer`・`AllowPaddedBase64`・`AllowEmptyDeviceLabel`・`PermissionManage`、`apikey` に Base62 設定連動・`RevokeWithReason`・`ListByCreator`・`AllowEmptyName`・`Permissions`、`audit` に `PreviewArchiveBefore`・`ChainReport.ArchivedThroughSeq`/`ArchivedArchiveID`・`VerifyArchiveChain` を追加 | 導入モジュールに応じて **`4910003_pubkeyauth_revoke_meta.sql`**・**`4910004_apikey_revoke_reason.sql`** を適用（`audit` はマイグレーション不要） |

---

## `v0.5.1` から `v0.6.0` へのアップグレード：`modules/pubkeyauth` 新設と監査 4 層拡張

:::tip[New in v0.6.0]
`v0.6.0` では **`modules/pubkeyauth`**（Public-Key Challenge-Response Authentication with Out-of-Band Enrollment、RFC 10027 Section 6.1.16 準拠）を新設し、旧 **`modules/deviceauth`** を正式に非推奨化（Deprecated）するとともに、**`platform/audit`** と **`platform/audit/http`** を 4 層の直交拡張機構で強化しました。既存の `3000001`–`4800035` マイグレーションは一切変更せず、追加マイグレーション **`4900001_pubkeyauth.sql`** と **`4900002_audit_v060.sql`** として提供します。
:::

| 領域 | `v0.6.0` の主な変更点 | アップグレード時の注意 |
|---|---|---|
| **公開鍵アウトオブバンド登録とチャレンジ・レスポンス認証**（`modules/pubkeyauth`、`modules/pubkeyauth/database`、`security/identity`） | 登録時に確認コードを発行せず、承認時にポリシーに応じて使い捨て確認コードを生成（`awaiting_confirmation` → `ConfirmEnrollment` + `*InvalidCodeError{AttemptsLeft}`）、手動公開鍵インポート（`ImportKey`）、設定可能な `Protocol`（Audience・ドメインタグ・3 ヘッダー・エンコーディング）、署名検証後に使い捨て 32-byte チャレンジを原子的消費、Audience 結合二重証明鍵輪換、および `security/identity.PublicKeyKind` を追加 | `modules/pubkeyauth` 導入時に **`4900001_pubkeyauth.sql`** を適用 |
| **旧デバイス認証モジュールの非推奨化**（`modules/deviceauth`、`modules/deviceauth/database`） | Go ドキュメントとマニュアルで `// Deprecated:` を明記。`v0.5.1` 後方互換のためコンパイルと既存テストのみ維持 | 新規・既存システムとも [`modules/pubkeyauth`](../security/auth-modules/pubkey-auth.md) へ移行してください |
| **監査 4 層直交拡張**（`platform/audit`、`platform/audit/http`） | `Record.Extra`（`domain.ExtraProperties` + `ExtensionManager`）、fail-closed 機密キー防御と `WithExtraRedactor`、`WithEnricher`、同一トランザクション `WithWriteHook`、3DB 共通 B-Tree インデックステーブル `record_attributes`（`WithIndexedProperties`）、複数アクション `Actions[]`／`Attributes`／`seq` Keyset `Cursor`／`Order`、`ExportWithCursor`、`WithCSVExtraColumns`、`pangolin-audit-v3`（`Extra` 空時は `v2` とビット一致）、`WithEntryHasher`／`WithGenesisHash`／`WithLegacyVerifyHashers`、および `platform/audit/http` カスタマイズオプションを追加 | `audit.ChainMigrationsFor(engine)` 経由で **`4900002_audit_v060.sql`** を適用（基本 `audit.Migrations` は `3000002` のまま維持） |

---

## `v0.5.0` から `v0.5.1` へのアップグレード：セキュリティ・正確性強化パッチと追加マイグレーション

:::tip[New in v0.5.1]
`v0.5.1` は **`v0.5.0` および `v0.1.0`–`v0.4.0` 全モジュール** を対象とした包括的なセキュリティ・正確性・7 次元テスト品質ゲート強化パッチリリースです。リリース済みの `3000001`–`4800008` マイグレーションファイルは一切変更せず、スキーマ補正はすべて後方互換な追加パッチマイグレーション **`4800009`–`4800035`** として提供されます。
:::

| 領域 | `v0.5.1` 強化ポイント | アップグレード時の注意 |
|---|---|---|
| **発番機と 3DB シーケンス**（`modules/serialnumber`、`platform/sequence`） | 可変幅カスタム文字盤の静的単射性証明（`AMBIGUOUS_DISK_SYMBOLS`）、DP `Start` 解析、長さプレフィックス付き `CounterKey`、96-bit `StructureHash`、3DB `int64` オーバーフロー保護、MySQL 単一文デッドロック回避、`PermissionManageGlobal`、ページネーション上限制御を追加 | **`4800009_sequence_v051.sql`**（PG Host RLS + MySQL `utf8mb4_bin`）を適用。曖昧なカスタム文字盤はコンパイル時に拒否されます |
| **オブジェクトバージョン・タグ・Blob・ステートマシン**（`modules/objectversioning`、`modules/objecttags`、`platform/blob`、`platform/statemachine`） | バージョン管理 3 テーブルに完全な `(tenant_id, scope_kind, scope_id)` 所有者分離とネイティブ原子 `UpsertLabel` を追加。`objecttags` の読み書きで `CheckVisible` を強制。`blob` のパストラバーサル防止とコミット後削除。`statemachine` の `CanFire`/`PermittedTriggers` テナント検証と fail-closed 化 | **`4800010_objectversioning_v051.sql`** と **`4800033_blob_v051.sql`** を適用 |
| **ワークフローと Saga**（`modules/workflow`、`modules/processmanager`） | `Suspend`/`Resume` ゲート・トランザクション状態分離・並列イベント配送・補償エラー記録を強化。`processmanager` の `ScheduleTimeout` 実 `jobs/database.Store` 連携・コミット後キャンセル・完全な Scope 所有者分離を修正 | **`4800011_workflow_v051.sql`** と **`4800012_processmanager_v051.sql`** を適用 |
| **文脈伝播・UOW ルーティング・定義ストア・マルチ DB・拡張属性**（`transport/http/propagation`、`persistence/uow`、`persistence/tenantdb`、`platform/definitions`、`domain`） | `propagation.Middleware` を既定 fail-closed 化（ヘッダー欠損時は 401、公開混在ルートでは `AllowMissingHeader: true` を明示設定）。`NewRoutingManager` の入れ子 `Required` と `leasedTx.Commit` デッドロック／フック転送を修正。`Impersonate` 時に残存 UOW／Scope／Tenancy を自動クリア。`definitions` のネイティブ原子 UPSERT、`ExtraProperties` の `int64`/`NaN`/`Inf` 検証、`archguard` 検査を強化 | **`4800013_definitions_v051.sql`** と **`4800014_tenantdb_v051.sql`** を適用。公開ルートで `propagation.Middleware` を共用する場合は `AllowMissingHeader: true` を明示設定してください |
| **永続化コア・認可・組織ガバナンス・認証モジュール**（`persistence/*`、`security/*`、`tenancy`、`modules/{organization,identity,apikey,deviceauth}`） | `persistence/bob` の SQL `OR` 優先度分離バグ修正、`mysql.Open` の `ClientFoundRows`/`ParseTime`/`UTC` および `sqlite` `_foreign_keys=1` 強制、`policy` Deny 優先＋PG `FORCE RLS`、`organization` の 3DB 永続 `ownerless` トリガーと `Resume()` 所有者検証、`identity` 原子 TOTP リプレイ防止・セッション版数、`oidc` SSRF／`email_verified` 検証、`apikey` 回転権限上限＋CAS、`deviceauth` `confirm_code_hash` マスクと総当たりロックアウト | **`4800015`–`4800018`**・**`4800024`–`4800025`**・**`4800027`–`4800030`** を適用。`log_bin=ON` の MySQL 8.4 で `4800017` のトリガー作成を行う場合は `SUPER` 権限または `log_bin_trust_function_creators = 1` が必要です |
| **イベント・ジョブ／Cron・監査・SaaS・CLI**（`events/*`、`modules/realtime`、`platform/{audit,jobs,settings,i18n,features}`、`modules/{webhook,sharelink}`、`internal/scaffold`） | `audit` を `pangolin-audit-v2` 長さプレフィックスハッシュ・PG `FORCE RLS`・MySQL デッドロック回避 X-lock・CSV 注入中和へ強化。`jobs` Cron の先エンキュー化とロック順序 `Purge`、`inbox.Candidates()` の HoL ブロッキング回避、`webhook` 同一テナント内 Scope 分離と SSRF 検証、`sharelink` の UOW 参加、`i18n` のホスト依存 `Local` 拒否、`scaffold` バックアップシンボリックリンク検証 | **`4800019`–`4800023`**・**`4800026`**・**`4800031`–`4800032`**・**`4800034`–`4800035`** を適用 |

### `v0.5.1` 追加パッチマイグレーション一覧（既存の `3000001`–`4800008` は不変）

- **`v0.5.0` モジュールパッチ（`4800009`–`4800014`）**：`4800009_sequence_v051.sql`、`4800010_objectversioning_v051.sql`、`4800011_workflow_v051.sql`、`4800012_processmanager_v051.sql`、`4800013_definitions_v051.sql`、`4800014_tenantdb_v051.sql`
- **テナント・Scope・組織・冪等性（`4800015`–`4800018`）**：`4800015_tenancy_v051.sql`（MySQL）、`4800016_scope_catalog_v051.sql`（MySQL）、`4800017_organization_v051.sql`（MySQL／SQLite）、`4800018_idempotency_v051.sql`（MySQL）
- **イベント・ジョブ／Cron・監査チェーン（`4800019`–`4800023`）**：`4800019_events_v051.sql`、`4800020_jobs_v051.sql`、`4800021_jobs_cron_v051.sql`、`4800022_audit_v051.sql`（MySQL）、`4800023_audit_chain_v051.sql`
- **キーリング・権限・設定・認証（`4800024`–`4800030`）**：`4800024_keyring_v051.sql`、`4800025_permissions_v051.sql`、`4800026_settings_v051.sql`、`4800027_identity_v051.sql`、`4800028_identity_oidc_v051.sql`、`4800029_apikey_v051.sql`、`4800030_deviceauth_v051.sql`
- **i18n・Editions・Blob・Webhook・ShareLink（`4800031`–`4800035`）**：`4800031_i18n_v051.sql`、`4800032_editions_v051.sql`、`4800033_blob_v051.sql`、`4800034_webhook_v051.sql`、`4800035_sharelink_v051.sql`

---

## `v0.2.0` から `v0.3.0` へのアップグレード：不具合修正と新規マイグレーション

:::tip[New in v0.3.0]
`v0.3.0` では認証・API ガバナンス機能群の追加に加え、`v0.2.0` の監査で見つかった **18 件のコア不具合（`PGL-001`–`PGL-018`）** を全面修正しました（並列キュー容量制御、UOW リソース回収、楽観ロックオーバーフロー、DataFilter 型安全性、SQLite 並列性、`archguard` 迂回対策）。
:::

| 領域 | 修正された `v0.2.0` の不具合・強化点 | アップグレード時の注意 |
|---|---|---|
| **Outbox / Inbox / Jobs 並列容量制御**（`events/database`、`platform/jobs/database`） | 並列書き込み時に `COUNT(*)` 検査で上限超過し得る競合を修正し、PostgreSQL / MySQL / SQLite 共通の $O(1)$ `queue_counters` 行ロック方式と `Purge`/完了時の回収へ刷新 | **`3200003_events_capacity.sql`** と **`4000002_jobs_capacity.sql`** の適用が必要 |
| **UOW `Begin` 異常時回収と Typed-Nil 保護**（`persistence/uow`） | カスタム `Resource.Begin` がエラーと同時に `Transaction` や Go typed-nil interface を返した場合の接続リーク／panic を修正し、`CleanupTimeout` 内で自動的に `Rollback`/`Release` を実行 | 破壊的変更なし |
| **楽観ロック版数オーバーフロー防止**（`domain`、`persistence/database`） | `domain.ErrVersionOverflow` と `domain.ValidateNextVersion` を追加し、`math.MaxInt64` 加算時の暗黙オーバーフローを防止 | `MaxInt64` 加算時は `ErrVersionOverflow` を返却 |
| **DataFilter 厳格型チェックと明示保護**（`persistence/datafilter`） | 型名文字列のヒューリスティック判定を廃止し、`datafilter.RegisterProtected[F]()`・埋め込み型の再帰検査・能力インターフェース契約で `scope`/`tenancy`/`database.Owner` を保護。多段ポインタ（`**T`）や無名型を拒否し、`tenant` を含む正当な業務型の誤検知を解消 | 独自セキュリティ境界型は `datafilter.RegisterProtected[T]()` で登録 |
| **SQLite 既定プラグマ強化**（`persistence/sqlite`） | ファイル型 SQLite に既定で `_pragma=busy_timeout(5000)` と `_pragma=journal_mode(WAL)` を自動付与（`foreign_keys(1)` 強制は維持）し、並列読み書き時の即時 `SQLITE_BUSY` を解消 | DSN で `busy_timeout`/`journal_mode` 上書き可（`foreign_keys` 無効化は不可） |
| **`tools/archguard` 意味解析強化と権限コード検査** | import エイリアス・関数値追跡、SQL コメント除去と `WHERE`/`ON` 句内の `deleted_at` 厳格検査（`SELECT deleted_at` やコメント偽装を遮断）、エスケープコメントの `reason=...` 必須化、さらに `DefinedPermissions`（`PERMISSION_UNDEFINED`）を追加 | 既存エスケープコメントに空でない `reason=...` を記載してください |
| **`kernel/vfs` Typed-Nil 保護とレース修正** | `MountLayer` で typed-nil `fs.FS` を事前拒否し、`kernel/module` と `security/keyring` の並列テスト競合を修正、主要 8 ベンチマークを追加 | 破壊的変更なし |

### `v0.3.0` で追加されたフレームワーク SQL マイグレーション一覧

- **コア容量修正（既存環境アップグレード時に必須）**：`3200003_events_capacity.sql`（`events/database`）、`4000002_jobs_capacity.sql`（`platform/jobs/database`）
- **新規オプションモジュール**：`4200001_keyring.sql`、`4300001_permissions.sql`、`4300002_settings.sql`、`4400001_identity.sql`、`4400002_identity_oidc.sql`、`4500001_apikey.sql`、`4600001_deviceauth.sql`（アプリ固有マイグレーションは引き続き `5000000` 以降）

---

## 1. 依存関係を安定して固定する方法

- **標準 Go プロジェクト**: `go get github.com/pangolin-framework/pangolin@v0.11.1` で `go.mod` に具体的なリリースタグを固定し、`go.mod` と `go.sum` の両方をバージョン管理に含めることで、チーム全体と CI で完全に同一の依存バージョンを再現できます。
- **CLI 生成プロジェクト**: インストール済みの `pangolin` CLI（`go install github.com/pangolin-framework/pangolin/cmd/pangolin@v0.11.1`）、同梱 `framework/`、および `runtime-manifest.json` を同じバージョンに保ち、アップグレード時は必ずターゲットバージョンの `pangolin upgrade` を使用して 3-way 差分比較とハッシュ検証を実行してください。

---

## 2. アプリケーションをアップグレードする前の 4 つの標準チェック

1. ターゲットバージョンのドキュメントおよび API／必須設定の変更点を確認します（**イベントの `SchemaVersion` はフレームワークバージョンと独立**しており、フレームワーク更新時に既存イベント形式をインプレースで書き換えてはいけません）。
2. 先に隔離されたテスト環境で依存関係を更新し、全テストスイートを実行します。
3. データベーススキーマの互換性を確認します。構造変更を伴う場合は、必ず [バックアップ・復元とアップグレード検査](../platform/backup-restore.md) に従ってバックアップを取得・検証してください。
4. ロールバック手順を確認したうえで、先にデプロイマイグレーションを実行し、その後 API と Worker をローリングアップデートします。

---

## 3. CLI 生成プロジェクトの安全なアップグレードワークフロー（`pangolin upgrade`）

`pangolin new` で作成したプロジェクト向けに、フレームワークは「**事前プレビュー・暗黙の上書きゼロ・自動バックアップ・検証可能なロールバック**」を軸とした 4 ステップのアップグレード手順を提供しています（ターゲットバージョンの同一系 CLI を用いて生成プロジェクトのルートで実行します。全引数、期待出力、ロールバックコマンドは [安全アップグレード CLI マニュアル](cli-upgrade.md) を参照してください）。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# ステップ 1：バージョン差分とファイル別変更分類の読み取り専用プレビュー（書き込みゼロ）
pangolin upgrade plan

# ステップ 2：競合と欠損の読み取り専用ドライラン検査；競合時は非ゼロ終了コード（書き込みゼロ）
pangolin upgrade --dry-run

# ステップ 3：競合ゼロ時に新版 framework/ と manifest を安全適用（.pangolin-backup/<UTC>/ へ自動バックアップ）
pangolin upgrade runtime

# ステップ 4：バージョンと全チェックサムを読み取り専用検証し -mod=readonly で build / test / vet を実行
pangolin upgrade verify
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# ステップ 1：バージョン差分とファイル別変更分類の読み取り専用プレビュー（書き込みゼロ）
pangolin upgrade plan

# ステップ 2：競合と欠損の読み取り専用ドライラン検査；競合時は非ゼロ終了コード（書き込みゼロ）
pangolin upgrade --dry-run

# ステップ 3：競合ゼロ時に新版 framework/ と manifest を安全適用（.pangolin-backup/<UTC>/ へ自動バックアップ）
pangolin upgrade runtime

# ステップ 4：バージョンと全チェックサムを読み取り専用検証し -mod=readonly で build / test / vet を実行
pangolin upgrade verify
```

</TabItem>
</Tabs>

### `plan` の 7 種類の 3-way 差分分類を理解する

| 分類 | 状態（Base / Local / Target） | `upgrade runtime` の挙動 |
|---|---|---|
| `unchanged` | 3 者すべて完全一致 | 変更なし |
| `update` | ローカル未変更、ターゲット版で更新あり | ターゲット版へ安全に更新 |
| `keep` | ローカル内容が既にターゲット版と一致 | ローカルファイルを保持 |
| `add` | ターゲット版で新規追加された管理対象ファイル | 自動的に追加 |
| `remove` | 基準版にあり、ローカル未変更、ターゲット版で削除 | 安全に削除 |
| `conflict` | ローカルとターゲット版の双方で変更、または差分のある管理対象ファイルをローカルで削除 | **適用を拒否**。パスと SHA-256 のみ出力（ファイル内容は漏洩しない）、暗黙の上書きは絶対に行わない |
| `missing` | 基準版とターゲット版は同一だが、ローカルで管理対象ファイルを削除 | **適用を拒否**。復元または対処を促す |

- `runtime` に新しい SQL マイグレーションが含まれる場合は、アップグレードと検証完了後に `go run ./cmd/migrate` を実行してから API を起動してください。
- 適用途中でエラーが発生した場合、CLI は自動的に `.pangolin-backup/<UTC>/` からの復元を試み、明示的なロールバックコマンドを出力します（Windows PowerShell および Bash での手動復元手順は [安全アップグレード CLI マニュアル](cli-upgrade.md#2-自動リカバリと手動ロールバック) を参照してください）。
- **人手によるレビューが引き続き必要な項目**: `plan` サマリー内の API／Migration／設定の件数変化は分類の参考値にすぎません。DB マイグレーション、イベントスキーマ互換性、プロファイル切り替え、サードパーティ互換性については必ずエンジニアがレビューしてください。

### 設定ファイルの編集による組織プロファイル切り替えは不可
`tenant-only` と `organization` は異なる依存グラフとデータベーススキーマを持つため、`pangolin.json` を書き換えるだけでは切り替えられません。既存プロジェクトで組織機能を有効化する場合は [フォワードマイグレーションと Inventory 検査](../data/migrations.md) を実施してください。データベース側のプロファイルと一致しない場合、API 起動時に Ready が拒否されます。
