---
title: アーキテクチャガードレール（archguard）と AI アンチパターン対策
sidebar_label: ArchGuard とアンチパターン
description: 依存関係ゼロの go/ast ツール tools/archguard によるレイヤー境界・UOW・SoftDelete フィルタの自動検証と、典型的なアンチパターンおよび生成プロジェクト同梱 AGENTS.md の概要。
---

:::tip[New in v0.2.0]
このページは **v0.2.0** で追加された新機能です（`v0.1.0` には含まれません）。
:::

チームの拡大や AI コーディングエージェントの積極的な活用が進む中、ドキュメント上の規約だけではアーキテクチャのドリフトを防ぎきれません。`v0.2.0` では 3 層のエンジニアリングガードレールを提供しています。

1. **自動静的テストガードレール（`tools/archguard`）**
2. **起動時／実行時のアクショナブルなエラーメッセージ**（原因と修正方法を明示しつつ、HTTP 境界では内部詳細を一切漏洩しない）
3. **CLI プロジェクトテンプレートに標準同梱される `AGENTS.md`**（`pangolin new` がプロジェクトレベルの AI エージェント規約を自動生成）

## 1. テストスイートに `tools/archguard` を組み込む

`tools/archguard` は Go 標準の `go/ast` のみで動作し（外部依存ゼロ）、プロジェクトの `archguard_test.go` に追加して `go test ./...` の中で自動検証できます。

```go
package app_test

import (
	"testing"

	"github.com/pangolin-framework/pangolin/tools/archguard"
)

func TestArchitectureGuardrails(t *testing.T) {
	violations, err := archguard.Check(archguard.Config{
		RootDir:                    ".",
		ModulePath:                 "example.com/myshop",
		SoftDeleteTables:           []string{"books", "orders"},
		DefinedPermissions:         []string{"books.read", "books.write"}, // v0.3.0：policyRegistry.Codes() を渡せる
		EnforceModuleContracts:     true,                                   // v0.5.0
		EnforceClockDiscipline:     true,                                   // v0.7.1：本番コードのクロック迂回を遮断
		EnforceTestClockDiscipline: true,                                   // v0.7.1：テスト内 time.Sleep を遮断
	})
	if err != nil {
		t.Fatalf("archguard failed: %v", err)
	}
	for _, v := range violations {
		t.Error(v.String())
	}
}
```

### 組み込みルール一覧

| ルールコード | 検査内容 | 明示的エスケープハッチ（理由の記載が必須） |
|---|---|---|
| `LAYER_DOMAIN_PURITY` | `domain/` が `database/sql`、`net/http`、DB ドライバ、または `persistence/`、`transport/` を import することを禁止 | なし（純粋性を強制） |
| `LAYER_APPLICATION_BOUNDARY` | `application/` が具体的な DB ドライバや `transport/http` を import することを禁止 | なし |
| `PAGING_CONTRACT_PURITY` | `application/paging` を Go 標準ライブラリのみに制限（内部パッケージ・外部依存・`database/sql`・`database/sql/driver`・`net/http` を禁止） | なし |
| `PERSISTENCE_NO_APPLICATION_IMPORT` | `persistence/*` から `application` または `application/paging` への逆 import を禁止 | なし |
| `LAYER_NO_EXAMPLES_IMPORT` | production パッケージが `examples/` を逆 import することを禁止 | なし |
| `UOW_NO_RAW_DB_OPEN` / `UOW_NO_BYPASS` | 業務パッケージが `sql.Open`、`pgxpool.New`、`pgx.Connect*`、`.Begin()`、`.BeginTx()`、`.Conn()`、`.Acquire()`、`.Pool()` や生 `QueryRowContext` を直接呼び出すことを禁止（`v0.8.0` で拡充） | `//archguard:allow-raw-sql reason=...` |
| `DATAFILTER_SOFT_DELETE_ESCAPE` | `SoftDeleteTables` に対する Raw SQL `SELECT`/`UPDATE` で `WHERE`/`ON` 句内の `deleted_at` 条件漏れを検査（SQL コメント除去・`SELECT deleted_at` 偽装対策に加え、`v0.8.0` で `WHERE ... OR` 恒真式および未フィルタ `UNION` 分岐の検知を強化） | `//archguard:allow-soft-delete-escape reason=...` |
| `SEED_NO_DIALECT_SQL` | Seed ファイル内での方言固有 SQL（`$1` + `ON CONFLICT`、`INSERT IGNORE`、`INSERT OR IGNORE` 等）の直書きを禁止 | `//archguard:allow-dialect-sql reason=...` |
| `PERMISSION_UNDEFINED` | （`v0.3.0` 新規）`Config.DefinedPermissions`（例：`policyRegistry.Codes()`）指定時、`policy.Require` や `.Authorize` 内の未定義権限コードを検出 | `//archguard:allow-dynamic-permission reason=...` |
| `I18N_KEY_MISSING` | （`v0.4.0` 新規）`Config.DefinedI18nKeys` 指定時、未定義の翻訳キーを静的検出 | `//archguard:allow-dynamic-i18n reason=...` |
| `MODULE_BRIDGE_ISOLATION` | （`v0.5.0` 新規）オプションモジュール（`objecttags`・`objectversioning`）が独立ブリッジ以外で他オプションモジュールと直接結合することを禁止 | なし |
| `MODULE_CONTRACT_MISSING` | （`v0.5.0` 新規、`EnforceModuleContracts: true`）`modules/<name>/` 配下に Go コードがあるのに `ModuleMetadata() module.Metadata` を実装する型が無い場合を検出 | なし |
| `MODULE_UNREGISTERED` | （`v0.5.0` 新規、`EnforceModuleContracts: true`）`ModuleMetadata()` を定義したのに `module.Of[...]` で登録されず、モジュール外でルートモジュール（`StartRoot` や `ForRoot` の `[]any` 内の `&m.Module{}`）としても組み立てられていないモジュールを検出 | `//archguard:allow-unregistered-module reason=...`（意図的なオプション／条件付きモジュールのみ） |
| `MODULE_PRIVATE_IMPORT` | （`v0.5.0` 新規、`EnforceModuleContracts: true`）他モジュールの非公開サブパッケージ（`contracts` 以外）への import、および外部からの `infrastructure/`・`database/` 直接 import を禁止 | なし |
| `MODULE_PRIVATE_PORT_EXPORT` | （`v0.5.0` 新規、`EnforceModuleContracts: true`）`infrastructure/`・`database/`・`internal/` 由来のアダプタ型や `*Repository`／`*DAO` 永続化ポートの `Export(...)` を禁止。`contracts/` の公開インターフェース（例：`contracts.ObjectStore`）は対象外 | なし |
| `CLOCK_NO_DIRECT_WALL_CLOCK` | （`v0.7.1` 新規、`EnforceClockDiscipline: true`）本番コードでの直接 `time.Now`・`time.Since`・`time.Until` 呼び出しを禁止（import 別名や関数値代入も含む） | `//archguard:allow-wall-clock reason=...` |
| `CLOCK_NO_DIRECT_SLEEP_OR_TIMER` | （`v0.7.1` 新規、`EnforceClockDiscipline: true`）本番コードでの直接 `time.Sleep`・`time.After`・`time.AfterFunc`・`time.NewTimer`・`time.NewTicker`・`time.Tick` を禁止 | `//archguard:allow-wall-clock reason=...` |
| `CLOCK_NO_INLINE_SYSTEM_CLOCK` | （`v0.7.1` 新規、`EnforceClockDiscipline: true`）業務ロジック内でのインライン `clock.System()` やリテラル `nil` を渡す `clock.Effective(nil)`／`clock.EffectiveTimer(nil)`／`clock.Func(nil)` を禁止（`cmd/`・`bootstrap/`・`kernel/clock` 自身は除外） | `//archguard:allow-wall-clock reason=...` |
| `CLOCK_NO_SQL_WALL_CLOCK` | （`v0.7.1` 新規、`EnforceClockDiscipline: true`）Go 内 SQL DML 文字列中の `NOW()`・`CURRENT_TIMESTAMP`・`DATETIME('now')`・`UNIXEPOCH()` を検出（DDL `DEFAULT` 句は除外） | `//archguard:allow-sql-wall-clock reason=...` |
| `TEST_NO_WALL_CLOCK_WAIT` | （`v0.7.1` 新規、`EnforceTestClockDiscipline: true`）テストファイル（`*_test.go`）内の未注釈 `time.Sleep`／`time.After` を禁止し、`*clock.Fake` またはチャネル同期を強制 | `//archguard:allow-test-wait reason=...`（実 OS タイムアウトや実ブローカー I/O 待機のみ） |
| `AI_MODULE_ISOLATION` | （`v0.9.0` 新規）`modules/ai`・`modules/aitools`・`modules/aiagent`・`modules/aiworkspace`・`modules/mcp`・`transport/http` 間の単方向分離を強制し、SDK やコアトランスポートの逆結合を防止 | なし |
| `MAIL_MODULE_ISOLATION` | （`v0.12.0` 新規）コア層からの `modules/mail*` 参照禁止、`github.com/wneessen/go-mail` の `platform/mail/gomail` への隔離、`modules/mail` と `modules/mailtemplate` の非結合、`*/http` 以外からの `transport/http` 参照禁止を強制 | なし |

:::tip[New in v0.7.1]
`pangolin new` で生成されるプロジェクトには、`v0.7.1` より `EnforceModuleContracts: true`・`EnforceClockDiscipline: true`・`EnforceTestClockDiscipline: true` が有効化された `archguard_test.go` と、クロック注入規約入りの `AGENTS.md`・`.github/copilot-instructions.md` が標準同梱されます。詳細は [クロックと決定論的時間制御](../fundamentals/clock.md) を参照してください。
:::

## 2. よくあるアンチパターン早見表

- **アンチパターン #0 — panGOlin を単なる Go ライブラリ集として扱い、モジュール契約を実装せずフォルダ分割する**: 新規ドメインを `internal/` に追加したり `main.go` で手動 `NewRepo`/`NewService` 組み立てをしてはいけません。必ず `pangolin module add <name> --preset service`（または `modules/<name>/module.go`）で `ModuleMetadata()`・`DependsOn()`・`Configure()` を実装して `modules/registry.go` に登録し、Repository は `Export` しないでください。
- **UOW を迂回して Pool／トランザクションを直接操作する**: `UnitOfWorkManager.Within` + `database.Current(ctx)` を使用してください。
- **DTO の `tenant_id` をそのまま Owner として扱う**: `database.CurrentOwner(ctx)` または `database.ResolveOwner(ctx, hint)` を使用してください。
- **`datafilter.Disable` で Tenant/Scope 分離を無効化しようとする**: Tenant/Scope はセキュリティ境界であり無効化できません。クロステナント処理には独立した制御付き認可と `ScopeBinder` を使用してください。
- **楽観ロックに `expectedVersion == 0` を渡す**: `domain.Versioned`（`1` から開始）と `EntityMeta[T].BuildOptimisticUpdate` を使用してください。
- **Raw SQL で論理削除条件を書き忘れる**: `database.EntityMeta[T]` または `persistence/bob.ContextualSoftDeleteMod` の利用を優先してください。
- **業務コードや SQL に `time.Now()`・`time.Sleep()`・`NOW()` を直書きする**: コンストラクタで `clock.Clock`／`clock.TimerClock` を注入し（[クロックと決定論的時間制御](../fundamentals/clock.md)）、テストでは `*clock.Fake`（推奨 `clock.NewSentinelFake()`）と `Advance(...)` を使用してください。

:::tip[New in v0.9.0]
開発中は非ブロッキングの静的ミドルウェア順序チェック `pangolin middleware-check -dir .`（または `tools/archguard.CheckMiddlewareOrder`）を実行できます。`archguard.Check` の `Violation` とは完全に分離されており、順序警告のみなら終了コード `0` を返し、コードの自動書き換えや起動時・リクエスト時の実行は行いません。初期ルールは `MW_ORDER_RATELIMIT_BEFORE_CLIENT` と `MW_ORDER_FEATURE_BEFORE_PROPAGATION` で、解析不能または型情報不足のパッケージは誤検知を避け `Unanalyzed` に記録されます。詳細は [HTTP ミドルウェアと DI バインディング](../security/http-middleware.md) を参照してください。
:::


---

## 3. AI 鉄籠モードと外部ゲート（`EnforceAppArchitecture` & `pangolin check`）

`v0.10.0` では、外部 CLI **`pangolin check [--json]`**（`pangolin doctor`・`.githooks/pre-commit` 連携）で強制するアプリ級ルールを追加しました：

- `APP_NO_SHADOW_PACKAGES`：`cmd/*`・`foundation`・`internal/app`・`internal/devidp`・`contracts`・`modules/*` 以外のシャドーパッケージを禁止（サンプルは `modules/books/` へ移行済み）。
- `APP_ENTRYPOINT_INTEGRITY`：`cmd/` での DB 直接利用を禁止し、`app.Run` / `runtime.StartRoot` 呼び出しを強制。
- `HTTP_NO_UNBOUNDED_MUX_OR_SERVE`：業務コードでの `http.ListenAndServe*` / `http.Handle*` 等を禁止。
- `GOMOD_NO_COMPETING_STACK`：競合 ORM／ルーター／設定ライブラリの無断追加を防止。
- `DIRECTIVE_BUDGET_LOCK`：既定で未承認の `//archguard:allow-*` 予算は `0`。
- `AUTHZ_NO_RBAC_BYPASS` / `AUTHZ_ENDPOINT_REQUIRES_POLICY`：`IsAdmin`・ロール文字列比較を禁止し、全 `transport/*Endpoint`（`CommandEndpoint`・`QueryEndpoint`・`TypedQueryEndpoint`・HTML・SSE・ストリーム端点を含む）への `WithPermission` / `WithPublicEntry` / `WithEntry` 明示を強制。
- `CheckArchguardTestIntegrity`：`archguard_test.go` の削除・`//go:build ignore`・`t.Skip*`・フラグ無効化を `ARCHGUARD_TAMPERED` として検知。

:::tip[非ブロック認可設計アドバイザリ（`CheckAuthzDesign`）]
`pangolin check` および `pangolin doctor` は非ブロックの `archguard.CheckAuthzDesign` も実行します。`modules/*` 内の `policy` に委譲しない独自 `ScopeProvider.Authorize`、`hierarchy.ProviderConfig.AuthorizeFunc`、`external.ProviderConfig.CustomAuthorizeEscapeHatch` を検知すると `[ADVISORY][AUTHZ_CUSTOM_SCOPE_AUTHORIZE_ADVISORY]`（JSON では `"advisories"`）を出力しますが、**既定の終了コードは `0`** で `DIRECTIVE_BUDGET_LOCK` は消費しません。厳格にブロックしたい場合は `pangolin.json` で `"strictAuthzDesign": true` を指定してください。
:::
