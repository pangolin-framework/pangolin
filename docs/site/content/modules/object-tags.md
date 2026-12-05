---
title: 物件標籤與分享碼橋接（ObjectTags）
description: 兩張表無外鍵的多型物件標籤目錄、權限與資料可見性解耦、批次防 N+1 載入、前向篩選與反查，以及獨立 ObjectTags × ShareLinks 橋接模組。
---

:::tip[New in v0.5.0]
`v0.5.0` 新增 `modules/objecttags`、`modules/objecttags/database`（遷移 `4800003_objecttags.sql`）、`modules/objecttags/http` 與獨立橋接包 `modules/objecttags/sharelink`，完整支援 PostgreSQL（含 `FORCE RLS`）、MySQL 8.4 與 SQLite。
:::

## 無外鍵兩表設計與安全解耦

`modules/objecttags` 透過租戶共用標籤目錄與多型指派兩張無 FK 資料表，為任意業務物件提供一致的分類與標記能力：

- **標籤權限與資料可見性解耦**：使用者具備 `objecttags.view`／`objecttags.manage` 權限時，仍必須通過業務層提供的內部存取範圍（`DataAccessScope`）檢核，無法透過標籤清單探知無權檢視的資源。
- **防 N+1 批次讀取與查詢整合**：提供 `ListTagsForResources` 一句 SQL 批次取得整頁物件的標籤集合，以及 `FindResourceIDsByTags`（`MatchAny`／`MatchAll`）前向篩選與跨型別反查。
- **孤兒清理**：提供 `PurgeOrphans` 定期清理已刪除資源殘留的標籤指派紀錄。

## 獨立橋接模組：`modules/objecttags/sharelink`

遵循「跨選用模組採獨立橋接」原則（並由 `tools/archguard` 的 `MODULE_BRIDGE_ISOLATION` 規則強制把關），`modules/objecttags` 與 `modules/sharelink` 彼此零直接依賴。當應用同時啟用兩者時，僅需掛載 `modules/objecttags/sharelink`，即可將有效分享碼的受限授權安全轉換為 `CrossBoundaryAccessScope`，讓外部受邀者僅檢視被分享資源本身的標籤而不外洩租戶其他資料。

```go
package example

import (
	"context"

	"github.com/pangolin-framework/pangolin/modules/objecttags"
	otdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	othttp "github.com/pangolin-framework/pangolin/modules/objecttags/http"
	otshare "github.com/pangolin-framework/pangolin/modules/objecttags/sharelink"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
)

func wireObjectTags(store *otdb.Store, shareSvc *sharelink.Service) (*objecttags.Service, *othttp.Handler) {
	bridge := otshare.NewCrossBoundaryResolver(shareSvc)
	svc := objecttags.NewService(store, objecttags.WithCrossBoundaryResolver(bridge))
	return svc, othttp.NewHandler(svc)
}

func tagDocument(ctx context.Context, svc *objecttags.Service, docID string, tagIDs []string) error {
	return svc.Assign(ctx, objecttags.ResourceRef{Type: "document", ID: docID}, tagIDs)
}
```
