---
title: 仮想ファイル管理とストリーム表入出力
sidebar_label: ファイル管理と表形式
description: modules/filemanagement による仮想ディレクトリ・クォータ予約と、platform/tabular および独立サブモジュール platform/tabular/excel による安全な CSV/XLSX 入出力。
---

# 仮想ファイル管理とストリーム表入出力

v0.11.0 では、3 DB 可搬な仮想ファイル管理 `modules/filemanagement`（マイグレーション `4960008`）、外部依存ゼロの CSV ストリーム処理 `platform/tabular`、および `excelize/v2` を隔離した独立サブモジュール `platform/tabular/excel` を提供します。

## 1. 仮想ファイルとクォータ予約（`modules/filemanagement`）

- 短い UOW でのクォータ予約、トランザクション外でのストリーム Blob I/O、確定または解放の二段階フローを採用し、容量超過時は `403 QUOTA_EXCEEDED`（`filemanagement.ErrQuotaExceeded`）で fail-closed します。
- `MagicHeaderValidator` による MIME 検証と、トランザクション内 Blob I/O 禁止（`ErrTxForbidden`）を備えます。
- 同一階層の大文字小文字非区別一意キー（`ActiveNameKey`）、競合方針（`ConflictFail`・`ConflictAutoRename`・`ConflictOverwrite`）、移動／リネーム、ゴミ箱復元（`ListTrash(ctx, rootsOnly)`・`RestoreBatch`）に対応します。

## 2. ストリーム CSV と数式インジェクション防御（`platform/tabular`）

`CSVCodec[T]` は標準ライブラリ `encoding/csv` を用い、既定で先頭の `=`・`+`・`-`・`@`・`\t`・`\r` を無害化し、`[]RowError`（既定上限 `DefaultMaxErrors = 1000`）で構造化エラーを返します。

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

## 3. 独立 Excel サブモジュール（`platform/tabular/excel`）

ルート `go.mod` への依存追加を避けるため、`.xlsx` ストリーム入出力は独立サブモジュール `github.com/pangolin-framework/pangolin/platform/tabular/excel`（別途 `go get`）に隔離しています。`XLSXCodec[T]` は同じ汎用契約を実装し、既定で `tabular.SanitizeCSVCell` を適用します。
