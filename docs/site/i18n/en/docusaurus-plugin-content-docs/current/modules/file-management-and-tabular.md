---
title: File Management & Streaming Tabular I/O
sidebar_label: Files & Tabular I/O
description: Manage virtual directories and quota reservations with modules/filemanagement, and stream safe CSV/XLSX data via platform/tabular and platform/tabular/excel.
---

# File Management & Streaming Tabular I/O

v0.11.0 ships the portable virtual file manager `modules/filemanagement` (migration `4960008`), zero-dependency streaming CSV support in `platform/tabular`, and the isolated `platform/tabular/excel` sub-module for `.xlsx`.

## 1. Virtual Files & Quota Reservations (`modules/filemanagement`)

- Separates short-UOW quota reservation, out-of-transaction streaming Blob I/O, and finalization/rollback so insufficient quota fails closed with `403 QUOTA_EXCEEDED` (`filemanagement.ErrQuotaExceeded`).
- Includes `MagicHeaderValidator` and rejects Blob I/O inside active transactions (`ErrTxForbidden`).
- Supports case-insensitive sibling uniqueness (`ActiveNameKey`), conflict policies (`ConflictFail`, `ConflictAutoRename`, `ConflictOverwrite`), directory moves/renames, and batch trash restore (`ListTrash(ctx, rootsOnly)`, `RestoreBatch`).

## 2. Streaming CSV & Formula-Injection Defense (`platform/tabular`)

`CSVCodec[T]` implements `Exporter[T]` and `Importer[T]` on stdlib `encoding/csv`, neutralizing leading `=`, `+`, `-`, `@`, `\t`, and `\r` cells by default and returning bounded `[]RowError` slices (`DefaultMaxErrors = 1000`).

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

## 3. Isolated Excel Sub-Module (`platform/tabular/excel`)

To keep the root `go.mod` free of extra dependencies, `.xlsx` streaming lives in `github.com/pangolin-framework/pangolin/platform/tabular/excel` (installed separately via `go get`). `XLSXCodec[T]` implements the same generic contract with `tabular.SanitizeCSVCell` enabled by default.
