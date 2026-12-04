---
title: ファイル管理（Blob Containers）・使用量・クォータ
description: Typed Blob Container、デフォルトフォールバック、2 段階 Stage/Commit、孤児ファイル GC、使用量集計、プランクォータおよび独立 S3 サブモジュール。
---

:::tip[New in v0.4.0]
`v0.4.0` では `platform/blob`、`platform/blob/local`、3 データベース対応 `platform/blob/database`（マイグレーション `4700003_blob.sql`）および独立 Go サブモジュール `platform/blob/s3` を追加しました。
:::

## Typed Blob Container と 2 段階アップロード

各 Blob Container は個別のストレージ Provider（Local、S3、またはフォールバック既定 Provider）、マルチテナント分離設定、オブジェクトサイズ上限、Edition クォータ Feature を束縛できます：

1. **`Stage`（フェーズ 1）**：スコープ・サイズ上限・テナントクォータ（`committed + staged + size <= limit`）を検証し、SHA-256 を計算しながら物理保存し、`StagingTTL` 付きの `staged` レコードを書き込みます。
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
