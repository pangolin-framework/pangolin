---
title: ファイル管理（Blob Containers）・使用量・クォータ
description: Typed Blob Container、デフォルトフォールバック、2 段階 Stage/Commit、孤児ファイル GC、使用量集計、プランクォータおよび独立 S3 サブモジュール。
---

:::tip[New in v0.4.0 · Hardened in v0.8.0]
`v0.4.0` では `platform/blob`、`platform/blob/local`、3 データベース対応 `platform/blob/database`（マイグレーション `4700003_blob.sql`）および独立 Go サブモジュール `platform/blob/s3` を追加しました。`v0.8.0` ではハードクォータ台帳マイグレーション `4920002_blob_quota.sql`、`DefaultMaxObjectBytes`（既定 64 MiB 上限）、および Metadata-First のステージング順序を導入し、並行アップロード時の TOCTOU 超過と未追跡孤児ファイルを防止しています。
:::

## Typed Blob Container と 2 段階アップロード

各 Blob Container は個別のストレージ Provider（Local、S3、またはフォールバック既定 Provider）、マルチテナント分離設定、オブジェクトサイズ上限（未指定時は `blob.DefaultMaxObjectBytes = 64 MiB`）、Edition クォータ Feature を束縛できます：

1. **`Stage`（フェーズ 1）**：スコープとサイズ上限を検証しつつ SHA-256 を算出し、まず単一 DB トランザクション内で `pangolin_blob.quotas`／`pangolin_blob_quotas` にクォータを原子的に確保（`committed + staged + size <= limit`）して `StagingTTL` 付きの `staged` レコードを書き込んだ後、物理ストレージへ保存します。物理書き込みに失敗した場合はベストエフォートで清掃し確保済みクォータを解放します。
2. **`Commit`（フェーズ 2）**：業務 `uow.Within` トランザクション内で実行すると同一 DB トランザクションに参加して `committed` へ遷移します。ロールバック時は未コミットファイルが公開されません。
3. **`CollectOrphans`（バックグラウンド GC）**：期限切れの `staged` および `MarkDeleting` オブジェクトを物理ストレージと DB から削除し、クォータを回収します。

```go
package example

import (
	"bytes"
	"context"
	"time"

	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/platform/blob/local"
)

type Invoices struct{}

func uploadInvoice(ctx context.Context, meta blob.MetadataStore, quota blob.QuotaChecker) (blob.Object, error) {
	prov, err := local.New("./var/blobs")
	if err != nil {
		return blob.Object{}, err
	}
	reg, err := blob.NewRegistry(prov, meta, blob.WithQuotaChecker(quota))
	if err != nil {
		return blob.Object{}, err
	}
	if err := reg.Register(blob.ContainerConfig{
		Name:           "invoices",
		QuotaFeature:   "storage.max_bytes",
		MaxObjectBytes: 25 << 20,
		StagingTTL:     time.Hour,
	}); err != nil {
		return blob.Object{}, err
	}
	c, err := blob.ContainerFor[Invoices](reg, "invoices")
	if err != nil {
		return blob.Object{}, err
	}
	staged, err := c.Stage(ctx, "inv-2026.pdf", "application/pdf", bytes.NewReader([]byte("%PDF")))
	if err != nil {
		return blob.Object{}, err
	}
	return c.Commit(ctx, staged.ID)
}
```

## 独立した `platform/blob/s3` サブモジュール

`platform/blob/s3` は `aws-sdk-go-v2/service/s3` を独立 `go.mod` に隔離し、AWS S3 および S3 互換ストア（RustFS・MinIO・Cloudflare R2・Garage など、`Endpoint` と `UsePathStyle: true` を指定）に対応します。
