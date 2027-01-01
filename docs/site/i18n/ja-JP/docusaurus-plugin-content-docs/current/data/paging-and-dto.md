---
title: 統一ページング契約・Keyset SQL・型付き Query DTO
sidebar_label: ページングと Query DTO
description: 純標準ライブラリの application/paging、persistence/database の Keyset プリミティブ、transport/http の TypedQueryEndpoint を用いて、上限付き Offset/Keyset Cursor・ゼロリフレクション DTO マッピング・OpenAPI 3.1 スキーマ自動生成を実装します。
---

# 統一ページング契約・Keyset SQL・型付き Query DTO

:::tip[New in v0.12.0]
本ページは統一ページング契約 `application/paging`、`persistence/database` Keyset SQL プリミティブ、`transport/http` `TypedQueryEndpoint`、および OpenAPI 3.1 DTO スキーマ自動生成（ADR29）を紹介します。
:::

panGOlin Framework は責務分離された 3 パッケージによってページングと DTO の利便性を提供します（ADR29）。なお、意図的な非目標として **リフレクション AutoMapper および汎用 `CrudAppService` は導入しません**。

## 1. 純標準ライブラリページング契約（`application/paging`）

`github.com/pangolin-framework/pangolin/application/paging` は Go 標準ライブラリのみに依存します（`PAGING_CONTRACT_PURITY` により内部パッケージ・外部依存・`database/sql`・`database/sql/driver`・`net/http` を禁止）：

- **上限付き Offset と Keyset Cursor の排他制御**：`Config.Normalize` が `PageRequest` を `NormalizedRequest`（`DefaultLimit`・`MaxLimit`・`DefaultMaxOffset = 10000`）へ正規化します。`Offset > 0` と `Cursor` の同時指定は fail-closed で `paging.ErrModeConflict` を返します。
- **スコープ／フィルタ束縛 Cursor**：`paging.NewBinding().Add(...).Digest()` でテナント・Scope・フィルタ条件を束縛し、`EncodeCursor`／`DecodeCursor`（任意の HMAC 署名・定数時間比較）でクロステナント／クロスフィルタ再生を `paging.ErrCursorMismatch` で拒否します。旧形式の署名なし base64url JSON（`modules/apikey` v0.8.2 等）は `EncodeRawJSONCursor`／`DecodeRawJSONCursor` で互換維持します。
- **許可リストソート**：`ParseSortExpr` は `AllowedSorts` 内のフィールドのみ許可し重複キーを拒否します。
- **ジェネリックページ＆ゼロリフレクション変換**：`BuildPage`／`SlicePage` で `PageResult[T]`（`Items`・`Total`・`Limit`・`Offset`・`NextCursor`・`HasMore`）を構築し、`MapSlice`／`MapSliceErr`／`MapPage`／`MapPageErr` で DTO へ明示変換します。

## 2. DB プリミティブと依存方向（`persistence/database`）

`persistence/database` は **`application` や `application/paging` を逆 import してはなりません**（`PERSISTENCE_NO_APPLICATION_IMPORT`）。変換は Repository／Store アダプタ側で明示的に行います。

- `DefaultMaxOffset = 10000` と `QuerySpec.MaxOffset` が深い Offset を制限します。
- `WhereBuilder.KeysetAfter(bounds...)` と `EntitySelect.After(bounds...)` は PostgreSQL / MySQL / SQLite で方言中立な辞書順 disjunction を生成し、`time.Time` を `TimestampParam` で自動変換します。
- `QuerySpec.KeysetAfter` は `Offset > 0` と排他で、先頭 `OrderBy` 接頭辞および `AllowedSorts` と一致する必要があります。

## 3. Transport 解析・型付き Query DTO・OpenAPI 3.1（`transport/http`）

- `ParsePageRequestRaw`／`ParsePageRequest` が `limit`・`offset`・`cursor`・`sort` を厳密に解析し、`WriteError` が `paging.Err*` を HTTP `400` 問題コードへ変換します。
- `DecodeQuery[Req]` が `query`／`path` タグ（埋め込み `paging.PageRequest` 対応）を厳密にデコードし、未知クエリ拒否・スライス上限・`Validate() error` 自動実行（HTTP `422`）を行います。
- `TypedQueryEndpoint[Req, Res]` は読み取り専用 UOW 内で動作し、`WithQueryDecodeOptions`・`WithResourcePolicy` に対応します（`tools/archguard` の `AUTHZ_ENDPOINT_REQUIRES_POLICY` 対象）。
- `VersionedRouter` は `CommandEndpoint`・`QueryEndpoint`・`TypedQueryEndpoint` および明示的 `RouteMeta.{RequestBody,QueryParams,ResponseBody}` から `internal/jsonschema.CompileOpenAPIType` を通じて OpenAPI 3.1 スキーマを自動生成します（`map[string]any`・ルート slice/array・非公開匿名埋め込み構造体の昇格フィールドを許可し、channel・func・非文字列マップキー・再帰循環型は fail-closed で拒否）。

### 最小例

実行可能な完全サンプルは `examples/basics/paging-dto/main.go`（`go -C examples/basics run ./paging-dto`）にあります。

```go
package example

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/application/paging"
	"github.com/pangolin-framework/pangolin/persistence/database"
)

type bookCursor struct {
	CreatedAt time.Time `json:"t"`
	ID        string    `json:"i"`
}

func buildNextPageQuery(ctx context.Context, meta *database.EntityMeta[struct{}], after bookCursor) (string, []any, error) {
	return meta.Select("id", "title", "created_at").
		OrderBy("created_at", true).
		OrderBy("id", false).
		After(
			database.KeysetBound{Field: "created_at", Desc: true, Value: after.CreatedAt},
			database.KeysetBound{Field: "id", Desc: false, Value: after.ID},
		).
		Page(21, 0).
		Build(ctx, database.PostgresDialect)
}

func mapBooksPage[D any, R any](page paging.PageResult[D], fn func(D) R) paging.PageResult[R] {
	return paging.MapPage(page, fn)
}
```

## 4. 組み込みモジュールと `--preset crud` 統合

- `modules/apikey` と `modules/organization` は既存公開 API および `apikey` v0.8.2 cursor 形式を維持したまま `application/paging` と `WhereBuilder.KeysetAfter` を再利用します。
- 以下の 5 モジュールは任意の `Paged*Store` インターフェース（既存 Store 互換＆レガシーフォールバック付き）で SQL ページング・Memory／Cached ラッパー・HTTP `?cursor=` に対応します：
  - `modules/identity`（`AccountPageStore`・`ListAccountsPage`）
  - `modules/filemanagement`（`PagedStore`・`ListVisibleChildrenPage`・`ListTrashPage`）
  - `modules/objectversioning`（`PagedStore`・`ListPage`／`ListVersionsPage`）
  - `security/policy`（`PagedGrantStore`・`ListRolesPage`・`ListRoleAssignmentsPage`）
  - `platform/features`（`PagedEditionStore`・`ListEditionsPage`、`IN` クエリによる `edition_features` 一括取得）
- `pangolin module add <name> --preset crud --depends persistence,authorization` は `List<Entity>Query`、`EntityMeta` keyset `ListPage`（`MaxLimit: 101`）、`paging.MapPage`、`GET /<name>`（`TypedQueryEndpoint`）、ページング／リプレイ検証テストを一括生成します。

`DecodeQuery` と `ParsePageRequestRaw` は、未知のパラメーターを許可していても、不正なパーセントエスケープや未エスケープのセミコロンを含むクエリ全体を HTTP 400 で拒否します。OpenAPI 3.1 では `[]byte` を `contentEncoding: base64` の文字列、`[N]byte` を固定長配列として表します。再帰するポインター、スライス、マップはスキーマのコンパイル時に拒否します。バージョン付きルートはハンドラーを公開する前にスキーマを検証するため、修正後に同じパスで再登録できます。
組み込みの一覧は不正なクエリとページング用スカラーの重複を拒否します。ファイルの子要素のカーソルは最大 4096 バイトです。`NextCursor` をそのまま返してください。`SlicePage` は上限が大きい場合も残件数で範囲を制限します。OpenAPI では nil のバイトスライスを `null`、空のスライスを空文字列、`json:",string"` 付きの数値と真偽値を文字列として扱います。

## 次のステップ

- 複雑なフィルタ条件やクエリビルダーと組み合わせる：**[データフィルタリングとクエリ](data-filtering-and-queries.md)**。
- ページング DTO を含む CRUD 垂直スライスを CLI で生成する：**[モジュール追加：`pangolin module add`](../reference/cli-module.md)**。
