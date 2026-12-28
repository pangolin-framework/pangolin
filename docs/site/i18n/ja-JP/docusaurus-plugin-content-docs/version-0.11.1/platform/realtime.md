---
title: SignalR リアルタイム通知（Realtime）
sidebar_label: SignalR リアルタイム
description: オプションの SignalR モジュールと NATS JetStream を使用し、業務トランザクションのコミット確定後に、認可済みユーザーへ安全に分離されたリアルタイムプッシュ通知を配信します。
---

import Tabs from '@theme/Tabs';
import TabItem from '@theme/TabItem';

> **アーキテクチャ上の位置づけ**：`業務 Write Command（同一トランザクションで Outbox に書き込み）→` **`[ 独立 Outbox Worker → NATS JetStream → 各ノードの SignalR Receiver → /hub WebSocket Client ]`**
>
> **事前の推奨事項**：先に[信頼性の高いイベント配送の組み立て](../events/reliable-delivery.md)と[リソース Scope](../security/resource-scopes.md)をご一読ください。

## なぜ SignalR プッシュ通知も「同一トランザクション Outbox + JetStream」を経由するのか？

HTTP Handler 内で DB に書き込んだ直後、WebSocket へ直接メッセージをプッシュしてしまうと、次の問題が発生します。
1. **ノード間で届かない**：ユーザーが API ノード A に接続しているのに書き込みリクエストが API ノード B に到達した場合、単一プロセスのメモリ内プッシュはまったく届きません。
2. **幻覚通知（ファントム通知）**：DB トランザクションが後からロールバックされたにもかかわらず、フロントエンド画面にはすでに「注文作成完了」通知が表示されてしまいます。
3. **権限剥奪後の漏洩**：ユーザーが停止または組織から除外された後も、再検証と分離を行わない古い WebSocket 接続がその組織の配信を受信し続けてしまいます。

panGOlin のオプション `modules/realtime` モジュールは、既存の UOW・Scope・Outbox パイプラインにリアルタイム通信を安全に統合し、`tenant-only` と `organization-enabled` の両方のデプロイモードに対応します（同一テナント配下の複数 Enterprise や Organization の購読も完全に分離されます）。

---

## 1. CLI で SignalR モジュールを素早く有効化する

新規プロジェクト作成時に `--realtime` フラグを指定すると、完全なスケルトン（`/hub` エンドポイントと専用ドキュメント `REALTIME.md` を含む）が生成されます（CLI のインストール方法は[プロジェクト作成：`pangolin new`](../reference/cli-new.md) を参照してください）。

<Tabs groupId="os">
<TabItem value="powershell" label="Windows PowerShell">

```powershell
# Tenant-only モード + SignalR リアルタイム通知
pangolin new bookstore --template modular-monolith --realtime

# Organization-enabled モード + SignalR リアルタイム通知
pangolin new scopedstore --template modular-monolith --with organization --realtime
```

</TabItem>
<TabItem value="bash" label="Linux / macOS (Bash)">

```bash
# Tenant-only モード + SignalR リアルタイム通知
pangolin new bookstore --template modular-monolith --realtime

# Organization-enabled モード + SignalR リアルタイム通知
pangolin new scopedstore --template modular-monolith --with organization --realtime
```

</TabItem>
</Tabs>

生成が完了したら、プロジェクトルートにある `REALTIME.md` に従って JetStream、トークンのイントロスペクション、および TLS を設定してください。

---

## 2. フロントエンド接続と購読のサンプル（公式 `@microsoft/signalr`）

API エンドポイントは `/hub` に公開されます。クライアントは **SignalR JSON Protocol + WebSockets** を使用し、`accessTokenFactory` を通じて現在有効なアクセストークンを提供する必要があります。

```javascript title="フロントエンドでの接続、現在の Scope 取得、およびチャンネル購読"
import { HubConnectionBuilder, HttpTransportType } from "@microsoft/signalr";

// ステップ 1：WebSockets 必須の SignalR 接続を作成し、アプリ側から最新の有効なトークンを提供する。
const connection = new HubConnectionBuilder()
  .withUrl("/hub", {
    transport: HttpTransportType.WebSockets,
    accessTokenFactory: getAccessToken,
  })
  .withAutomaticReconnect()
  .build();

// ステップ 2：イベントリスナーを登録する（クライアント側では安定した id を使って重複通知を排除する）。
connection.on("BookNotification", ({ id, data }) => renderNotification(id, data));

// ステップ 3：接続を開始し、サーバーへ現在認可されている Scope を問い合わせてから明示的に購読を送信する。
await connection.start();
const owner = await connection.invoke("CurrentScope");
await connection.invoke("Subscribe", {
  tenant: owner.TenantID,
  kind: owner.Kind,
  id: owner.ID,
  channel: "books",
});
```

### クライアント実装上の注意点
- `getAccessToken` と `renderNotification` はフロントエンドアプリケーション側で実装します。
- **再接続時は再購読が必要**：自動再接続（`onreconnected`）の後は再度 `Subscribe` を呼び出してください。サーバーがユーザーの現在のテナントおよび組織資格を再チェックします。
- 購読を解除する場合は、同じ引数で `connection.invoke("Unsubscribe", ...)` を呼び出します。

---

## 3. バックエンドからリアルタイム通知を発行する方法

1. 業務モジュールの `DependsOn()` で realtime モジュールへの直接依存を宣言し、コンストラクタ経由で `realtime.Publisher` を注入します。
2. 認可済みの書き込み Command（UOW トランザクション）内で、**同じ owner Scope** を用いて業務データを書き込み、`realtime.Publisher` を呼び出して通知イベントを発行します（業務データと同一トランザクションで Outbox に書き込まれます）。
3. **オンラインかつ認可済みのセッションにのみ配信**：リアルタイムプッシュは画面を即座に更新するための「ベストエフォート通知（best-effort UI 更新）」です。クライアントは安定したイベント ID で重複排除を行えますが、**業務書き込みが確実に成功したことの確認**は、必ず Command API のレスポンスまたはクエリエンドポイントを基準にしてください。

---

## 4. デプロイ上の重要な注意：独立した Outbox Worker を必ず起動してください！

> **⚠️ 初心者が最も陥りやすいデプロイの落とし穴**：
> `--realtime` で生成された API プロセスは、各ノードの **Receiver** を自動起動して JetStream に接続し配信を待ち受けますが、**API 自体には Outbox Worker が含まれていません**！
>
> デプロイ環境で独立した Outbox ディスパッチプロセスを起動し（`jetstream.Route` を `outbox.NewWorker` に注入する）、データベースの Outbox テーブルから JetStream へ実際にイベントを送出する必要があります。これを行わないと通知はデータベース内に滞留したままとなり、フロントエンドには一切届きません！（生成プロジェクトの `REALTIME.md` にも同様の組み立て手順が記載されています。）

### ローカル 2 ノード実測サンプル
フレームワークソースコード内の `examples/realtime/README.md` では、**外部 IdP 不要**のローカル loopback デモを提供しています。PostgreSQL、JetStream、公式 SignalR クライアントを使い、2 つの独立したサービスプロセス上でノード間プッシュ配信、Scope 分離、権限剥奪時の切断を手元で検証できます。

## 次のステップ

次はプラットフォーム機能の章に進みます。**[階層型設定と Features](settings.mdx)** を読み、マルチテナント／ユーザーごとの動的な設定、プロダクトクォータ、キャッシュ分離の扱い方を学びましょう。
