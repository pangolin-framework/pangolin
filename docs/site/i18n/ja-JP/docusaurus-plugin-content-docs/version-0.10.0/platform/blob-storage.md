---
title: ファイル管理（Blob Containers）・使用量・クォータ
sidebar_label: Blob ストレージ
description: Typed Blob Container、デフォルトフォールバック、2 段階 Stage/Commit、孤児ファイル GC、使用量集計、プランクォータおよび独立 S3 サブモジュール。
---

:::tip[New in v0.4.0 · Hardened in v0.8.0]
`v0.4.0` では `platform/blob`、`platform/blob/local`、3 データベース対応 `platform/blob/database`（マイグレーション `4700003_blob.sql`）および独立 Go サブモジュール `platform/blob/s3` を追加しました。`v0.8.0` ではハードクォータ台帳マイグレーション `4920002_blob_quota.sql` とアップロードリースマイグレーション `4920003_blob_upload_lease.sql`、`DefaultMaxObjectBytes`（既定 64 MiB 上限）、`StateUploading` リースフェンシング、`Stage`/`Overwrite` のアクティブ UOW 遮断、および `OverwriteFromStaged` を導入しています。
:::

## Typed Blob Container と 2 段階アップロード

各 Blob Container は個別のストレージ Provider（Local、S3、またはフォールバック既定 Provider）、マルチテナント分離設定、オブジェクトサイズ上限（未指定時は `blob.DefaultMaxObjectBytes = 64 MiB`）、Edition クォータ Feature（`QuotaFeature` 宣言時は `NewRegistry` への `WithQuotaChecker` が必須）を束縛できます：

1. **`Stage`（フェーズ 1・必ず `uow.Within` の外で実行）**：スコープとサイズ上限を検証しつつ SHA-256 を算出し、単一 DB トランザクション内でクォータを原子的に確保（`committed + staged + uploading + size <= limit`）して `UploadLease`＋`UploadToken` 付きの `uploading` レコードを先に記録し、物理書き込み完了後に `CompleteUpload` で原子的に `staged` へ遷移します（リースはハードリースで、期限切れのアップロードは `staged` に遷移できず、クリーンアップ時は必ず `AbandonUpload` で `UploadToken` 所有権を確認してから `Provider.Delete` を実行するため、既に `committed` へ昇格したオブジェクトの物理バイトを誤削除しません）。`Stage` はリースを確認できなくなると `Provider.Put` を取り消します。失敗・取消・GC 回収されたアップロードは `UploadLease` 1 回分の遅延書き込み fence 付き tombstone を保持し、GC は fence 経過後に物理キーを再削除し、`FinalizeOrphan` で fence が延長されていないことを再検証してからレコードを削除します（`MarkDeleting` も進行中の `uploading` リースを拒否します）。アクティブ UOW 内での `Stage`/`Overwrite` は fail-closed で拒否されます（UOW 内置換は UOW 外の `Stage`＋UOW 内の `OverwriteFromStaged` を使用）。
2. **`Commit`（フェーズ 2）**：業務 `uow.Within` トランザクション内で実行すると同一 DB トランザクションに参加して `committed` へ遷移します。ロールバック時は未コミットファイルが公開されません。
3. **`CollectOrphans`（バックグラウンド GC）**：期限切れの `uploading`（`UploadLease` 超過）、期限切れの `staged`（`StagingTTL` 超過）、および `MarkDeleting` オブジェクトを物理ストレージと DB から削除し、クォータを回収します。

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

`platform/blob/s3` は `aws-sdk-go-v2/service/s3` を独立 `go.mod` に隔離し、AWS S3 および S3 互換ストア（RustFS・MinIO・Cloudflare R2・Garage など、`Endpoint` と `UsePathStyle: true` を指定）に対応します：

```bash
go get github.com/pangolin-framework/pangolin/platform/blob/s3@v0.10.0
```
