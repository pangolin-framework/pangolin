---
title: 物件版本與檔案覆寫留版（ObjectVersioning）
sidebar_label: 物件版本
description: 明確操作驅動的線性版本快照、CollectionKey 正規化 SHA-256 去重、RFC 6902 Diff、泛型 Reconcile 還原、具名 Label 與案件 Pin 保護、As-Of 查詢、週期修剪與 Blob 覆寫橋接。
---

:::tip[New in v0.5.0 · Updated in v0.8.0]
`v0.5.0` 新增 `modules/objectversioning`、`modules/objectversioning/database`（遷移 `4800004_objectversioning.sql`）、`modules/objectversioning/http`、獨立橋接包 `modules/objectversioning/blob`，並於 `platform/blob` 新增可選 `OverwritePolicy`。`v0.5.1` 新增補丁遷移 `4800010_objectversioning_v051.sql` 補齊完整 `(tenant_id, scope_kind, scope_id)` 擁有者隔離與原生原子 UPSERT。`v0.8.0` 進一步強化 `modules/objectversioning/blob`：`BeforeOverwrite` 與 `PruneCleanup` 均強制在活躍可寫 UOW 內執行，並以共享引用檢查＋交易內 `StateDeleting` 墓碑取代提交前實體刪檔（詳見下文與 ADR20）。
:::

## 明確產版與正規化去重

`modules/objectversioning` 採用三張無外鍵資料表（版本快照、具名 Label、引用 Pin），只在業務呼叫明確動作（`Commit`、`Publish`、`Restore`）時產生新版本，不於一般存檔攔截造成版本爆炸：

- **CollectionKey 正規化與 SHA-256 去重**：透過 `Canonicalize` 對宣告鍵值（`CollectionKey`）的子集合依穩定鍵排序並正規化 JSON 數值後計算內容雜湊，重複提交無實質異動的內容可自動略過產版。
- **RFC 6902 Key-Aligned Diff 與泛型 `Reconcile[T, K]`**：版本比對支援以集合主鍵對齊產出精準差異，並提供泛型 `Reconcile[T, K]` 協助還原時同步子集合的新增／更新／刪除。
- **具名 Label、Pin 保護與 As-Of 時間點查詢**：支援移動 Label（如 `published`）、對案件引用的特定版本建立 Pin（HTTP 路由 `/object-versions/versions/{versionId}/pins/{holder}`），以及透過 `GetAsOf` 依生效時間（`EffectiveFrom`）查詢歷史生效版本。
- **安全修剪（`Prune`）**：支援 `KeepAll`、`KeepLast` 與 `Tiered` 保留政策；最新版本、任何 Label 指向版本、被 Pin 版本及未來生效版本一律受 SQL 原子條件保護免遭誤刪，並支援 `OnPrunedHook` 連動外部資源回收。

## 獨立橋接模組：`modules/objectversioning/blob`

`platform/blob` 新增可選 `OverwritePolicy`（未設定時維持既有原地覆寫行為）。當應用同時啟用 `platform/blob` 與 `modules/objectversioning` 時，可注入 `modules/objectversioning/blob` 提供的 `NewOverwriteHook` 與 `PruneCleanup`：檔案覆寫時自動保留歷史物件版本，並在版本修剪完成後安全回收不再被引用的實體 Blob 與中繼資料配額。

覆寫並保留版本時，版本快照與 Blob 替換必須在同一個交易提交：先在 UOW 外呼叫 `Stage` 上傳新內容，再於可寫 UOW 內呼叫 `OverwriteFromStaged`。在 UOW 外直接呼叫 `Overwrite` 會在寫入任何資料前回傳 `UOW_REQUIRED`。同樣地，`PruneCleanup` 也必須在活躍的可寫 UOW 內搭配 `Service.Prune` 執行：修剪時會於同一交易內檢查該物件是否仍有其他保留／`Restore` 版本共用同一 Blob，僅將不再被引用的歷史 Blob 原子標記為 `StateDeleting` 墓碑並於提交時釋放配額（不在提交前執行不可逆的實體檔案刪除，且任一步驟失敗會呼叫 `uow.Fail` 回滾整筆修剪）；實體檔案與墓碑列於交易提交後由背景 Worker 執行 `Registry.CollectOrphans` 回收。若傳入的 `Registry` 未掛載 `*OverwriteHook`，請顯式傳入 `ovblob.PruneCleanup(reg, svc)`。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovblob "github.com/pangolin-framework/pangolin/modules/objectversioning/blob"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	ovhttp "github.com/pangolin-framework/pangolin/modules/objectversioning/http"
	"github.com/pangolin-framework/pangolin/platform/blob"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func wireVersioning(
	store *ovdb.Store,
	auth policy.Authorizer,
) (*objectversioning.Service, *ovhttp.Handler, *ovblob.OverwriteHook, error) {
	svc, err := objectversioning.NewService(store)
	if err != nil {
		return nil, nil, nil, err
	}
	handler, err := ovhttp.NewHandler(svc, auth)
	if err != nil {
		return nil, nil, nil, err
	}
	hook, err := ovblob.NewOverwriteHook(svc)
	if err != nil {
		return nil, nil, nil, err
	}
	return svc, handler, hook, nil
}

func commitAndPrunePolicy(
	ctx context.Context,
	svc *objectversioning.Service,
	reg *blob.Registry,
	state any,
) (objectversioning.Version, bool, error) {
	ver, created, err := svc.Commit(ctx, objectversioning.CommitRequest{
		ObjectType: "policy",
		ObjectID:   "pol-1",
		State:      state,
	})
	if err != nil {
		return objectversioning.Version{}, false, err
	}
	_, _ = svc.Prune(ctx, ovblob.ObjectTypeBlob, "docs:pol-1.pdf", objectversioning.KeepLast(5), ovblob.PruneCleanup(reg))
	return ver, created, nil
}
```
