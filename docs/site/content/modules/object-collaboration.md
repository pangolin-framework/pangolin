---
title: 物件協作：外掛詮釋資料、簽出鎖與分享連結 v2
sidebar_label: 物件協作（中繼資料與鎖）
description: 以 modules/objectmetadata、modules/objectlocking 與 modules/sharelink v2 為多型業務物件加上零侵略協作能力。
---

# 物件協作：外掛詮釋資料、簽出鎖與分享連結 v2

v0.11.0 透過多型字串 ID（`object_type` + `object_id`）擴充三個可獨立選用的協作模組，不修改既有業務聚合根資料表結構與樂觀鎖版本號。

## 1. 外掛詮釋資料（`modules/objectmetadata`，遷移 `4960004`）

- 啟動期透過 `objectmetadata.NewRegistry()` 註冊命名空間與欄位型別（`KindString`、`KindInt`、`KindBool`、`KindRFC3339`、`KindEnum`）並執行 `Seal()` 凍結。
- 不建立跨表外鍵，亦不更動目標聚合根的 `version` 或 `updated_at`；支援批次查詢（`BatchLookup`）、用量統計（`GetUsage`）與孤兒清除（`PurgeOrphans`）。

```go
package example

import (
	"github.com/pangolin-framework/pangolin/modules/objectmetadata"
)

func buildRegistry() (*objectmetadata.Registry, error) {
	reg := objectmetadata.NewRegistry()
	if err := reg.Register(objectmetadata.NamespaceDefinition{
		Namespace: "erp.doc",
		AppliesTo: []string{"invoice"},
		Keys: map[string]objectmetadata.KeyDefinition{
			"cost_center": {Kind: objectmetadata.KindString, MaxLength: 64},
		},
	}); err != nil {
		return nil, err
	}
	return reg, reg.Seal()
}
```

## 2. WebDAV 風格簽出鎖（`modules/objectlocking`，遷移 `4960005`）

- 資料庫僅保存一次性 `LockToken`（前綴 `lkt_`）的 SHA-256 雜湊，不保存明文權杖。
- 透過 `objectlocking.WithToken(ctx, token)` 隨請求傳入鎖權杖，並在 `uow.Detach(ctx)` 時自動清除，避免權杖外洩至背景工作。
- 搭配 `domain/lockable.go` 與 `modules/objectversioning/objectlocking` 橋接套件，支援可稽核的強制解鎖（`ForceBreak`）。

## 3. 分享連結 v2（`modules/sharelink`，遷移 `4960006`）

- 支援短碼雜湊索引（`SetShortCodeHash` / `GetByShortCodeHash`）、組織邊界橋接（`modules/sharelink/organization`）與受驗證的下游分享宣告傳遞（`transport/http/propagation`）。
