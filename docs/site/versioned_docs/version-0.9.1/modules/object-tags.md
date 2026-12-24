---
title: 物件標籤與分享碼橋接（ObjectTags）
sidebar_label: 物件標籤
description: 兩張表無外鍵的多型物件標籤目錄、權限與資料可見性解耦、批次防 N+1 載入、前向篩選與反查，以及獨立 ObjectTags × ShareLinks 橋接模組。
---

:::tip[New in v0.5.0 · Updated in v0.5.1]
`v0.5.0` 新增 `modules/objecttags`、`modules/objecttags/database`（遷移 `4800003_objecttags.sql`）、`modules/objecttags/http` 與獨立橋接包 `modules/objecttags/sharelink`，完整支援 PostgreSQL（含 `FORCE RLS`）、MySQL 8.4 與 SQLite。`v0.5.1` 修補單一物件標籤 HTTP 端點 `VisibleFilter` 檢核、嚴格 UOW 失敗封閉、`LIKE` 萬用字元跳脫與 `sharelink` 橋接擁有者／動作檢查。
:::

## 無外鍵兩表設計與安全解耦

`modules/objecttags` 透過租戶共用標籤目錄與多型指派兩張無 FK 資料表，為任意業務物件提供一致的分類與標記能力：

- **標籤權限與資料可見性解耦**：使用者具備 `objecttags.view`／`objecttags.manage` 權限時，仍必須通過業務層提供的內部存取範圍（`DataAccessScope`）與 `TaggableSpec.VisibleFilter` 檢核，無法透過標籤清單探知無權檢視的資源。
- **防 N+1 批次讀取與查詢整合**：提供 `BatchTagsForObjects` 批次取得整頁物件的標籤集合，以及 `Search`／`PredicateSQL`（`MatchAny`／`MatchAll`）前向篩選與跨型別反查。
- **孤兒清理**：提供 `PurgeOrphans` 定期清理已刪除資源殘留的標籤指派紀錄。

## 獨立橋接模組：`modules/objecttags/sharelink`

遵循「跨選用模組採獨立橋接」原則（並由 `tools/archguard` 的 `MODULE_BRIDGE_ISOLATION` 規則強制把關），`modules/objecttags` 與 `modules/sharelink` 彼此零直接依賴。當應用同時啟用兩者時，僅需掛載 `modules/objecttags/sharelink`，即可透過 `NewBridge` 搭配 `WithReadSourceResolver` 與 `WrapVisibleFilter` 將有效分享碼的受限授權安全轉換為 `CrossBoundaryAccessScope`，讓外部受邀者僅檢視被分享資源本身的標籤而不外洩租戶其他資料。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/objecttags"
	otdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	othttp "github.com/pangolin-framework/pangolin/modules/objecttags/http"
	otshare "github.com/pangolin-framework/pangolin/modules/objecttags/sharelink"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
	"github.com/pangolin-framework/pangolin/security/policy"
)

func wireObjectTags(
	store *otdb.Store,
	shareSvc *sharelink.Service,
	auth policy.Authorizer,
) (*objecttags.Service, *othttp.Handler, error) {
	bridge, err := otshare.NewBridge(shareSvc, "document")
	if err != nil {
		return nil, nil, err
	}
	svc, err := objecttags.NewService(store, objecttags.WithReadSourceResolver(bridge))
	if err != nil {
		return nil, nil, err
	}
	handler, err := othttp.NewHandler(svc, auth)
	if err != nil {
		return nil, nil, err
	}
	return svc, handler, nil
}

func tagDocument(ctx context.Context, svc *objecttags.Service, docID string, tagIDs []string) error {
	return svc.AssignTags(ctx, "document", docID, tagIDs)
}
```
