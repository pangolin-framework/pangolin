---
title: PII 欄位加密、盲索引與稽核差異記錄
sidebar_label: PII 加密與稽核差異
description: 使用 security/pii 進行跨三庫欄位級加密與 HMAC 盲索引，並以 platform/audit.DiffBuilder 安全記錄欄位變更差異。
---

# PII 欄位加密、盲索引與稽核差異記錄

panGOlin Framework v0.11.0 新增零額外第三方依賴的 `security/pii` 與 `platform/audit/diff.go`，在 PostgreSQL、MySQL 8.4 與 SQLite 上提供一致的個資保護與稽核差異記錄。

## 1. 欄位加密、盲索引與遮罩（`security/pii`）

- 加密演算法採用版本化 **AES-256-GCM**（密文前綴 `pii:v1:`），並將 `(tenant_id, table, column)` 納入 AAD 防止密文跨欄或跨租戶搬移。
- 盲索引採用 **HMAC-SHA256** 搭配獨立用途密鑰（`pii.PurposeBlindIndex`），先經 `NormalizeEmail`、`NormalizeDigits` 或 `NormalizeDefault` 正規化後供 B-Tree 等值查詢使用，無須 PG `pgcrypto` 擴充。
- 解密顯示原文（unmask）必須處於可寫 UOW 且具備授權，並強制寫入 `platform/audit` 交易稽核紀錄，否則 fail-closed 回傳 `pii.ErrAuditRequired`。

```go
package example

import (
	"github.com/pangolin-framework/pangolin/security/pii"
)

func formatMaskedContact(email, phone, bankAcct string) (string, string, string) {
	return pii.MaskEmail(email), pii.MaskPhone(phone), pii.MaskKeepLast(bankAcct, 4)
}
```

## 2. 顯式欄位差異記錄（`audit.DiffBuilder`）

`audit.NewDiff()` 不使用反射掃描整個 struct，由呼叫端顯式宣告變更欄位並寫入 `Record.Extra["changes"]`：

- 未遮罩的敏感鍵名會 fail-closed 回傳 `audit.ErrSensitiveExtraKey`。
- 敏感欄位必須使用 `Masked(field, beforeMasked, afterMasked)` 寫入已遮罩字串，若偵測到 bearer token 仍會拒絕寫入。

```go
package example

import (
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/pii"
)

func buildCustomerDiff(oldEmail, newEmail string, oldTier, newTier int64) (audit.Record, error) {
	rec := audit.Record{Action: "customer.updated", Resource: "cust-1", Result: "succeeded", Trace: "tr-1"}
	diff := audit.NewDiff().
		Int64("tier", oldTier, newTier).
		Masked("email", pii.MaskEmail(oldEmail), pii.MaskEmail(newEmail))
	if err := diff.Apply(&rec); err != nil {
		return audit.Record{}, err
	}
	return rec, nil
}
```
