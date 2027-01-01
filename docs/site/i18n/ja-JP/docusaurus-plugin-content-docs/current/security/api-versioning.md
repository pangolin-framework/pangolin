---
title: API バージョニングと OpenAPI（VersionedRouter）
sidebar_label: API バージョンと OpenAPI
description: transport/http.VersionedRouter でバージョン別 API グループを登録し、改版時に RFC 9745 Deprecation・RFC 8594 Sunset ヘッダー付きで新旧バージョンを並存させ、実ルートから直接 OpenAPI 3.1 仕様を配信・書き出しする方法を解説します。
---

> **アーキテクチャ上の位置づけ**：`HTTP 入口 →` **`[ transport/http.VersionedRouter（バージョン接頭辞 + 非推奨ヘッダー + OpenAPI 書き出し）]`** `→ 各バージョンハンドラー / 非バージョン化ヘルスチェック`
>
> **前提のおすすめ**：先に[HTTP リクエストパイプラインと Endpoints](http-and-audit.md)と[リバースプロキシ信頼解決とセキュリティヘッダー](http-hardening.md)をお読みください。

:::tip[New in v0.3.0]
`transport/http.VersionedRouter` は **v0.3.0** で追加された API バージョンルーター兼 OpenAPI 3.1 分割生成機構です。**アプリが実際に登録したルート**を単一の信頼ソース（Single Source of Truth）とします。
:::

## なぜ `VersionedRouter` が必要なのか？

モバイルアプリや外部連携が稼働した後に `/api/books` のレスポンス構造を直接書き換えると既存クライアントが壊れます。`VersionedRouter` は 3 つの標準機能を提供します：
1. **明確なバージョン分離**：各グループに接頭辞（既定 `/api/<name>`、任意 `Prefix` 指定可）を付与し、全レスポンスへ `API-Version` ヘッダーを自動出力します。
2. **プラットフォーム監視系への非干渉**：`HandleUnversioned` で登録した `/livez`・`/readyz`・`/metrics` にはバージョン接頭辞も非推奨ヘッダーも一切付きません。
3. **コード＝OpenAPI の単一ソース**：`OpenAPIDocuments`・`OpenAPIHandler`・`WriteOpenAPIFiles` は実登録ルートと `RouteMeta` から直接バージョン別 OpenAPI 3.1 JSON を生成するため、仕様と実装が乖離しません。

---

## 1. バージョン別ルートの登録（`Group` と `HandleUnversioned`）

新規サービスでは最初のバージョン（例：`v1`）と非バージョン化のヘルスチェックを登録します：

```go title="VersionedRouter を作成し v1 業務ルートとヘルスチェックを登録 ✅"
package main

import (
	"net/http"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildV1Router(listBooksV1, getBookV1, livez, readyz http.Handler) (*transport.VersionedRouter, error) {
	vr := transport.NewVersionedRouter()

	// 1. バージョンに影響されない監視エンドポイントを登録（/api/v1 は付かない）
	vr.HandleUnversioned("GET /livez", livez)
	vr.HandleUnversioned("GET /readyz", readyz)

	// 2. v1 グループを宣言（Prefix 空欄時は "/api/v1"）
	v1, err := vr.Group(transport.APIVersion{Name: "v1"})
	if err != nil {
		return nil, err
	}
	if err := v1.Handle(http.MethodGet, "/books", listBooksV1, transport.RouteMeta{
		Summary:     "書籍一覧を取得",
		OperationID: "listBooksV1",
		Tags:        []string{"books"},
	}); err != nil {
		return nil, err
	}
	if err := v1.Handle(http.MethodGet, "/books/{id}", getBookV1, transport.RouteMeta{
		Summary:     "書籍詳細を取得",
		OperationID: "getBookV1",
		Tags:        []string{"books"},
	}); err != nil {
		return nil, err
	}

	return vr, nil
}
```

---

## 2. 新バージョンの追加と旧バージョンの非推奨化（`Deprecation` / `Sunset` / `Link`）

破壊的変更を伴う `v2` を導入し `v1` を移行期間へ入れる際は、`v2` グループを追加しつつ既存の `v1`（または個別ルートの `RouteMeta`）に非推奨メタデータを付与します：

```go title="非推奨化した v1 と現行 v2 を並存させ標準 RFC ヘッダーを送出 ✅"
package main

import (
	"net/http"
	"time"

	transport "github.com/pangolin-framework/pangolin/transport/http"
)

func buildCoexistingV1AndV2(listV1, listV2 http.Handler) (*transport.VersionedRouter, error) {
	vr := transport.NewVersionedRouter()

	// 既存 v1：非推奨と廃止予定日を指定
	// /api/v1/books への応答に自動付与：
	//   API-Version: v1
	//   Deprecation: @1782864000
	//   Sunset: Wed, 30 Jun 2027 00:00:00 GMT
	//   Link: <https://docs.example.com/migrations/v1-to-v2>; rel="deprecation"
	deprecatedAt := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	sunsetAt := time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC)
	v1, err := vr.Group(transport.APIVersion{
		Name:            "v1",
		Deprecated:      true,
		DeprecatedAt:    &deprecatedAt,
		SunsetAt:        &sunsetAt,
		DeprecationLink: "https://docs.example.com/migrations/v1-to-v2",
	})
	if err != nil {
		return nil, err
	}
	if err := v1.Handle(http.MethodGet, "/books", listV1, transport.RouteMeta{Summary: "List books (v1)"}); err != nil {
		return nil, err
	}

	// 新版 v2：新しい契約を提供
	v2, err := vr.Group(transport.APIVersion{Name: "v2"})
	if err != nil {
		return nil, err
	}
	if err := v2.Handle(http.MethodGet, "/books", listV2, transport.RouteMeta{Summary: "List books (v2)"}); err != nil {
		return nil, err
	}

	return vr, nil
}
```

> **ルート単位の上書き**：`v1` 全体ではなく特定の 1 エンドポイントだけを非推奨にしたい場合は、そのルートの `RouteMeta` に `Deprecated`・`SunsetAt`・`DeprecationLink` を設定します。

---

## 3. 実ルートから OpenAPI 3.1 仕様を配信・書き出しする

### 方法 A：実行時 HTTP 配信（`OpenAPIHandler`）

```go title="バージョン別 OpenAPI 3.1 エンドポイントをマウント ✅"
func mountOpenAPIEndpoint(vr *transport.VersionedRouter) {
	// 実登録バージョンごとに自動配信：
	//   GET /openapi/v1.json（v1 ルートと非推奨フラグのみ）
	//   GET /openapi/v2.json（v2 ルートのみ）
	// 未登録バージョンは 404 を返し、/livez・/readyz は含まれません。
	vr.HandleUnversioned("GET /openapi/", vr.OpenAPIHandler(transport.OpenAPIInfo{
		Title:       "Bookstore API",
		Description: "Bookstore service HTTP API",
	}))
}
```

### 方法 B：ビルド／CI 時に静的 JSON ファイルへ書き出す（`WriteOpenAPIFiles`）

Swagger UI・SDK 生成器・CI の破壊的変更チェックへ渡す場合は、アプリ自身のツール（例：`cmd/openapi` や `--export-openapi`）から `vr.WriteOpenAPIFiles` を呼び出します：

```go title="アプリの VersionedRouter から直接バージョン別 OpenAPI JSON を出力 ✅"
func exportOpenAPIFiles(vr *transport.VersionedRouter, outDir string) ([]string, error) {
	// 実登録バージョンに応じて <outDir>/v1.json（v2 追加後は v2.json も）を書き出し
	return vr.WriteOpenAPIFiles(outDir, transport.OpenAPIInfo{
		Title:       "Bookstore API",
		Description: "Bookstore service HTTP API",
	})
}
```

---

## 4. よくある落とし穴

- **❌ 落とし穴：`/livez` や `/readyz` を `v1.Handle` 配下に登録してしまう**
  ヘルスチェックや `/metrics` はプラットフォーム運用エンドポイントのため、必ず `vr.HandleUnversioned` で登録してください。
- **❌ 落とし穴：手書きの静的 OpenAPI ファイルをルーターと別に保守する**
  実装と仕様がすぐに乖離します。`VersionedRouter` を単一の信頼ソースとして `OpenAPIHandler` または `WriteOpenAPIFiles` から出力してください。`v0.8.0` 以降は登録時に正規化後の OpenAPI パス衝突も自動検知し、`RouteMeta.SuccessStatus`・`Responses`・`OpenAPIPath`・`ExcludeFromOpenAPI` をサポートします。

## 次のステップ

- バージョン固定や安全なアップグレード手順を確認したい場合は **[バージョン選択と安全なアップグレードガイド](../reference/upgrading.md)** へ進みましょう。


---

## 5. 全モード API バージョニング（`Path` / `Query` / `Header`）

`v0.10.0` では既存の `NewVersionedRouter()` を維持しつつ、`NewVersionedRouterWithConfig(VersionRouterConfig)` を追加しました：

- `VersionLocationPath`・`VersionLocationQuery`（既定 `api-version`）・`VersionLocationHeader`（既定 `X-API-Version`）の単一および併用に対応し、同一の保護済み Handler を基底ルートへ二重マウントします。
- 複数指定が競合した場合は `400 AMBIGUOUS_API_VERSION`、未対応バージョンは `400 UNSUPPORTED_API_VERSION` と `API-Supported-Versions` を返します（`Path` 単独は `404` 維持）。
- `UnspecifiedPolicy` で `UnspecifiedReject`・`UnspecifiedAssumeVersion`・`UnspecifiedAssumeLatestActive` を選択できます。
- `Header` 有効時は `Vary: <HeaderName>` を付与し、`OpenAPIDocuments` は `PrimaryLocation` 基準で重複排除します。

---

## 6. DTO OpenAPI 3.1 スキーマの自動コンパイル

`VersionedRouter` に `CommandEndpoint`・`QueryEndpoint`・`TypedQueryEndpoint` を登録する際（または `RouteMeta.{RequestBody,QueryParams,ResponseBody}` を明示指定する際）、`internal/jsonschema.CompileOpenAPIType` がリクエストボディ・クエリ／パスパラメータ・レスポンスのスキーマを自動生成します（`map[string]any`・ルート slice/array・非公開匿名埋め込み構造体の昇格フィールドを許可し、channel・func・非文字列マップキー・再帰循環型は fail-closed で拒否）。詳細は [統一ページング契約・Keyset SQL・型付き Query DTO](../data/paging-and-dto.md) を参照してください。
