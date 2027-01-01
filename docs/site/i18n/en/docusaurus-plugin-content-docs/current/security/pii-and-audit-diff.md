---
title: PII Encryption, Blind Indexes & Audit Diff
sidebar_label: PII & Audit Diff
description: Use security/pii for portable field-level encryption and HMAC blind indexes, and platform/audit.DiffBuilder for safe change tracking.
---

# PII Encryption, Blind Indexes & Audit Diff

panGOlin Framework v0.11.0 adds zero-dependency `security/pii` and `platform/audit/diff.go`, delivering consistent personal-data protection and structured audit diffs across PostgreSQL, MySQL 8.4, and SQLite.

## 1. Field Encryption, Blind Indexes & Masking (`security/pii`)

- Ciphertexts use versioned **AES-256-GCM** (`pii:v1:`) bound to `(tenant_id, table, column)` AAD to prevent cross-column or cross-tenant ciphertext substitution.
- Blind indexes use **HMAC-SHA256** with a dedicated key purpose (`pii.PurposeBlindIndex`), normalized via `NormalizeEmail`, `NormalizeDigits`, or `NormalizeDefault` for portable B-Tree equality lookups.
- Permission-gated unmasking requires an active writable UOW and records a mandatory transactional `platform/audit` entry, failing closed with `pii.ErrAuditRequired` otherwise.

```go
package example

import (
	"github.com/pangolin-framework/pangolin/security/pii"
)

func formatMaskedContact(email, phone, bankAcct string) (string, string, string) {
	return pii.MaskEmail(email), pii.MaskPhone(phone), pii.MaskKeepLast(bankAcct, 4)
}
```

## 2. Explicit Field Diffs (`audit.DiffBuilder`)

`audit.NewDiff()` avoids struct reflection and records explicit field changes into `Record.Extra["changes"]`:

- Unmasked sensitive field names fail closed with `audit.ErrSensitiveExtraKey`.
- Sensitive fields must use `Masked(field, beforeMasked, afterMasked)` with pre-masked strings (and bearer tokens are still rejected).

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
