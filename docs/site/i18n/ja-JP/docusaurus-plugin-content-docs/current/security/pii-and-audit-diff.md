---
title: PII 項目暗号化・ブラインドインデックス・監査差分
sidebar_label: PII 暗号化と監査差分
description: security/pii による 3 DB 可搬な項目暗号化と HMAC ブラインドインデックス、および platform/audit.DiffBuilder による安全な変更差分記録。
---

# PII 項目暗号化・ブラインドインデックス・監査差分

panGOlin Framework v0.11.0 は外部依存ゼロの `security/pii` と `platform/audit/diff.go` を追加し、PostgreSQL・MySQL 8.4・SQLite の 3 DB で一貫した個人情報保護と監査差分記録を提供します。

## 1. 項目暗号化・ブラインドインデックス・マスク（`security/pii`）

- 暗号文はバージョン付き **AES-256-GCM**（`pii:v1:`）を採用し、`(tenant_id, table, column)` を AAD に束縛して列間・テナント間の暗号文流用を防止します。
- ブラインドインデックスは専用用途鍵（`pii.PurposeBlindIndex`）を用いた **HMAC-SHA256** で、`NormalizeEmail`・`NormalizeDigits`・`NormalizeDefault` により正規化した値で B-Tree 完全一致検索を行います。
- 復号表示（unmask）は書込可能な UOW と権限チェック、および `platform/audit` への必須トランザクション記録を強制し、未充足時は `pii.ErrAuditRequired` で fail-closed します。

```go
package example

import (
	"github.com/pangolin-framework/pangolin/security/pii"
)

func formatMaskedContact(email, phone, bankAcct string) (string, string, string) {
	return pii.MaskEmail(email), pii.MaskPhone(phone), pii.MaskKeepLast(bankAcct, 4)
}
```

## 2. 明示的な差分記録（`audit.DiffBuilder`）

`audit.NewDiff()` はリフレクションに頼らず、呼び出し元が明示した変更項目を `Record.Extra["changes"]` へ記録します。

- マスクなしの機密キー名は `audit.ErrSensitiveExtraKey` で拒否されます。
- 機密項目には `Masked(field, beforeMasked, afterMasked)` を使い、マスク済み文字列のみ渡します（bearer token が含まれる場合は拒否されます）。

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
