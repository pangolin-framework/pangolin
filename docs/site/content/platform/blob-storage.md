---
title: 檔案管理（Blob Containers）、用量與配額
sidebar_label: 檔案儲存（Blob）
description: Typed Blob Container、預設 Fallback、兩階段 Stage/Commit、背景孤兒檔 GC、用量統計、方案配額與獨立 S3 sub-module。
---

:::tip[New in v0.4.0 · Hardened in v0.8.0]
`v0.4.0` 新增 `platform/blob`、`platform/blob/local`、跨三資料庫 `platform/blob/database`（遷移 `4700003_blob.sql`）與獨立 Go sub-module `platform/blob/s3`。`v0.8.0` 新增強制配額帳本遷移 `4920002_blob_quota.sql` 與上傳租約遷移 `4920003_blob_upload_lease.sql`、`DefaultMaxObjectBytes`（64 MiB 預設單檔上限）、`StateUploading` 租約 fencing、`Stage`/`Overwrite` 活躍 UOW fail-closed 防呆與 `OverwriteFromStaged`，全面消除併發配額超發、慢上傳與 GC 競爭、以及 UOW 回滾脫離追蹤風險。
:::

## Typed Blob Container 與兩階段寫入

每個 Blob Container 可獨立綁定儲存後端（Local、S3 或 Fallback 預設 Provider）、是否啟用多租戶隔離、單檔上限（未設定時套用 `blob.DefaultMaxObjectBytes = 64 MiB`）與對應的方案配額 Feature（宣告 `QuotaFeature` 時必須於 `NewRegistry` 傳入 `WithQuotaChecker`）：

1. **`Stage`（階段一，必須在 `uow.Within` 之外執行）**：驗證租戶 Scope 與單檔大小上限，並計算 SHA-256；先於單一資料庫交易內透過 `pangolin_blob.quotas`／`pangolin_blob_quotas` 原子預扣配額（`committed + staged + uploading + newSize <= limit`）並寫入具 `UploadLease` 與唯一 `UploadToken` 的 `uploading` 紀錄，再寫入實體儲存，完成後以 `CompleteUpload` 原子 CAS 轉為 `staged`（租約是硬租約：逾時後一律不能再轉為 `staged`；清理路徑會先透過 `AbandonUpload` 驗證 `UploadToken` 所有權，確認該列未被後續交易提升為 `committed` 後才刪除實體 bytes）。`Stage` 無法確認租約時會取消 `Provider.Put`；失敗或取消的上傳，以及被 GC 回收的上傳，會保留一個 `UploadLease` 長的晚到寫入 fence tombstone，GC 於 fence 過後再刪一次實體 key 並以 `FinalizeOrphan` 重驗圍欄未遭延長後才移除紀錄（`MarkDeleting` 亦拒絕作用於進行中的 `uploading` 租約）。在活躍 UOW 內呼叫 `Stage` 或 `Overwrite` 將直接 fail-closed，需要交易內替換請先於 UOW 外 `Stage` 再於 UOW 內呼叫 `OverwriteFromStaged`。
2. **`Commit`（階段二）**：於業務 `uow.Within` 交易內呼叫 `Commit`，自動加入同一資料庫交易將狀態轉為 `committed`；若業務交易回滾，物件絕不會曝光。
3. **`CollectOrphans`（背景 GC）**：定期清除逾時 `uploading`（超過 `UploadLease`）、逾時 `staged`（超過 `StagingTTL`）與 `MarkDeleting` 標記檔，釋放實體空間與用量配額。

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

## 獨立 `platform/blob/s3` Sub-Module

`platform/blob/s3` 將 `aws-sdk-go-v2/service/s3` 隔離於獨立 `go.mod`，支援 AWS S3 與任何 S3 相容服務（RustFS、MinIO、Cloudflare R2、Garage，設定 `Endpoint` 與 `UsePathStyle: true` 即可互通）：

```bash
go get github.com/pangolin-framework/pangolin/platform/blob/s3@v0.10.0
```
