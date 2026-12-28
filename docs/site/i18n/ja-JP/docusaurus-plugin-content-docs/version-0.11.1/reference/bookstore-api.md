---
title: Bookstore HTTP API リファレンス
sidebar_label: Bookstore API リファレンス
description: フレームワーク組み込みの Bookstore サンプル API のエンドポイント仕様、JSON フォーマット、Tenant ヘッダールール、および RFC 9457 Problem Details エラーコード処理ガイド。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **適用範囲のご注意**: 本ページに記載しているのはフレームワークソースコード組み込みの **`examples/bookstore`** API です（作成時 **201** を返し `version` フィールドを含みます）。CLI 生成の独立プロジェクト（作成・読み取りとも **200** を返し `id`/`title` のみ）をお使いの場合は、**[pangolin CLI リファレンス](cli.md)** および **[CLI で独自の Bookstore を構築する](../tutorials/generated-bookstore.md)** をご参照ください。

`/readyz` ヘルスチェックを除くすべてのエンドポイントでは、有効な認証ヘッダー `Authorization: Bearer <access_token>` の指定が必須です（取得手順は [Bookstore チュートリアル](../tutorials/bookstore.md) を参照）。

---

## 1. エンドポイント一覧

| メソッドとパス | 成功ステータスコード | 説明 |
|---|---|---|
| `GET /readyz` | `204 No Content` | API とデータベースの準備状態を確認。未準備または依存障害時は `503` |
| `POST /books` | `201 Created` | 書籍を作成。**データベースの Commit（Outbox 含む）確定後にのみ応答を返却** |
| `GET /books/{id}` | `200 OK` | 現在の信頼された Tenant 内の単一書籍を取得 |

---

## 2. リクエストおよびレスポンス形式

### `POST /books` リクエストボディ
- 上限 **1 MiB**。未知のフィールドや連結された複数 JSON ドキュメントは厳格に拒否します。
- `id` はクライアント側で事前生成できます（突合に便利）。`title` は空白不可、最大 **200 bytes** です。

```json
{"id": "client-generated-id", "title": "My first panGOlin book"}
```

### `POST /books`（201）および `GET /books/{id}`（200）成功レスポンス

```json
{"id": "client-generated-id", "title": "My first panGOlin book", "version": 1}
```

### クイック呼び出し例

ローカルデモ用トークンを取得した後（詳細は [Bookstore チュートリアル](../tutorials/bookstore.md) を参照）、ターミナルから直接呼び出せます。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# API ヘルスステータスを確認（期待値 HTTP 204）
(Invoke-WebRequest http://127.0.0.1:18181/readyz).StatusCode

# 書籍の作成と取得（事前に $headers = @{ Authorization = "Bearer <access_token>" } を設定）
Invoke-RestMethod -Method Post -Uri http://127.0.0.1:18181/books `
  -Headers $headers -ContentType application/json `
  -Body '{"id":"book-1","title":"My first panGOlin book"}'
Invoke-RestMethod -Uri http://127.0.0.1:18181/books/book-1 -Headers $headers
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# API ヘルスステータスを確認（期待値 HTTP 204）
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:18181/readyz

# 書籍の作成と取得（事前に TOKEN='<access_token>' を設定）
curl -fsS -X POST http://127.0.0.1:18181/books \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"id":"book-1","title":"My first panGOlin book"}'
echo
curl -fsS http://127.0.0.1:18181/books/book-1 \
  -H "Authorization: Bearer $TOKEN"
echo
```

</TabItem>
</Tabs>

---

## 3. Tenant と Scope 候補ヘッダールール

| Header | ルールとセキュリティ挙動 |
|---|---|
| `X-Tenant-ID` | 任意の候補 Tenant。省略時は JWT の `tenant_id` が使われます。検証済み ID と一致しない場合は即座に **`403`** を返します。 |
| `X-Scope-Kind` | デフォルトの Bookstore は `tenant` のみ受け付けます。その他の Kind を渡すと **`400 SCOPE_KIND_UNSUPPORTED`** を返します（暗黙に `tenant` へフォールバックしません）。 |
| `X-Scope-ID` | 信頼された Tenant ID と一致する必要があります。一致しない場合は拒否されます。 |

---

## 4. エラーレスポンス形式（Problem Details）とクライアント処理指針

すべてのエラーレスポンスは `Content-Type: application/problem+json` を使用し、内部の SQL やスタックトレース詳細を自動的にマスクします。

```json
{
  "type": "about:blank",
  "title": "Unauthorized",
  "status": 401,
  "detail": "Unauthorized",
  "instance": "/books",
  "traceId": "",
  "code": "UNAUTHENTICATED"
}
```

| HTTP ステータス | エラーコード（`code`） | 原因と推奨クライアント対処法 |
|---|---|---|
| `400` | `MALFORMED_REQUEST` | JSON 構文エラー、1 MiB 上限超過、または未知フィールドが含まれている -> リクエストボディを修正 |
| `400` | `SCOPE_KIND_UNSUPPORTED` | デフォルト Bookstore で未有効の Scope Kind が指定された -> `tenant` を使用するか組織プロファイルへ切り替え |
| `401` | `UNAUTHENTICATED` | トークン欠落、署名検証失敗、または 5 分の有効期限切れ -> IdP で再ログインし新しいトークンを取得 |
| `403` | `PERMISSION_DENIED` | クロステナントアクセスの試み、または必要な Permission 不足 -> `X-Tenant-ID` と現在のログイン ID を確認 |
| `404` | `NOT_FOUND` | 該当書籍が存在しない（または別テナントに所属） -> `id` と現在の Tenant を確認 |
| `409` | `CONFLICT` | 同一 `id` の重複作成または楽観的ロックバージョン競合 -> 既存データを確認するか新しい `id` を使用 |
| `422` | `VALIDATION_FAILED` | 書籍タイトルが空、または 200 bytes 超過 -> ドメイン入力項目を修正 |
| `503` | `DEPENDENCY_UNAVAILABLE` | アプリ未準備または依存データベースが一時的に到達不能 -> バックオフ付きでリトライ |
| `503` | `UOW_COMMIT_UNKNOWN` | **コミット結果不明**（レスポンスに `outcome: "unknown"` と `operationId` を付与） -> **新しい ID に変えて直接再送してはいけません！** 送信前に保存した書籍 `id` で照会・突合してください（注意：1 回照会して見つからなくても元操作が未コミットとは断定できません。また `operationId` 自体は照会権限を付与しません） |

未分類の内部エラーは一律 `500`／`INTERNAL` を返します。
