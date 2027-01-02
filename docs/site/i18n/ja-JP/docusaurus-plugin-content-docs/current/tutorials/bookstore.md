---
title: "Bookstore: 認証とデータベースを備えた API の構築"
sidebar_label: Bookstore チュートリアル
description: 完全な Bookstore API と独立したイベント Worker を起動し、JWT 認証・PostgreSQL トランザクションコミット・クロステナント 403 拒否・非同期イベント投影を実際に検証するとともに、サンプルソースの読み方を学びます。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **アーキテクチャ上の現在地**：**`[ エンドツーエンド実践：HTTP API + JWT IdP + PostgreSQL (UOW/RLS/Outbox) + NATS JetStream + 独立 Worker ]`**
>
> **2 種類の Bookstore の違い**：このページで扱うのは**フレームワークリポジトリ同梱の 2 プロセス構成サンプル（`examples/bookstore`）**であり、書籍作成時には **HTTP 201** と `version` フィールド付き JSON が返ります。CLI で独自の独立プロジェクト雛形を生成したい場合（作成／取得ともに HTTP 200、`id`/`title` のみ）は **[CLI で自分の Bookstore を作る](generated-bookstore.md)** を参照してください。

:::info[新規プロジェクトおよび AI エージェント向けの現代リファレンス案内]
`examples/bookstore` には M1 回帰テスト用の薄片 `Replicator`（`r.Pool.Begin`）と旧式 `[]module.Module` bootstrap が残されています。新規開発ではこれらをコピーせず、**[CLI で自分の Bookstore を作る](generated-bookstore.md)**、[書店の会計](../domain/checkout.mdx)、および Docker 不要の `go run ./outbox-inbox`（`examples/basics/outbox-inbox`）を参照してください。
:::

このチュートリアルを終えると、マルチテナント対応の panGOlin システムが実際に連動して動作する様子を確認できます：

```text
[ターミナル 3：あなたの操作端末（PowerShell / Bash）]
   ├─ 1. ローカルデモ IdP (18180) にログインし alice@tenant-a の RS256 JWT を取得
   ├─ 2. Token 付きで Bookstore API (18181) を呼び出して書籍を作成
   │       └─▶ [ターミナル 1：API（DB ロール pangolin_app、RLS 保護下）]
   │             同一トランザクションで books 表 + Outbox イベント書込 ──Commit─▶ HTTP 201 応答
   ├─ 3. X-Tenant-ID: tenant-b を偽装してクロステナント読み取りを試行 ──▶ 即座に拒否され HTTP 403！
   └─ 4. [ターミナル 2：バックグラウンド Worker（DB ロール pangolin_worker）]
           Outbox を自動取得 ──▶ NATS (14322) へ送信 ──▶ バックグラウンド参照プロジェクションを更新！
```

---

## 事前準備

- [最初のアプリケーション](../getting-started/quickstart.mdx) を完了し、`v0.11.1` リポジトリを取得済みであること（`git clone --branch v0.11.1 https://github.com/pangolin-framework/pangolin.git`）。
- **Docker Desktop**（または利用可能な Docker Linux Engine）と Docker Compose。
- **ターミナル環境**：Windows では **PowerShell**（PowerShell 7 `pwsh` 推奨）、Linux / macOS では **Bash** と `curl`（下のタブは 1 度選択するとサイト全体で同期されます）。
- ローカルの以下 4 つの loopback ポートが他プロセスに使用されていないこと：`15542`（PostgreSQL）、`14322`（NATS）、`18180`（デモ IdP）、`18181`（Bookstore API）。

> **環境変数の有効範囲について**：環境変数は**現在のターミナルウィンドウ**内のみ有効です。3 つのターミナルそれぞれで該当セクションの変数を設定してください。

---

## 1. デモサービスの準備

サンプルリポジトリの **`pangolin` ルートディレクトリ** で実行します：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
pwsh ./examples/bookstore/scripts/demo.ps1 up
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# 1. ローカルデモ IdP バイナリをビルド（コンテナの CPU アーキテクチャに自動一致）
mkdir -p artifacts
GOOS=linux GOARCH="$(go env GOARCH)" CGO_ENABLED=0 \
  go build -o artifacts/test-idp ./internal/testkit/cmd/idp

# 2. 隔離された PostgreSQL、NATS、デモ IdP を起動し、ヘルスチェック通過まで待機
PANGOLIN_M1_PG_PORT=15542 PANGOLIN_M1_NATS_PORT=14322 PANGOLIN_M1_IDP_PORT=18180 \
  docker compose -p pangolin-bookstore-demo -f deploy/compose/ci.yaml \
  up -d --build --wait --wait-timeout 60

# 3. pangolin.books が未作成の場合、pangolin_owner ロールでテーブルを初期化
EXISTS=$(docker compose -p pangolin-bookstore-demo -f deploy/compose/ci.yaml \
  exec -T postgres psql -v ON_ERROR_STOP=1 -U pangolin_bootstrap -d pangolin_m0 \
  -tAc "SELECT to_regclass('pangolin.books') IS NOT NULL")
if [ "$EXISTS" != "t" ]; then
  { printf 'BEGIN; SET LOCAL ROLE pangolin_owner;\n'; cat examples/bookstore/infrastructure/sql/schema.sql; printf '\nCOMMIT;\n'; } | \
    docker compose -p pangolin-bookstore-demo -f deploy/compose/ci.yaml \
    exec -T postgres psql -v ON_ERROR_STOP=1 -U pangolin_bootstrap -d pangolin_m0
fi

# 4. デモ用 NATS JetStream ストリームを作成
(cd examples/basics && PANGOLIN_NATS_URL=nats://127.0.0.1:14322 go run ./jetstream -provision)
```

</TabItem>
</Tabs>

この手順により、本チュートリアル専用の隔離された PostgreSQL・NATS JetStream・ローカルデモ IdP が構築され、書籍テーブルとイベントストリームが初期化されます（Windows スクリプトは完了時に `Bookstore services are ready` と表示します）。

> **ローカル学習専用**：デモ IdP は任意の `subject`/`tenant_id` でテスト用トークンを発行でき、デモパスワードもローカル隔離環境専用です。本番環境には絶対に使用しないでください。

---

## 2. ターミナル 1：Bookstore API を起動する

`pangolin` ルートディレクトリのまま実行します（API が RLS 制約付きの最小権限ロール **`pangolin_app`** を使用している点に注目してください）：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$env:PANGOLIN_DSN = 'postgres://pangolin_app:local-app-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
$env:PANGOLIN_ISSUER = 'http://127.0.0.1:18180'
go run ./examples/bookstore/cmd/api -listen 127.0.0.1:18181
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
export PANGOLIN_DSN='postgres://pangolin_app:local-app-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
export PANGOLIN_ISSUER='http://127.0.0.1:18180'
go run ./examples/bookstore/cmd/api -listen 127.0.0.1:18181
```

</TabItem>
</Tabs>

API は `http://127.0.0.1:18181` で待機します。**このターミナルは閉じずにそのままにし**、2 つ目のターミナルを開いてください。

---

## 3. ターミナル 2：独立したバックグラウンド Worker を起動する

2 つ目のターミナルで `pangolin` ルートディレクトリに移動し、別の **`pangolin_worker`** ロールでバックグラウンド Worker を起動します：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$env:PANGOLIN_DSN = 'postgres://pangolin_worker:local-worker-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
$env:PANGOLIN_NATS_URL = 'nats://127.0.0.1:14322'
$env:PANGOLIN_NATS_STREAM = 'BOOKSTORE_DEMO'
$env:PANGOLIN_NATS_SUBJECT = 'bookstore.demo.book_created'
$env:PANGOLIN_WORKER_TENANTS = 'tenant-a,tenant-b'
go run ./examples/bookstore/cmd/worker
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
export PANGOLIN_DSN='postgres://pangolin_worker:local-worker-only@127.0.0.1:15542/pangolin_m0?sslmode=disable'
export PANGOLIN_NATS_URL='nats://127.0.0.1:14322'
export PANGOLIN_NATS_STREAM='BOOKSTORE_DEMO'
export PANGOLIN_NATS_SUBJECT='bookstore.demo.book_created'
export PANGOLIN_WORKER_TENANTS='tenant-a,tenant-b'
go run ./examples/bookstore/cmd/worker
```

</TabItem>
</Tabs>

**なぜ API と Worker を 2 プロセス・別 DB ロールに分けるのか？**
これは panGOlin の最小権限分離の原則を示しています。API ロールは RLS で保護されたオンライン業務の読み書きに専念し、Worker ロールはコミット済み Outbox イベントのバックグラウンド配信と Read Model 更新を担います。これによりリソース競合を防ぎ、それぞれ独立に水平スケールできます。このターミナルも開いたままにして、3 つ目のターミナルを開いてください。

---

## 4. ターミナル 3：ログインして RS256 トークンを取得する

3 つ目のターミナルで、ローカルデモ IdP から `alice`（`tenant-a` 所属）の JWT を取得します：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$identity = @{ subject = 'alice'; tenant_id = 'tenant-a' } | ConvertTo-Json
$login = Invoke-RestMethod -Method Post -Uri http://127.0.0.1:18180/token `
  -ContentType application/json -Body $identity
$headers = @{ Authorization = "Bearer $($login.access_token)" }
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
TOKEN=$(curl -fsS -X POST http://127.0.0.1:18180/token \
  -H 'Content-Type: application/json' \
  -d '{"subject":"alice","tenant_id":"tenant-a"}' \
  | sed -n 's/.*"access_token":"\([^"]*\)".*/\1/p')
```

</TabItem>
</Tabs>

> ローカルチュートリアル用トークンの有効期限は **5 分間** です。後続の操作で `401` が返った場合は、このコマンドを再実行して新しいトークンを取得してください。

---

## 5. 書籍を作成して読み戻す

**同じ 3 つ目のターミナルのまま**（トークン変数を保持した状態で）、新しい書籍を作成し直後に取得します：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$bookId = [guid]::NewGuid().ToString()
$body = @{ id = $bookId; title = 'My first panGOlin book' } | ConvertTo-Json
Invoke-RestMethod -Method Post -Uri http://127.0.0.1:18181/books `
  -Headers $headers -ContentType application/json -Body $body
Invoke-RestMethod -Uri "http://127.0.0.1:18181/books/$bookId" -Headers $headers
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
BOOK_ID="$(uuidgen 2>/dev/null || cat /proc/sys/kernel/random/uuid)"
curl -fsS -X POST http://127.0.0.1:18181/books \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"id\":\"$BOOK_ID\",\"title\":\"My first panGOlin book\"}"
echo
curl -fsS "http://127.0.0.1:18181/books/$BOOK_ID" \
  -H "Authorization: Bearer $TOKEN"
echo
```

</TabItem>
</Tabs>

同じ `id`、`title`、および `version: 1` が返ります（作成は HTTP **201**、取得は **200**）。裏側で保証されている重要な点は、**PostgreSQL が書籍と Outbox イベントの同一トランザクション Commit を確定するまで API は絶対に 201 を返さない** こと、そして同時にターミナル 2 の Worker がイベントを自動で NATS に送信し投影することです。

---

## 6. クロステナントアクセスを試す（セキュリティ防御の検証）

`alice`（`tenant-a`）の正当なトークンを使いつつ、ヘッダに `X-Tenant-ID: tenant-b` を偽装して他テナントのデータ読み取りを試してみます：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
$wrongTenant = @{
  Authorization = "Bearer $($login.access_token)"
  'X-Tenant-ID' = 'tenant-b'
}
try {
  Invoke-RestMethod -Uri "http://127.0.0.1:18181/books/$bookId" -Headers $wrongTenant
} catch {
  [int]$_.Exception.Response.StatusCode
}
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
curl -s -o /dev/null -w '%{http_code}\n' \
  "http://127.0.0.1:18181/books/$BOOK_ID" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'X-Tenant-ID: tenant-b'
```

</TabItem>
</Tabs>

期待される出力は **`403`** です。これは panGOlin の核心原則——**HTTP ヘッダは常に未検証の候補ヒント（Hint）に過ぎず、別テナントの権限を取得するためには使えない**——を実証しています。

---

## 7. ソースコードを深掘りする：おすすめのコードリーディング順

一通り動かした後は、リクエスト経路に沿って `examples/bookstore` の次の 5 ファイルを順番に読むと最も効率よく理解できます：

1. **`examples/bookstore/domain/book.go`**：純粋な Go ドメインモデルが書名バリデーションなどの不変条件を外部依存ゼロで Domain 層に閉じ込めている様子を確認します。
2. **`examples/bookstore/application/books.go`**：`Books.Create` と `Books.Get` が **`application.CommandResult` / `QueryResult`** を使い、「書籍の保存」と「Outbox イベントの書き込み」を 1 つのアトミックなトランザクションに収める方法を見ます。
3. **`examples/bookstore/infrastructure/`**：Repository が独自に `Begin` せず、UOW から制御された Executor を受け取る仕組みを確認します。
4. **`examples/bookstore/transport/http/books.go`**：HTTP Handler が JWT 認証・Tenant 解決・DTO デコードを安全なパイプラインに連結する様子を見ます。
5. **`examples/bookstore/bootstrap/`**：最後に起動組み立て層ですべてのコンポーネントを panGOlin Module として結線する方法を確認します。

試しに `domain/book.go` の書名長チェックを変更して API を再起動し、`422 VALIDATION_FAILED` エラーレスポンスが返ることを確かめてみてください！

---

## 8. チュートリアルの終了とサービス停止

API と Worker のターミナルでそれぞれ `Ctrl+C` を押し（グレースフルシャットダウンのログを確認してください）、`pangolin` ルートディレクトリに戻ってデモコンテナを停止します：

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
pwsh ./examples/bookstore/scripts/demo.ps1 down
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
docker compose -p pangolin-bookstore-demo -f deploy/compose/ci.yaml down
```

</TabItem>
</Tabs>

このコマンドはこのチュートリアル専用のコンテナだけを停止し、書籍データは保持します（次回再起動時にそのまま利用できます）。続けて **[トランザクション伝播チュートリアル](transactions.mdx)** を試す場合は、データベースを起動したまま進めます。

ポート競合やトークンエラーが発生した場合は **[トラブルシューティング](../reference/troubleshooting.md)** を、全エンドポイントとエラーコードの仕様は **[Bookstore HTTP API リファレンス](../reference/bookstore-api.md)** を参照してください。
