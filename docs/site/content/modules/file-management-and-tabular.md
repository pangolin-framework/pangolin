---
title: 虛擬檔案管理與串流表格匯出入
sidebar_label: 檔案管理與表格
description: 使用 modules/filemanagement 管理目錄樹與配額預留，並以 platform/tabular（CSV）及獨立子模組 platform/tabular/excel（XLSX）安全匯出入資料。
---

# 虛擬檔案管理與串流表格匯出入

v0.11.0 交付跨三庫的虛擬檔案目錄管理 `modules/filemanagement`（遷移 `4960008`）、零第三方依賴的串流 CSV 套件 `platform/tabular`，以及隔離 `excelize/v2` 的獨立子模組 `platform/tabular/excel`。

## 1. 虛擬檔案與配額預留（`modules/filemanagement`）

- 採用「短 UOW 預留配額 → 交易外串流 Blob I/O → 短 UOW 定案或失敗釋放」兩段式流程，配額不足時 fail-closed 回傳 `403 QUOTA_EXCEEDED`（`filemanagement.ErrQuotaExceeded`）。
- 內建 `MagicHeaderValidator` 檢查 MIME 魔術位元組，並嚴格禁止在交易內執行 Blob I/O（`ErrTxForbidden`）。
- 支援同層大小寫不敏感唯一鍵（`ActiveNameKey`）、衝突策略（`ConflictFail`、`ConflictAutoRename`、`ConflictOverwrite`）、目錄搬移／更名與批次資源回收桶（`ListTrash(ctx, rootsOnly)`、`RestoreBatch`）。

## 2. 串流 CSV 與公式注入防護（`platform/tabular`）

`CSVCodec[T]` 以標準庫 `encoding/csv` 實作 `Exporter[T]` 與 `Importer[T]`，預設啟用公式／DDE 注入防護（於 `=`、`+`、`-`、`@`、`\t`、`\r` 開頭儲存格前補上 `'`），並以有界 `[]RowError`（預設 `DefaultMaxErrors = 1000`）回報列錯誤。

```go
package example

import (
	"bytes"
	"context"

	"github.com/pangolin-framework/pangolin/platform/tabular"
)

type item struct{ Name string }

func exportItems(ctx context.Context, rows []item) ([]byte, error) {
	codec := tabular.CSVCodec[item]{
		Columns: []tabular.Column[item]{
			{Header: "name", Required: true, Format: func(i item) string { return i.Name }},
		},
	}
	var buf bytes.Buffer
	return buf.Bytes(), codec.Export(ctx, &buf, rows)
}
```

## 3. Excel 子模組（`platform/tabular/excel`）

為維持根 `go.mod` 零新增第三方依賴，`.xlsx` 串流讀寫隔離於獨立 Go 子模組 `github.com/pangolin-framework/pangolin/platform/tabular/excel`（另行 `go get`）。`XLSXCodec[T]` 實作相同泛型介面，預設同樣啟用 `tabular.SanitizeCSVCell` 公式注入防護。
