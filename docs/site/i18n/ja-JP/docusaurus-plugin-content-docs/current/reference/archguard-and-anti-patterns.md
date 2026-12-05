---
title: アーキテクチャガードレール（archguard）と AI アンチパターン対策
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
		RootDir:            ".",
		ModulePath:         "example.com/myshop",
		SoftDeleteTables:   []string{"books", "orders"},
		DefinedPermissions: []string{"books.read", "books.write"}, // v0.3.0：policyRegistry.Codes() を渡せる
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
| `LAYER_NO_EXAMPLES_IMPORT` | production パッケージが `examples/` を逆 import することを禁止 | なし |
| `UOW_NO_RAW_DB_OPEN` / `UOW_NO_BYPASS` | 業務パッケージが `sql.Open`、`pgxpool.New`、`.BeginTx()`、`.Pool()` を直接呼び出すことを禁止 | `//archguard:allow-raw-sql reason=...` |
| `DATAFILTER_SOFT_DELETE_ESCAPE` | `SoftDeleteTables` に対する Raw SQL `SELECT`/`UPDATE` で `WHERE`/`ON` 句内の `deleted_at` 条件漏れを検査（SQL コメント除去および `SELECT deleted_at` 偽装対策済み） | `//archguard:allow-soft-delete-escape reason=...` |
| `SEED_NO_DIALECT_SQL` | Seed ファイル内での方言固有 SQL（`$1` + `ON CONFLICT`、`INSERT IGNORE`、`INSERT OR IGNORE` 等）の直書きを禁止 | `//archguard:allow-dialect-sql reason=...` |
| `PERMISSION_UNDEFINED` | （`v0.3.0` 新規）`Config.DefinedPermissions`（例：`policyRegistry.Codes()`）指定時、`policy.Require` や `.Authorize` 内の未定義権限コードを検出 | `//archguard:allow-dynamic-permission reason=...` |
| `I18N_KEY_MISSING` | （`v0.4.0` 新規）`Config.DefinedI18nKeys` 指定時、未定義の翻訳キーを静的検出 | `//archguard:allow-dynamic-i18n reason=...` |
| `MODULE_BRIDGE_ISOLATION` | （`v0.5.0` 新規）オプションモジュール（`objecttags`・`objectversioning`）が独立ブリッジ以外で他オプションモジュールと直接結合することを禁止 | なし |
| `MODULE_CONTRACT_MISSING` | （`v0.5.0` 新規、`EnforceModuleContracts: true`）`modules/<name>/` 配下に Go コードがあるのに `ModuleMetadata() module.Metadata` を実装する型が無い場合を検出 | なし |
| `MODULE_UNREGISTERED` | （`v0.5.0` 新規、`EnforceModuleContracts: true`）`ModuleMetadata()` を定義したのに `module.Of[...]` で登録されず、モジュール外でルートモジュール（`StartRoot` や `ForRoot` の `[]any` 内の `&m.Module{}`）としても組み立てられていないモジュールを検出 | `//archguard:allow-unregistered-module reason=...`（意図的なオプション／条件付きモジュールのみ） |
| `MODULE_PRIVATE_IMPORT` | （`v0.5.0` 新規、`EnforceModuleContracts: true`）他モジュールの非公開サブパッケージ（`contracts` 以外）への import、および外部からの `infrastructure/`・`database/` 直接 import を禁止 | なし |
| `MODULE_PRIVATE_PORT_EXPORT` | （`v0.5.0` 新規、`EnforceModuleContracts: true`）`infrastructure/`・`database/`・`internal/` 由来のアダプタ型や `*Repository`／`*DAO` 永続化ポートの `Export(...)` を禁止。`contracts/` の公開インターフェース（例：`contracts.ObjectStore`）は対象外 | なし |

:::tip[New in v0.5.0]
`pangolin new` で生成されるプロジェクトには、`EnforceModuleContracts: true` を有効にした `archguard_test.go`、第 0 条モジュール契約対照入りの `AGENTS.md`、および `.github/copilot-instructions.md` が標準同梱され、`go test ./...` で従来の Go 流フォルダ分割を機械的に遮断します。
:::

## 2. よくあるアンチパターン早見表

- **アンチパターン #0 — panGOlin を単なる Go ライブラリ集として扱い、モジュール契約を実装せずフォルダ分割する**: 新規ドメインを `internal/` に追加したり `main.go` で手動 `NewRepo`/`NewService` 組み立てをしてはいけません。必ず `pangolin module add <name> --preset service`（または `modules/<name>/module.go`）で `ModuleMetadata()`・`DependsOn()`・`Configure()` を実装して `modules/registry.go` に登録し、Repository は `Export` しないでください。
- **UOW を迂回して Pool／トランザクションを直接操作する**: `UnitOfWorkManager.Within` + `database.Current(ctx)` を使用してください。
- **DTO の `tenant_id` をそのまま Owner として扱う**: `database.CurrentOwner(ctx)` または `database.ResolveOwner(ctx, hint)` を使用してください。
- **`datafilter.Disable` で Tenant/Scope 分離を無効化しようとする**: Tenant/Scope はセキュリティ境界であり無効化できません。クロステナント処理には独立した制御付き認可と `ScopeBinder` を使用してください。
- **楽観ロックに `expectedVersion == 0` を渡す**: `domain.Versioned`（`1` から開始）と `EntityMeta[T].BuildOptimisticUpdate` を使用してください。
- **Raw SQL で論理削除条件を書き忘れる**: `database.EntityMeta[T]` または `persistence/bob.ContextualSoftDeleteMod` の利用を優先してください。
