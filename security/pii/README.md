# security/pii

`security/pii` provides field-level versioned encryption, cross-database HMAC blind indexing, display masking, and fail-closed audited unmasking built on `security/keyring`, `security/policy`, `persistence/uow`, and `platform/audit`.

## Capabilities

- **`Codec`**: AES-256-GCM encryption (`pii:v1:<kid>:<base64url>`) with length-prefixed AAD binding `(tenantID, table, column)` to prevent ciphertext copy-paste across tenants, rows, or columns. Supports active/retiring key rotation via `NeedsReencrypt` / `Reencrypt`.
- **`BlindIndex`**: Tenant-and-column-isolated deterministic `HMAC-SHA256` hex digest (using separate `pii.blind_index` KeyRing purpose) for portable B-Tree exact-match queries across PostgreSQL, MySQL, and SQLite.
- **`Encrypted`**: SQL `Scanner`/`Valuer` wrapper whose `String`, `GoString`, `MarshalJSON`, and `LogValue` always emit redacted output.
- **`Unmask`**: Enforces `policy.Require`, requires an active writable UOW, and records a mandatory `audit.Record{Action: "pii.unmask"}` **before** decrypting and returning plaintext.

## Testing

```powershell
go test -count=1 -cover ./security/pii/...
```
