---
title: マルチテナント分離キャッシュと短期状態（Cache & Ephemeral Store）
sidebar_label: キャッシュと短期状態
description: 完全な Tenant／Scope キーを自動付与するキャッシュに加え、ジェネリック Typed[T]・明示的 HostResource・一括 GetMany/SetMany・原子的 EphemeralStore・TTL・並列ロード結合・無効化通知を組み合わせ、マルチテナント間でのキャッシュ混在を根本から防ぎます。
---

> **アーキテクチャ上の位置づけ**：`Application / Platform 読み取りパス` **`[ platform/cache（Scope キー自動付与 + TTL + Load 結合 + 無効化イベント）]`**
>
> **事前の推奨事項**：先に[階層型設定の完全サンプル](settings.mdx)（`go run ./platform-services`）を実行し、1 行目の出力 `Tenant cache isolated: true` を確認してください。

:::tip[New in v0.4.0]
`v0.4.0` では `platform/cache` を拡張し、中立インターフェース `cache.Store`・ジェネリック `Typed[T]`・明示的 `HostResource`・一括 `GetMany`/`SetMany`・原子的な `EphemeralStore` を追加しました。複数インスタンス向けの共有 Redis バックエンドは **[Redis アダプタ](redis-adapter.md)** を参照してください。
:::

## なぜマルチテナントシステムでは通常の `map` や手組みのキャッシュキーを使ってはいけないのか？

マルチテナントの Go アプリケーションでキャッシュキーを手動で連結（例：`fmt.Sprintf("book:%s", id)`）していると、遅かれ早かれセキュリティ事故につながります。
- `tenant_id` や `scope_id` をキーに入れ忘れる → 顧客 B が顧客 A の機密データを直接読み取ってしまう！
- 権限に依存するクエリ結果のキーに `principal` と `authority revision` を入れ忘れる → 権限剥奪済みのユーザーが古いキャッシュにヒットし続けてしまう！
- 高並列下でキャッシュが期限切れになった瞬間、100 件のリクエストが一斉にデータベースへ突き抜ける（Cache Stampede）。

`platform/cache` はこれら 3 つの問題を設計レベルで解消します。

---

## 1. 自動分離されるキャッシュキー構造

キャッシュ作成時に `cache.NewMemory(application, version, capacity)` でアプリケーション名・データ構造バージョン・最大件数上限を明示します。以降は `Get`、`Set`、`Delete`、`Load` に**信頼された context** と `cache.Resource{Module, Kind, ID}` を渡すだけで、フレームワークが完全な分離キーを自動生成します。

```text
通常リソースキー：application / version / tenant / scope_kind / scope_id / module / kind / id
Private=true（権限関連結果）：さらに principal_kind / principal_id / authority_revision を付与
```

- **なぜ `Resource` で `TenantID` を手動入力できないのか？** Tenant と Scope は常に検証済みの `context.Context` から自動取得されるため、人的ミスによる記載漏れや誤指定を完全に防げます。
- **キャッシュヒット ≠ 権限チェックの省略**：業務処理ではキャッシュ結果を読み取る・返却する前であっても、必ず現在の Permission チェックを実行する必要があります。

---

## 2. 並列スタンピード防止（`Load`）とメモリ保護

- **TTL は 0 より大きい値のみ許可**：`Set` と `Load` はゼロまたは負数の TTL を受け付けません。
- **値コピー汚染防止と容量上限**：Memory Cache はバイト列のコピーのみを保持します（呼び出し元が元の slice を書き換えてもキャッシュは汚染されません）。`capacity` 上限に達すると、最も有効期限が近いエントリから自動的に破棄されます。
- **並列ロード結合（Coalescing）**：`Load(ctx, resource, ttl, loader)` を使用すると、同一キーに対して同時に複数のリクエストがミスしても `loader` は 1 回だけ呼ばれ、待機中の他リクエストへ結果が共有されます（各待機リクエストはそれぞれの `ctx` で個別にキャンセル可能です）。`loader` が失敗した場合、エラーや空値がキャッシュに書き込まれることはありません。

---

## 3. 無効化通知（Invalidation）と整合性境界

1. **古いロードの書き戻し防止**：`Delete` でローカルキャッシュを削除すると、「`Delete` より前にすでに開始していた `loader`」の反映もブロックし、遅れて返ってきた古いデータが削除直後のキャッシュを上書きするのを防ぎます。
2. **ノード間無効化通知**：`NewMemory` には任意で `Publisher` を注入し、`application`／`version`／完全な `Scope` を含む無効化イベントを発行できます。受信側は現在のサービス資格で該当 Scope を再認可したうえで `Apply` を呼び出します（異なるアプリ／バージョン／Scope のイベントは即座に拒否され、`Apply` は対象リソース配下のすべての `principal`/`revision` バリアントを一括削除して再発行は行いません）。
3. **プロセス間信頼性通知とマルチノードの境界**：
   - `platform/cache` の Memory Adapter 自体には**プロセス間の共有や信頼配送の保証はありません**（プロセス間で確実な無効化が必要な場合は [Outbox](../events/reliable-delivery.md) と併用し、複数インスタンス間の共有キャッシュには独立サブモジュール `platform/cache/redis` を利用してください。詳細は **[Redis アダプタ](redis-adapter.md)** を参照）。
   - データベースコミット後の `cache.Delete` 失敗は**業務トランザクションのロールバックを意味しません**。整合性に極めて敏感な読み取りでは、ソースバージョン照合（[Settings](settings.mdx) の手法）を組み込むか、直接ソース DB を参照してください。

---

## 4. 観測メトリクスとリソース解放

- `Stats()` を呼び出すと `Hits`、`Misses`、`Loads`、`Coalesced`、`Invalidations`、`Evictions` の各カウンタを取得できます（無制限な Tenant／Organization ラベルは持たないため、メトリクス爆発を防ぎます）。
- 本サービスは常駐バックグラウンド goroutine を起動しないため個別の `Close()` は不要であり、ライフサイクルは作成した組み立てモジュールが所有します。

---

## 5. 型安全キャッシュ・一括読み書き・明示的 Host Key

`platform/cache` は中立インターフェース `cache.Store` でメモリと Redis を抽象化し、一括 `GetMany`/`SetMany` をサポートするとともに、`cache.Typed[T]` で型安全なシリアライズと Stampede 防止を提供します：

```go
package example

import (
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/platform/cache"
)

type PlanSummary struct {
	Code  string `json:"code"`
	Quota int64  `json:"quota"`
}

func useTypedCache(ctx context.Context, store cache.Store) (PlanSummary, error) {
	typed, err := cache.NewTyped[PlanSummary](store)
	if err != nil {
		return PlanSummary{}, err
	}
	// 明示的 Host Key はテナント束縛を必要とせず、テナントキーと構造上衝突しません
	res := cache.HostResource("editions", "plan", "pro")
	return typed.Load(ctx, res, 5*time.Minute, func(context.Context) (PlanSummary, error) {
		return PlanSummary{Code: "pro", Quota: 1000}, nil
	})
}
```

---

## 6. 短期認証状態の原子的ストア（`EphemeralStore`）

ログイン Challenge、Device Registration、Nonce リプレイ防止、スロットリングカウンタは共通インターフェース `cache.EphemeralStore`（`SetNX`、`GetAndDelete`、`CompareAndSwap`、`IncrementWindow`）を利用し、単一ノードでは `cache.NewMemoryEphemeral`、複数ノードでは `platform/cache/redis` の Lua バックエンドを同一契約で切り替えられます（詳細は **[Redis アダプタ](redis-adapter.md)** を参照）。

---

## 7. 統一キャッシュポートと Host DI 注入（`kernel/cache`、v0.11.0）

`v0.11.0` ではフレームワーク全体で共有する内部依存ゼロの統一キャッシュポート `kernel/cache` を追加し、`kernel/clock` と同様に Host DI コンテナから標準注入します：

- **衝突しないパーティションキー**：`kernel/cache.NewKey` と `HostKey` は排他的なマーカー（`:t:`／`:h:`）を用い、コロンをエスケープし、ワイルドカード `*` を拒否し、`Encode` は `Key.ID` 内の未エスケープな `:` を拒否します。**`v0.11.1`** からは非公開フィールド `host bool` でホストキーとテナントキーを分離し、`NewKey` でパーティション `"host"`（既定シングルテナントの `tenancy.DefaultHostTenantID`）を利用できるようにしつつ、`:t:host:` と `HostKey`（`:h:`）を等価比較・`Memory`・リクエストメモ上で完全に分離しています（リテラル `Key{Partition: "host"}` による偽装も不可）。
- **Host 組み立て・コンストラクタ DI・起動時フェイルクローズ**：`kernel/runtime` は既定で上限付き単一ノードの `kernel/cache.Memory` シングルトン（O(log N) min-heap 期限切れ優先削除、常駐 sweeper goroutine なし；`Options.Normalize()` は負値と競合フラグを拒否して既定値を補完し、`DisableKeyPrefix: true` または `cache.key_prefix=""` 指定時のみ `"pg"` プレフィックスを無効化；`cache.min_epoch_ttl` と共通の `EffectiveEpochTTL`／`(Options).EffectiveEpochTTL` を提供し、`Options.MinEpochTTL` は呼び出し側が `opts.EffectiveEpochTTL(...)` で参照するものであり、個別に構築された各モジュールのキャッシュインスタンスを自動上書きするものではありません）を登録します。フレームワークモジュールは明示的なコンストラクタ注入を採用し（`foundation` テンプレートは `AppName`／`AppVersion`／`ScopedCacheOptions` と環境変数 `PANGOLIN_APP_NAME`／`PANGOLIN_APP_VERSION` に対応し、`ScopedCache` をエクスポートして `policy.NewCachedGrantStore` で認可ストアをラップし、`tenancy.CachedAuthority` は `kcache.Nop()` でリクエスト単位メモのみ有効化）、`app.WithCache(store)` と `app.WithCacheOptions(opts)` で差し替え可能です。`cache.require_distributed=true` を有効にすると、`memory` または `nop` のままでは `StartupChecks` 前に起動を拒否します。
- **UOW 連携ヘルパーとバージョンスタンプ**：`persistence/uow` は `InWriteTransaction`（`ReadWrite` ルートおよび入れ子の `ReadOnly` 子トランザクション双方で `true`）、`AfterCommit`、`CacheReadThrough`、`CacheReadStamped`（`kcache.LoadEpoch` の `SetNX` 収束と併用して遅延読み取りの汚染を防止）、`CacheInvalidateAfterCommit` を提供し、無効化は最外層コミット成功後のみ実行します（入れ子 Savepoint を含む）。
- **リクエストメモ入口とクリア**：HTTP `Pipeline`・`Endpoints`・`platform/jobs.Worker`・`events/inbox.Worker` が `kcache.WithRequestMemo`（既存の有効メモを再利用）を設定して同一リクエスト内の `tenancy.CachedAuthority` を重複排除し、ルート `ReadWrite` UOW の `scope.Admit` は一時的な `scope.WithLiveAuthority`（直後に `ClearLiveAuthority`）でメモと分散キャッシュ双方をバイパスします。`uow.Detach` と `security/identity.Impersonate` は既存メモを消去します。
- **Scoped ブリッジ**：`platform/cache.NewScoped(store, appName, appVersion, opts...)` は注入された `kernel/cache.Store`（例：`platform/cache/redis.KernelCache`）を自動分離の `platform/cache.Store` へ変換し、`AuthorityRevision` を SHA-256 でハッシュ化します。`Private: true` のコールド読み取りミス（`Get`／`GetMany`）はゼロ書き込みを維持し、書き込み時のみ `LoadEpoch` でリソース単位の `pver`（動的 TTL `max(dataTTL*2, floor)`、既定 `24h`・`WithMinPrivateVersionTTL` で変更可、オーバーフロー防止付き）を初期化して O(1) 無効化を実現します。
- **クロスリクエスト認可キャッシュ境界・Optional TTL・機密非保存**：`uow.CacheReadStamped` は `uow.WithEpochTTL` に対応し、12 個のキャッシュモジュールすべてで Epoch／Negative／Cleanup／Capacity オプションを公開しています（`i18n.NewManager` はオプションエラーをもみ消さず返却）。`modules/organization` と `security/scope/hierarchy` の `Admit`／`CheckMembership` は既定でクロスリクエストキャッシュをバイパスし、`AllowCrossRequestAdmitCache: true` 指定時のみ有効化します。外部から `pangolin_security.tenant_memberships` を更新する場合は `tenancy.InvalidateTenantMembership` を呼び出す必要があります（未呼び出し時は TTL が整合性境界）。`security/keyring`（バージョンスタンプのみ、ローカル `gen` と外部 `versionMatches` による復活防止および上書き／削除時の `Zero()`）、`modules/identity`（マスク済みスナップショットと `accsessver`、ネガティブキャッシュ既定上限 5s・`NegativeCacheTTL` で変更可）、`platform/settings`（暗号文のまま保持）、`persistence/tenantdb`（`EncryptedDSN` のみ保存し、カスタム `EnvelopeEncryptor` は `KeyRing()` を転送するか `RouterConfig.KeyRing` を設定して `keyring.WithCache` と併用することで、接続プールヒット時の DB 読み取り 0 回と鍵失効の即時検出を実現）はいずれも平文の機密情報を外部キャッシュへ保存しません。

### 7.1 認証キャッシュ整合性と `Key` JSON 強化（v0.12.0）

:::tip[New in v0.12.0]
Identity／API キーキャッシュのライブ検証、エポック失敗時の自動復旧キュー、および `kernel/cache.Key` の JSON シリアライズ安全性を強化しました。
:::

- **ライブ検証と自動復旧**: Identity と API キーのキャッシュヒット時は、書き込み側がキャッシュ接続を失った場合でも他インスタンスで失効・ローテーションを即座に拒否できるよう、Store に対して軽量なライブ検証（`SELECT 1`）を 1 回実行します。ラッパーが `AuthSnapshotValidator` または `KeySnapshotValidator` を転送しない場合、`NewService` は警告を出力してキャッシュを無効化し、Store を直接参照します。バージョンキーの削除と更新が両方失敗した場合、未反映キーを上限 4096 件までキューに記録して一時的にキャッシュをバイパスし、バックエンド復旧後に `BypassOrRecover` が単一実行で補完・再開します（上限超過時のみメモリ保護のため永続バイパスへ移行）。
- **`Key` JSON と `host` パーティション分離**: JSON のキーには `Host` が含まれます。ゼロ値 `Key{}` は `null` としてシリアライズされ、トップレベルの `null` は何も変更せずスキップされるため、構造体の任意フィールドと互換性を保ちます。旧形式で区別できない `host` のキーは元のスコープから再作成してください。ホスト全体のキーと `host` テナントのキーは共存でき、JSON フィールドの重複や矛盾する `Host` フラグは拒否されます。
- **無効アカウント再確認**: キャッシュでアカウントが無効な場合、Identity はストアで現在の状態を確認します。アカウントを再有効化しても失効したセッションは復活しません。

## 次のステップ

- **[分散ロック（platform/lock）](distributed-locks-and-redis.md)**：`Locker`・`Lease`・Fencing Token・PostgreSQL Advisory Lock の実装を学びます。
- **[Redis アダプタ](redis-adapter.md)**：`Cache`・`EphemeralStore`・`Locker`・レート制限・ログインスロットリングを共有 Redis Lua バックエンドへ切り替えます。
- **[永続化バックグラウンドジョブ（Jobs）](jobs.md)**：時間のかかる処理を業務書き込みと同一トランザクションで受け付けて確実に実行する方法を学びます。
