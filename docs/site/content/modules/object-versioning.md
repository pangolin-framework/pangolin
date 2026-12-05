---
title: 物件版本與檔案覆寫留版（ObjectVersioning）
description: 明確操作驅動的線性版本快照、CollectionKey 正規化 SHA-256 去重、RFC 6902 Diff、泛型 Reconcile 還原、具名 Label 與案件 Pin 保護、As-Of 查詢、週期修剪與 Blob 覆寫橋接。
---

:::tip[New in v0.5.0]
`v0.5.0` 新增 `modules/objectversioning`、`modules/objectversioning/database`（遷移 `4800004_objectversioning.sql`）、`modules/objectversioning/http`、獨立橋接包 `modules/objectversioning/blob`，並於 `platform/blob` 新增可選 `OverwritePolicy`。
:::

## 明確產版與正規化去重

`modules/objectversioning` 採用三張無外鍵資料表（版本快照、具名 Label、引用 Pin），只在業務呼叫明確動作（`Commit`、`Publish`、`Restore`）時產生新版本，不於一般存檔攔截造成版本爆炸：

- **CollectionKey 正規化與 SHA-256 去重**：透過 `Canonicalize` 對宣告鍵值（`CollectionKey`）的子集合依穩定鍵排序後計算內容雜湊，重複提交無實質異動的內容可自動略過產版。
- **RFC 6902 Key-Aligned Diff 與泛型 `Reconcile[T, K]`**：版本比對支援以集合主鍵對齊產出精準差異，並提供泛型 `Reconcile[T, K]` 協助還原時同步子集合的新增／更新／刪除。
- **具名 Label、Pin 保護與 As-Of 時間點查詢**：支援移動 Label（如 `published`）、對案件引用的特定版本建立 Pin（HTTP 路由 `/object-versions/versions/{versionId}/pins/{holder}`），以及透過 `GetAsOf` 依生效時間（`EffectiveFrom`）查詢歷史生效版本。
- **安全修剪（`Prune`）**：支援 `KeepAll`、`KeepLast` 與 `Tiered` 保留政策；最新版本、任何 Label 指向版本、被 Pin 版本及未來生效版本一律受保護免遭誤刪，並支援 `OnPrunedHook` 連動外部資源回收。

## 獨立橋接模組：`modules/objectversioning/blob`

`platform/blob` 新增可選 `OverwritePolicy`（未設定時維持既有原地覆寫行為）。當應用同時啟用 `platform/blob` 與 `modules/objectversioning` 時，可注入 `modules/objectversioning/blob` 提供的 `OverwriteHook` 與 `PruneCleanup`：檔案覆寫時自動保留歷史物件版本，並在版本修剪完成後安全回收不再被引用的實體 Blob。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovblob "github.com/pangolin-framework/pangolin/modules/objectversioning/blob"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	ovhttp "github.com/pangolin-framework/pangolin/modules/objectversioning/http"
	"github.com/pangolin-framework/pangolin/platform/blob"
)

func wireVersioning(store *ovdb.Store, reg *blob.Registry) (*objectversioning.Service, *ovhttp.Handler) {
	cleanup := ovblob.NewPruneCleanup(reg)
	svc := objectversioning.NewService(store, objectversioning.WithOnPruned(cleanup.OnPruned))
	return svc, ovhttp.NewHandler(svc)
}

func commitPolicy(ctx context.Context, svc *objectversioning.Service, payload []byte) (objectversioning.Version, error) {
	return svc.Commit(ctx, objectversioning.CommitRequest{
		ResourceType: "policy",
		ResourceID:   "pol-1",
		Payload:      payload,
	})
}
```
