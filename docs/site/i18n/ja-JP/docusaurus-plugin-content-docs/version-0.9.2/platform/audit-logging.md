---
title: 監査ログ・ハッシュチェーン・アーカイブ（platform/audit）
sidebar_label: 監査ログとアーカイブ
description: 同一トランザクション必須監査と独立したセキュリティ拒否ログを分離し、SHA-256 ハッシュチェーン・検証後削除アーカイブ・拡張属性インデックス・Keyset カーソル・オフライン検証を構成します。
---

> **アーキテクチャ上の位置づけ**：`HTTP Pipeline / Application Use Case →` **`[ platform/audit ]`** `+` **`[ platform/audit/http ]`**
>
> **関連トピック**：HTTP リクエストパイプラインと `Rejected` フックについては [HTTP リクエストパイプラインと Endpoints](../security/http-and-audit.md) を、エンティティ拡張定義については [拡張プロパティ](../domain/extra-properties.md) を参照してください。

## 1. なぜ監査記録は「2 種類」に分かれているのか？

多くのシステムでは「操作監査」と「ログイン／権限拒否ログ」を同じ場所に書き込むため、`Rollback` が起きた途端に攻撃記録まで一緒にロールバックされて消えてしまいます！panGOlin は 2 つの経路を明確に分離しています：

| 記録タイプ | 使用 API | 書き込みタイミングとトランザクション関係 | 適用シーン |
|---|---|---|---|
| **必須業務監査（Audit）** | `platform/audit.Recorder.Record` | **業務書き込み／Outbox と同一の書き込み可能 UOW トランザクション内で書き込み**（事前に `audit.Migrations` の適用が必要）。監査記録の書き込みに失敗した場合は**必ずエラーを返してトランザクション全体をロールバック**させ、「機密操作を実行したのに監査が残らない」穴を防ぎます。 | 重要リソースの作成・変更、ロール認可変更、デッドレターイベントの手動再送 |
| **セキュリティ拒否ログ（Security Log）** | `audit.NewSecurityLog(writer, authn.Identity)`（Pipeline の `Rejected` に接続） | **業務トランザクションから完全に独立**。業務トランザクションが開始されていない場合やロールバックされた場合でも、拒否イベントは安全に保持されます。 | ログイン失敗（401）、クロステナント試行（403）、Permission 拒否（403） |

### 監査内容の最小化とマスキング原則

- `audit.Record` は制御された構造化フィールドのみを受け付けます：`Action`、`Resource`、`Result`、`Trace`、および非負の `Duration`（識別子フィールドは 1–160 文字、英数字および `_ . : -` のみ許可）。
- **Actor と完全な Owner は信頼済み context から自動入力**され、任意の Request Body、生の Token、SQL 文、マスクされていない内部エラーメッセージは一切受け付けません。
- Scope バインド前に拒否された場合、Security Log には認証済みの Actor のみが記録され、攻撃者が勝手に指定した未認可の owner hint を正当な帰属先として記録することはありません。

---

## 2. SHA-256 ハッシュチェーン改ざん検知・保持期限アーカイブ・検索／エクスポート API

:::tip[New in v0.4.0]
`v0.4.0` では `platform/audit` にオプションの SHA-256 ハッシュチェーン（マイグレーション `4700004_audit_chain.sql`）、改ざん検証、検証後削除アーカイブ、重複排除付き自己監査、および `platform/audit/http` を追加しました。
:::

- **`audit.Manager`**：`audit.WithHashChain(true)` でテナント単位の SHA-256 ハッシュチェーンを同一トランザクション内で連結し（PostgreSQL／MySQL 8.4／SQLite 対応）、`VerifyChain` で改ざんや欠番を即座に検知します。
- **検証後削除アーカイブ（`ArchiveBefore`）**：`ArchiveSink` への書き出し後に必ず読み戻して行単位の SHA-256 を照合し、検証成功後にのみ同一トランザクションで旧行削除と境界アンカー記録を行います。
- **検索・エクスポートと自己監査**：`Query`・`Export`（`jsonl`／`csv`）・`platform/audit/http` は短時間窓の重複排除付きで監査ログ閲覧自体も記録します。

---

## 3. 構造化拡張属性・インデックス属性テーブル・カーソルページネーション・プラガブルハッシュ

:::tip[New in v0.6.0]
`v0.6.0` では、コア監査テーブルに特定アプリ固有カラムを埋め込むことなく、`platform/audit` と `platform/audit/http` に 4 層の直交拡張機構と追加マイグレーション **`4900002_audit_v060.sql`**（`audit.ChainMigrationsFor(engine)` 同梱、PostgreSQL／MySQL 8.4／SQLite 対応）を追加しました：
:::

1. **コア層（`Record.Extra` + `domain.ExtraProperties` + 機密キー防御）**：
   - `audit.Record` および `audit.StoredRecord` は `domain.HasExtraProperties` を実装し、フレームワーク標準の `domain.ExtraProperties` と `domain.ExtensionManager`（エンティティキー `audit.ExtensionEntityType = "audit.record"`、`audit.WithExtensionManager` で既定値適用と検証）をそのまま利用できます。
   - **fail-closed 機密キー防御**を標準搭載し、`password`・`secret`・`token`・`authorization`・`cookie`・`private_key`・`api_key`・`bearer ` 値などを自動拒否します（`audit.ErrSensitiveExtraKey`）。`WithSensitiveKeys` による追加、`WithExtraRedactor` によるマスク／除去切替、`WithMaxExtraBytes`（既定 64 KiB）とネスト深度上限をサポートします。
   - 検証・ハッシュ計算前に `context.Context` から属性を補完する `WithEnricher`、および同一トランザクションでサイドカーテーブルへ書き込む `WithWriteHook`（エラー時は監査トランザクション全体をロールバック）を提供します。
2. **インデックス・検索・エクスポート層（3DB 共通 `record_attributes` + Keyset カーソル）**：
   - `audit.WithIndexedProperties("credential_id", "target_type", ...)` で検索対象の上位キーを宣言すると、同一トランザクション内で 3DB 共通 B-Tree インデックステーブル `pangolin_audit_record_attributes` へ自動抽出されます（`ArchiveBefore` でのアーカイブ削除時も孤児行を残さず同期削除）。
   - `QueryFilter` に複数アクション `Actions []string`、属性完全一致 `Attributes map[string]string`、単調増加 `seq` Keyset カーソル `Cursor`、並び順 `Order`（`audit.OrderDesc`／`audit.OrderAsc`）を追加（`Offset` との同時指定は不可）。
   - ページネーション対応の `ExportWithCursor` と、数式インジェクション無害化済み拡張列を CSV に追加する `WithCSVExtraColumns(...)` を提供します。
3. **プラガブルハッシュチェーン層（`pangolin-audit-v3` とレガシーチェーン互換）**：
   - `Record.Extra` が空の場合は `v0.5.1` の `pangolin-audit-v2` と**ビット単位で完全一致**し、非空の場合は正規化ソート済み JSON をコミットする `pangolin-audit-v3` へ自動アップグレードします。
   - 既存の監査ハッシュチェーンを引き継ぐ環境向けに `WithEntryHasher`、`WithGenesisHash`（空文字 `""` 対応）、`WithLegacyVerifyHashers` を提供します。
4. **HTTP カスタマイズ層（`platform/audit/http`）**：
   - `audithttp.NewHandler(mgr, authz, ...)` で `WithNextCursorHeader`（既定 `X-Audit-Next-Cursor`）、`WithActionQueryParam`（例：`event_type`）、`WithFilterParser`（クエリパラメータを `filter.Attributes` へ変換）、`WithRecordProjector`（JSON／JSONL 出力射影）を指定できます。

```go title="v0.6.0：拡張属性・インデックス属性・カーソル・HTTP オプション付き Audit Manager の組み立て ✅"
package main

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"github.com/pangolin-framework/pangolin/domain"
	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/platform/audit"
	audithttp "github.com/pangolin-framework/pangolin/platform/audit/http"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func setupExtendedAudit(db *sql.DB, dialect dbport.Dialect, authz policy.Authorizer) (*audit.Manager, http.Handler, error) {
	extMgr := domain.NewExtensionManager()
	extMgr.Define(audit.ExtensionEntityType, domain.PropertyDef{
		Name: "credential_id",
		Type: domain.PropString,
	})

	mgr, err := audit.NewManager(db, dialect,
		audit.WithHashChain(true),
		audit.WithExtensionManager(extMgr),
		audit.WithIndexedProperties("credential_id", "client_kind"),
		audit.WithEnricher(func(_ context.Context, r *audit.Record) error {
			if _, ok := r.Extra.Get("client_kind"); !ok {
				r.Extra.Set("client_kind", "cli")
			}
			return nil
		}),
		audit.WithCSVExtraColumns("credential_id", "client_kind"),
	)
	if err != nil {
		return nil, nil, err
	}

	handler, err := audithttp.NewHandler(mgr, authz,
		audithttp.WithNextCursorHeader("X-Audit-Next-Cursor"),
		audithttp.WithActionQueryParam("action", "event_type"),
		audithttp.WithFilterParser(func(r *http.Request, f *audit.QueryFilter) error {
			if cid := strings.TrimSpace(r.URL.Query().Get("credential_id")); cid != "" {
				if f.Attributes == nil {
					f.Attributes = map[string]string{}
				}
				f.Attributes["credential_id"] = cid
			}
			return nil
		}),
	)
	if err != nil {
		return nil, nil, err
	}
	return mgr, handler, nil
}
```

---

## 4. v0.7.0 強化：アーカイブのドライラン事前確認とオフラインアーカイブ連続性検証

:::tip[New in v0.7.0]
`v0.7.0` では DB マイグレーション不要で `platform/audit.Manager` のアーカイブ運用とオフライン監査検証を強化しました：
:::

- **ドライラン事前確認（`PreviewArchiveBefore`）**：読み取り専用トランザクション（PG RLS 適用）で指定 `cutoff` に対して `ArchiveBefore` がアーカイブ・削除する連続プレフィックス件数を正確に返します（書き込み・削除・`ArchiveSink` 呼び出し一切なし）。
- **`ChainReport` のアーカイブアンカー情報**：`VerifyChain` が `pangolin_audit_archives` から `ArchivedThroughSeq` と `ArchivedArchiveID` を直接設定し、オンラインチェーン開始点と直近アーカイブ境界を明示します。
- **アーカイブ＋オンラインチェーン一気通貫検証（`VerifyArchiveChain`）**：`ArchiveSink` の JSONL 束、DB レシートの SHA-256／シーケンス範囲、テナント一致、Genesis からの `seq`／`prev_hash` 連続性、各行 `entry_hash`（カスタム／レガシーハッシャー対応）、さらにオンライン `chain_links` 先頭との接続性を検証します。`DB == nil` と明示的 `archiveIDs` による完全オフライン検証にも対応します。
