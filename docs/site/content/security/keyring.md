---
title: 持久化金鑰庫與信封加密（KeyRing）
description: 使用純標準庫的 security/keyring 與跨三資料庫安全持久化 Store，統一管理自簽 JWT、設定加密與 OIDC 憑證金鑰生命週期。
---

:::tip[New in v0.3.0]
本頁介紹 **v0.3.0** 新增的 `security/keyring` 與 `security/keyring/database`，提供零外部加密相依的金鑰輪換、撤銷、冪等自動初始化與 AES-256-GCM 信封加密能力。
:::

## 為什麼需要統一的 KeyRing？

企業應用通常同時需要多種加密與簽章金鑰：
- 自簽 Access JWT（`HS256`、`EdDSA`、`ES256`、`RS256`），
- 資料庫中的敏感設定加密（`AES-256-GCM`），
- 動態外部 OIDC Provider 的 `client_secret` 加密。

若金鑰散落在各自環境變數或手動寫進程式碼，不僅輪換困難，也容易在日誌或 API 回應中意外外洩。panGOlin 的 `security/keyring` 用單一契約管理所有用途的金鑰生命週期（`active` → `retiring` → `revoked`）。

---

## 1. 安全防洩漏原語（`SecretBytes` 與 `Key`）

- `keyring.SecretBytes` 與 `keyring.Key` 在 `String()`、`GoString()`、`MarshalJSON()`、`MarshalText()` 與 `slog.LogValue()` 一律輸出 `"[REDACTED]"` 或僅輸出非機密 `KeyMetadata`（`ID`、`Purpose`、`Algorithm`、`State`、`CreatedAt`、`ExpiresAt`）。
- 即使開發者不小心將 `Key` 直接丟進 `slog.Info` 或 HTTP JSON 序列化，也不會外洩原始金鑰位元組。

---

## 2. 跨三資料庫持久化與冪等自動初始化

`security/keyring/database` 透過 `persistence/database.Dialect` 同時支援 **PostgreSQL、MySQL 8.4 與 SQLite**（遷移檔 `4200001_keyring.sql`，透過 `MigrationsFor(engine)` 取得）：

```go
package main

import (
	"context"
	"database/sql"

	dbport "github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/security/keyring"
	keyringdb "github.com/pangolin-framework/pangolin/security/keyring/database"
)

func setupKeyRing(ctx context.Context, db *sql.DB, dialect dbport.Dialect, kek keyring.EnvelopeEncryptor) (*keyring.Manager, keyring.EnvelopeEncryptor, error) {
	// kek 可為 nil（單一 Binary / SQLite 零配鑰自架），或注入來自環境變數／KMS 的主金鑰包裝器。
	store, err := keyringdb.NewStore(db, dialect, kek)
	if err != nil {
		return nil, nil, err
	}
	mgr, err := keyring.NewManager(store, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeJWTSigning:         keyring.AlgEd25519,
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
		keyring.PurposeOIDCSecret:         keyring.AlgAES256GCM,
	}))
	if err != nil {
		return nil, nil, err
	}
	enc, err := keyring.NewAESGCMEncryptor(mgr, true)
	return mgr, enc, err
}
```

- **多實例冪等自動初始化**：使用 `UNIQUE(active_purpose)` + `CHECK` 條件約束，即使多個 Pod 同時啟動呼叫 `Active`／`EnsureActive`，也能原子收斂到同一把主金鑰，避免競態產生多把 `active` 金鑰。
- **平滑輪換與即時撤銷**：
  - `mgr.Rotate(ctx, purpose, alg)` 會於單一交易內將舊金鑰降為 `retiring`、寫入新 `active` 金鑰；既有 JWT 與密文在寬限期內仍可驗證／解密。
  - `mgr.Revoke(ctx, purpose, keyID)` 立即拒絕所有後續簽驗與解密。
- **靜態環境組態模式**：若環境不希望將金鑰寫入 DB，可使用 `keyring.LoadStaticStoreFromConfig` 從組態或 KMS 載入唯讀金鑰集。

---

## 3. 信封加密格式（`EnvelopeEncryptor`）

`keyring.AESGCMEncryptor` 產出格式為 `pgk1:<base64url(kid)>.<base64url(nonce)>.<base64url(ciphertext)>`，並將 `purpose`、`kid` 與呼叫端提供的 `aad` 一併綁定為 GCM Associated Data，防止跨租戶、跨設定鍵或跨用途的密文移植攻擊。
